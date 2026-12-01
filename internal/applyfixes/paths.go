package applyfixes

import (
	"os"
	"path/filepath"
	"strings"
)

// pathInsideWorktree reports whether rel stays inside repoRoot after symlink
// resolution. A missing tail is allowed only when every existing ancestor
// stays inside the repository.
func pathInsideWorktree(repoRoot, rel string) bool {
	root, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return false
	}
	clean, ok := cleanRel(rel)
	if !ok {
		return false
	}
	cur := root
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if err != nil {
			if !os.IsNotExist(err) {
				return false
			}
			rest := next
			if i+1 < len(parts) {
				rest = filepath.Join(append([]string{next}, parts[i+1:]...)...)
			}
			return lexicalInside(root, rest)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(next)
			if err != nil || !lexicalInside(root, resolved) {
				return false
			}
			cur = resolved
			continue
		}
		if i != len(parts)-1 && !info.IsDir() {
			return false
		}
		cur = next
	}
	return lexicalInside(root, cur)
}

// lexicalAbs joins rel onto a symlink-resolved root without following a
// final symlink. Intermediate symlinks that point outside the repository
// are rejected so a snapshot never reads through them.
func lexicalAbs(root, rel string) (string, bool) {
	clean, ok := cleanRel(rel)
	if !ok {
		return "", false
	}
	cur := root
	parts := strings.Split(clean, "/")
	for i, part := range parts {
		next := filepath.Join(cur, part)
		if i == len(parts)-1 {
			if !lexicalInside(root, next) {
				return "", false
			}
			return next, true
		}
		info, err := os.Lstat(next)
		if err != nil {
			if !os.IsNotExist(err) {
				return "", false
			}
			rest := filepath.Join(append([]string{next}, parts[i+1:]...)...)
			if !lexicalInside(root, rest) {
				return "", false
			}
			return rest, true
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(next)
			if err != nil || !lexicalInside(root, resolved) {
				return "", false
			}
			cur = resolved
			continue
		}
		if !info.IsDir() {
			return "", false
		}
		cur = next
	}
	return "", false
}

func lexicalInside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
