package git

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxPRTemplateBytes = 16 * 1024

var defaultPRTemplateCandidates = []string{
	".github/pull_request_template.md",
	".github/PULL_REQUEST_TEMPLATE.md",
	"docs/pull_request_template.md",
	"docs/PULL_REQUEST_TEMPLATE.md",
	"PULL_REQUEST_TEMPLATE.md",
	".gitlab/merge_request_templates/Default.md",
}

// FindPRTemplate locates and reads the repository's PR description template.
// When explicitPath is non-empty, only that path is checked (and an error is
// returned if missing or outside the repository). Otherwise common GitHub and
// GitLab template paths are probed in priority order; returning ("", "", nil)
// when none exists. Symlink containment inside repoRoot is always enforced so
// a repository's .stai.toml cannot read files outside the repository.
func FindPRTemplate(repoDir, explicitPath string) (relPath string, content string, err error) {
	root, rerr := RepoRootAt(repoDir)
	if rerr != nil {
		if explicitPath != "" {
			return "", "", rerr
		}
		return "", "", nil
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", fmt.Errorf("resolving repo root: %w", err)
	}

	readContained := func(candidate string) (string, string, error) {
		p := candidate
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		realPath, serr := filepath.EvalSymlinks(p)
		if serr != nil {
			return "", "", serr
		}
		rel, rerr := filepath.Rel(realRoot, realPath)
		if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", "", fmt.Errorf("pr template %q is outside repository", candidate)
		}
		info, serr := os.Stat(realPath)
		if serr != nil {
			return "", "", serr
		}
		if info.IsDir() {
			return "", "", fmt.Errorf("pr template %q is a directory", candidate)
		}
		f, rerr := os.Open(realPath)
		if rerr != nil {
			return "", "", rerr
		}
		data, rerr := io.ReadAll(io.LimitReader(f, maxPRTemplateBytes))
		_ = f.Close()
		if rerr != nil {
			return "", "", rerr
		}
		// LimitReader may split at most one trailing multi-byte UTF-8 rune (<= 3 bytes).
		for i := 0; i < 3 && len(data) > 0 && !utf8.Valid(data); i++ {
			data = data[:len(data)-1]
		}
		if !utf8.Valid(data) {
			return "", "", fmt.Errorf("pr template %q is not valid UTF-8 text", candidate)
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			return "", "", nil
		}
		return filepath.ToSlash(rel), text, nil
	}

	if explicitPath != "" {
		return readContained(explicitPath)
	}
	for _, cand := range defaultPRTemplateCandidates {
		rel, body, cerr := readContained(cand)
		if cerr != nil {
			continue
		}
		if body != "" {
			return rel, body, nil
		}
	}
	return "", "", nil
}
