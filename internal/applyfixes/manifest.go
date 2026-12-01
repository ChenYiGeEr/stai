// Package applyfixes implements `stai apply-fixes` and the on-disk review
// manifest it reads.
//
// The manifest lives at .git/stai-review-fixes.json. `stai review` and
// `stai review-branch` write it; this package also reads it. It is never
// committed. auto_apply is not read.
package applyfixes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	// ManifestName is the file inside the repository's git directory.
	ManifestName = "stai-review-fixes.json"
	// SourceReview is a manifest produced for `stai review` (staged diff).
	// Accepting an entry writes the worktree and git-adds the affected paths.
	SourceReview = "review"
	// SourceReviewBranch is a manifest produced for `stai review-branch`.
	// Accepting an entry writes the worktree only.
	SourceReviewBranch = "review-branch"

	maxManifestBytes = 32 << 20
)

// Manifest is the on-disk list. Version 1 (or an omitted version) is the
// shape this command reads. files are repo-relative paths from the review
// diff, as `git diff --name-only` prints them; every path a patch touches
// must be listed, including both sides of a rename.
type Manifest struct {
	Version int      `json:"version"`
	Source  string   `json:"source"`
	Files   []string `json:"files"`
	Entries []Entry  `json:"entries"`
}

// Entry is one adoptable fix. Patch is a unified diff. The other fields are
// display-only and may be omitted.
type Entry struct {
	Patch        string `json:"patch"`
	Location     string `json:"location,omitempty"`
	Message      string `json:"message,omitempty"`
	SuggestedFix string `json:"suggested_fix,omitempty"`
}

func (m Manifest) validate() error {
	if m.Version != 0 && m.Version != 1 {
		return fmt.Errorf("version %d", m.Version)
	}
	if m.Source != SourceReview && m.Source != SourceReviewBranch {
		return fmt.Errorf("source %q", m.Source)
	}
	return nil
}

func loadManifest(path string) (Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Manifest{}, err
	}
	if info.IsDir() {
		return Manifest{}, fmt.Errorf("manifest path is a directory")
	}
	if info.Size() > maxManifestBytes {
		return Manifest{}, fmt.Errorf("manifest exceeds %d bytes", maxManifestBytes)
	}
	dec := json.NewDecoder(io.LimitReader(f, maxManifestBytes+1))
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// errNotDiff marks text that is not an adoptable unified diff.
var errNotDiff = errors.New("not a unified diff")

// IsUnifiedDiff reports whether patch parses as a unified diff. A diff whose
// paths are outside the worktree still counts: apply-fixes skips those later.
func IsUnifiedDiff(patch string) bool {
	_, err := parseUnified(patch)
	return err == nil
}

// DiffFiles lists the repo-relative paths a review diff touches. The names
// match the paths apply-fixes compares against the manifest file list.
func DiffFiles(diff string) []string {
	parsed, err := parseUnified(diff)
	if err != nil {
		return []string{}
	}
	if parsed.paths == nil {
		return []string{}
	}
	return parsed.paths
}

// WriteManifest replaces .git/stai-review-fixes.json with m. An empty entry
// list removes the file so a previous run cannot be read as this one.
func WriteManifest(repo string, m Manifest) error {
	if len(m.Entries) == 0 {
		return ClearManifest(repo)
	}
	if err := m.validate(); err != nil {
		return err
	}
	path, err := manifestFile(repo)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ClearManifest removes a leftover manifest. A missing file is not an error.
func ClearManifest(repo string) error {
	path, err := manifestFile(repo)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func manifestFile(repo string) (string, error) {
	gdir, err := absoluteGitDir(repo)
	if err != nil {
		return "", err
	}
	return manifestPath(gdir), nil
}
