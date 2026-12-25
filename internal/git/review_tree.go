package git

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
	"unicode/utf8"
)

// Review snapshot kinds used by the review agent tools.
const (
	ReviewSnapshotIndex = "index"
	ReviewSnapshotHEAD  = "head"
	ReviewSnapshotRev   = "rev"
)

const (
	reviewFileMaxBytes = 2 << 20 // 2 MiB; oversized files fail instead of truncating
	reviewListMax      = 50
)

// ReviewTree is a read-only view of one git snapshot: the index, HEAD, or a
// resolved revision tree. Tools must not fall back to the working tree.
type ReviewTree struct {
	Dir  string
	Kind string
	Rev  string
}

// ResolveReviewTreeRev returns the tree revision for `stai review -rev`.
// A single commit uses that commit; a range uses the range end.
func ResolveReviewTreeRev(rev string) (string, error) {
	rev = strings.TrimSpace(rev)
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("invalid revision %q", rev)
	}
	if i := strings.LastIndex(rev, "..."); i >= 0 {
		end := strings.TrimSpace(rev[i+3:])
		if end == "" || strings.HasPrefix(end, "-") {
			return "", fmt.Errorf("invalid revision range %q", rev)
		}
		return end, nil
	}
	if i := strings.LastIndex(rev, ".."); i >= 0 {
		end := strings.TrimSpace(rev[i+2:])
		if end == "" || strings.HasPrefix(end, "-") {
			return "", fmt.Errorf("invalid revision range %q", rev)
		}
		return end, nil
	}
	return rev, nil
}

// CleanReviewPath rejects absolute, flag-like, and escaping repository paths.
func CleanReviewPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" {
		return "", errors.New("path is empty")
	}
	if strings.HasPrefix(p, "-") {
		return "", fmt.Errorf("invalid path %q", p)
	}
	if path.IsAbs(p) || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("path %q is outside the repository", p)
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q is outside the repository", p)
	}
	return cleaned, nil
}

func (t ReviewTree) git(args ...string) ([]byte, error) {
	full := args
	if t.Dir != "" {
		full = append([]string{"-C", t.Dir}, args...)
	}
	return runGit(full...)
}

func (t ReviewTree) objectSpec(rel string) (string, error) {
	switch t.Kind {
	case ReviewSnapshotIndex:
		return ":" + rel, nil
	case ReviewSnapshotHEAD:
		return "HEAD:" + rel, nil
	case ReviewSnapshotRev:
		if t.Rev == "" || strings.HasPrefix(t.Rev, "-") {
			return "", fmt.Errorf("invalid snapshot revision %q", t.Rev)
		}
		return t.Rev + ":" + rel, nil
	default:
		return "", fmt.Errorf("unknown review snapshot %q", t.Kind)
	}
}

func (t ReviewTree) modeAndType(rel string) (mode, objType string, err error) {
	switch t.Kind {
	case ReviewSnapshotIndex:
		out, err := t.git("ls-files", "-s", "--", rel)
		if err != nil {
			return "", "", err
		}
		line := strings.TrimSpace(string(out))
		if line == "" {
			return "", "", fmt.Errorf("path %q is not in the index", rel)
		}
		// 100644 <hash> <stage>\t<path>
		fields := strings.Fields(line)
		if len(fields) < 1 {
			return "", "", fmt.Errorf("path %q is not in the index", rel)
		}
		return fields[0], "blob", nil
	case ReviewSnapshotHEAD, ReviewSnapshotRev:
		rev := "HEAD"
		if t.Kind == ReviewSnapshotRev {
			rev = t.Rev
		}
		if rev == "" || strings.HasPrefix(rev, "-") {
			return "", "", fmt.Errorf("invalid snapshot revision %q", rev)
		}
		out, err := t.git("ls-tree", rev, "--", rel)
		if err != nil {
			return "", "", err
		}
		line := strings.TrimSpace(string(out))
		if line == "" {
			return "", "", fmt.Errorf("path %q is not in snapshot %s", rel, rev)
		}
		// <mode> <type> <hash>\t<path>
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return "", "", fmt.Errorf("path %q is not in snapshot %s", rel, rev)
		}
		return fields[0], fields[1], nil
	default:
		return "", "", fmt.Errorf("unknown review snapshot %q", t.Kind)
	}
}

