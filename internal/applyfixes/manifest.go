// Package applyfixes implements `stai apply-fixes`.
//
// The manifest at .git/stai-review-fixes.json is read, never written, and
// never committed. This group does not teach `stai review` to produce that
// file; callers (and the proof fixtures) write a slice-compliant manifest
// themselves. auto_apply is not read.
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
