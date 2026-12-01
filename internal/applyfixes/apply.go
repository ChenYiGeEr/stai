package applyfixes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func repoRoot(dir string) (string, error) {
	out, err := runGit(context.Background(), dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func absoluteGitDir(repo string) (string, error) {
	out, err := runGit(context.Background(), repo, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func gitApplyCheck(ctx context.Context, repo, patch string) error {
	_, err := runGitInput(ctx, repo, patch, "apply", "--check", "-p1")
	return err
}

// applyHook, when non-nil, runs after git apply succeeds and before git add.
// Tests use it to force a failure and prove the worktree is restored.
type applyHook func() error

func applyEntry(ctx context.Context, repo, gitDir, patch string, paths []string, stage bool, hook applyHook) error {
	idx, err := readIndex(gitDir)
	if err != nil {
		return err
	}
	before, err := changedPaths(ctx, repo)
	if err != nil {
		return err
	}
	intended := map[string]struct{}{}
	var snapRels []string
	for _, p := range paths {
		intended[p] = struct{}{}
		snapRels = append(snapRels, p)
	}
	for p := range before {
		if _, ok := intended[p]; !ok {
			snapRels = append(snapRels, p)
		}
	}
	snap, err := snapshotPaths(repo, snapRels)
	if err != nil {
		return err
	}
	if _, err := runGitInput(ctx, repo, patch, "apply", "-p1"); err != nil {
		_ = snap.restore()
		_ = idx.restore()
		return err
	}
	if hook != nil {
		if err := hook(); err != nil {
			_ = snap.restore()
			_ = idx.restore()
			return err
		}
	}
	after, err := changedPaths(ctx, repo)
	if err != nil {
		_ = snap.restore()
		_ = idx.restore()
		return err
	}
	extras := map[string]struct{}{}
	for p := range after {
		if _, ok := intended[p]; ok {
			continue
		}
		if _, ok := before[p]; !ok {
			extras[p] = struct{}{}
			continue
		}
		if _, snapshotted := snap.byRel[p]; snapshotted && snap.changed(p) {
			extras[p] = struct{}{}
		}
	}
	for p := range before {
		if _, ok := intended[p]; ok {
			continue
		}
		if _, snapshotted := snap.byRel[p]; snapshotted && snap.changed(p) {
			extras[p] = struct{}{}
		}
	}
	if len(extras) > 0 {
		_ = snap.restore()
		names := make([]string, 0, len(extras))
		for p := range extras {
			names = append(names, p)
		}
		removeRels(repo, names)
		_ = idx.restore()
		return fmt.Errorf("unexpected paths: %s", strings.Join(names, ", "))
	}
	// Drop any stat-cache refresh from the checks above, then stage from the
	// original index so review-branch stays byte-identical and review only
	// changes the paths git add names.
	if err := idx.restore(); err != nil {
		_ = snap.restore()
		return err
	}
	if !stage {
		return nil
	}
	if err := gitAdd(ctx, repo, paths); err != nil {
		_ = snap.restore()
		_ = idx.restore()
		return err
	}
	return nil
}

func gitAdd(ctx context.Context, repo string, paths []string) error {
	args := []string{"add", "--"}
	for _, p := range paths {
		args = append(args, filepath.FromSlash(p))
	}
	_, err := runGit(ctx, repo, args...)
	return err
}

func changedPaths(ctx context.Context, repo string) (map[string]struct{}, error) {
	set := map[string]struct{}{}
	for _, args := range [][]string{
		{"diff", "--name-only", "-z", "HEAD"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		out, err := runGit(ctx, repo, args...)
		if err != nil {
			return nil, err
		}
		for _, p := range bytes.Split(out, []byte{0}) {
			if len(p) == 0 {
				continue
			}
			set[string(p)] = struct{}{}
		}
	}
	return set, nil
}

func runGit(ctx context.Context, repo string, args ...string) ([]byte, error) {
	return runGitInput(ctx, repo, "", args...)
}

func runGitInput(ctx context.Context, repo, stdin string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	full := append([]string{"-C", repo, "-c", "apply.whitespace=nowarn"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := oneLine(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	return out, nil
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var kept []string
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			kept = append(kept, ln)
		}
	}
	if len(kept) > 4 {
		kept = kept[:4]
	}
	return strings.Join(kept, "; ")
}

type indexSnap struct {
	path string
	data []byte
}

func readIndex(gitDir string) (indexSnap, error) {
	p := os.Getenv("GIT_INDEX_FILE")
	if p == "" {
		p = filepath.Join(gitDir, "index")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return indexSnap{}, err
	}
	return indexSnap{path: p, data: b}, nil
}

func (s indexSnap) restore() error {
	if s.path == "" {
		return nil
	}
	cur, err := os.ReadFile(s.path)
	if err == nil && bytes.Equal(cur, s.data) {
		return nil
	}
	return os.WriteFile(s.path, s.data, 0o644)
}

type savedFile struct {
	rel     string
	abs     string
	existed bool
	symlink bool
	target  string
	data    []byte
	mode    os.FileMode
}

type treeSnap struct {
	files []savedFile
	byRel map[string]savedFile
}

func snapshotPaths(repo string, rels []string) (treeSnap, error) {
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		root = repo
	}
	seen := map[string]bool{}
	var snap treeSnap
	snap.byRel = map[string]savedFile{}
	for _, rel := range rels {
		if seen[rel] {
			continue
		}
		seen[rel] = true
		clean, ok := cleanRel(rel)
		if !ok {
			continue
		}
		abs, ok := lexicalAbs(root, clean)
		if !ok {
			continue
		}
		sf := savedFile{rel: clean, abs: abs, mode: 0o644}
		info, err := os.Lstat(abs)
		if err != nil {
			if os.IsNotExist(err) {
				snap.files = append(snap.files, sf)
				snap.byRel[clean] = sf
				continue
			}
			return treeSnap{}, err
		}
		sf.existed = true
		sf.mode = info.Mode()
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(abs)
			if err != nil {
				return treeSnap{}, err
			}
			sf.symlink = true
			sf.target = target
		} else if info.Mode().IsRegular() {
			data, err := os.ReadFile(abs)
			if err != nil {
				return treeSnap{}, err
			}
			sf.data = data
		}
		snap.files = append(snap.files, sf)
		snap.byRel[clean] = sf
	}
	return snap, nil
}

func (s treeSnap) restore() error {
	for _, f := range s.files {
		if !f.existed {
			if err := os.Remove(f.abs); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		if f.symlink {
			if err := os.Remove(f.abs); err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := os.Symlink(f.target, f.abs); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(f.abs), 0o755); err != nil {
			return err
		}
		mode := f.mode.Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(f.abs, f.data, mode); err != nil {
			return err
		}
	}
	return nil
}

func (s treeSnap) changed(rel string) bool {
	f, ok := s.byRel[rel]
	if !ok {
		return true
	}
	abs := f.abs
	info, err := os.Lstat(abs)
	if err != nil {
		return f.existed || !os.IsNotExist(err)
	}
	if !f.existed {
		return true
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if !f.symlink {
			return true
		}
		target, err := os.Readlink(abs)
		return err != nil || target != f.target
	}
	if f.symlink || !info.Mode().IsRegular() {
		return true
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return true
	}
	return !bytes.Equal(data, f.data)
}

func removeRels(repo string, rels []string) {
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		root = repo
	}
	for _, rel := range rels {
		clean, ok := cleanRel(rel)
		if !ok || !pathInsideWorktree(repo, clean) {
			continue
		}
		_ = os.Remove(filepath.Join(root, filepath.FromSlash(clean)))
	}
}