// ReadFile reads a regular UTF-8 file from the selected snapshot.
// Symlinks, gitlinks, directories, oversized files, and non-UTF-8 blobs fail.
func (t ReviewTree) ReadFile(rel string, maxBytes int64) ([]byte, error) {
	rel, err := CleanReviewPath(rel)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = reviewFileMaxBytes
	}
	mode, objType, err := t.modeAndType(rel)
	if err != nil {
		return nil, err
	}
	if objType != "blob" {
		return nil, fmt.Errorf("path %q is not a regular file", rel)
	}
	if mode == "120000" {
		return nil, fmt.Errorf("path %q is a symlink", rel)
	}
	if mode != "100644" && mode != "100755" {
		return nil, fmt.Errorf("path %q is not a regular file", rel)
	}
	spec, err := t.objectSpec(rel)
	if err != nil {
		return nil, err
	}
	sizeOut, err := t.git("cat-file", "-s", spec)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rel, err)
	}
	var size int64
	if _, err := fmt.Sscanf(strings.TrimSpace(string(sizeOut)), "%d", &size); err != nil {
		return nil, fmt.Errorf("read %s: invalid blob size", rel)
	}
	if size > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", rel, maxBytes)
	}
	data, err := t.git("cat-file", "-p", spec)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", rel, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", rel, maxBytes)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("file is not valid UTF-8 text: %s", rel)
	}
	return data, nil
}

// ListFiles returns slash-separated paths in the selected snapshot.
func (t ReviewTree) ListFiles() ([]string, error) {
	var out []byte
	var err error
	switch t.Kind {
	case ReviewSnapshotIndex:
		out, err = t.git("ls-files", "-z")
	case ReviewSnapshotHEAD:
		out, err = t.git("ls-tree", "-r", "-z", "--name-only", "HEAD")
	case ReviewSnapshotRev:
		if t.Rev == "" || strings.HasPrefix(t.Rev, "-") {
			return nil, fmt.Errorf("invalid snapshot revision %q", t.Rev)
		}
		out, err = t.git("ls-tree", "-r", "-z", "--name-only", t.Rev)
	default:
		return nil, fmt.Errorf("unknown review snapshot %q", t.Kind)
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) == 0 {
			continue
		}
		files = append(files, string(p))
	}
	return files, nil
}

// Grep runs read-only git grep against the selected snapshot.
// query is passed as a git grep pattern, never through a shell.
// truncated is true when more than max matches existed.
func (t ReviewTree) Grep(query string, max int) (lines []string, truncated bool, err error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, false, errors.New("query is empty")
	}
	if strings.HasPrefix(query, "-") {
		return nil, false, fmt.Errorf("invalid query %q", query)
	}
	if max <= 0 {
		max = reviewListMax
	}
	args := []string{"grep", "-n", "-I", "--full-name", "-e", query}
	switch t.Kind {
	case ReviewSnapshotIndex:
		args = append(args, "--cached")
	case ReviewSnapshotHEAD:
		args = append(args, "HEAD")
	case ReviewSnapshotRev:
		if t.Rev == "" || strings.HasPrefix(t.Rev, "-") {
			return nil, false, fmt.Errorf("invalid snapshot revision %q", t.Rev)
		}
		args = append(args, t.Rev)
	default:
		return nil, false, fmt.Errorf("unknown review snapshot %q", t.Kind)
	}
	full := args
	if t.Dir != "" {
		full = append([]string{"-C", t.Dir}, args...)
	}
	cmd := exec.Command("git", full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return nil, false, nil // no matches
		}
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, false, fmt.Errorf("git grep: %s", msg)
		}
		return nil, false, fmt.Errorf("git grep: %w", err)
	}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		if len(lines) >= max {
			return lines, true, nil
		}
		lines = append(lines, line)
	}
	return lines, false, nil
}
