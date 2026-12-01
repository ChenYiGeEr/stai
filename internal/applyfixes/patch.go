package applyfixes

import (
	"strconv"
	"strings"
)

const badOutside = "outside"

// parsedPatch is one unified diff. badKind is set when a path must not be
// handed to git apply (absolute, "..", or otherwise outside the worktree).
// paths are the repo-relative paths git apply -p1 would touch, when every
// path is lexically safe.
type parsedPatch struct {
	paths   []string
	badPath string
	badKind string
}

func parseUnified(patch string) (parsedPatch, error) {
	patch = strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(patch, "\n")
	var out parsedPatch
	seen := map[string]bool{}
	seenHunk := false
	for i := 0; i < len(lines); {
		line := lines[i]
		switch {
		case strings.HasPrefix(line, "diff --git "):
			a, b, ok := splitDiffGit(line[len("diff --git "):])
			if !ok {
				return parsedPatch{}, errNotDiff
			}
			notePath(&out, seen, a, true)
			notePath(&out, seen, b, true)
			i++
		case strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "+++ "):
			notePath(&out, seen, headerPath(line[4:]), true)
			i++
		case strings.HasPrefix(line, "rename from "):
			notePath(&out, seen, strings.TrimSpace(line[len("rename from "):]), false)
			i++
		case strings.HasPrefix(line, "rename to "):
			notePath(&out, seen, strings.TrimSpace(line[len("rename to "):]), false)
			i++
		case strings.HasPrefix(line, "copy from "):
			notePath(&out, seen, strings.TrimSpace(line[len("copy from "):]), false)
			i++
		case strings.HasPrefix(line, "copy to "):
			notePath(&out, seen, strings.TrimSpace(line[len("copy to "):]), false)
			i++
		case strings.HasPrefix(line, "@@"):
			oldN, newN, ok := hunkCounts(line)
			if !ok {
				return parsedPatch{}, errNotDiff
			}
			seenHunk = true
			i++
			for (oldN > 0 || newN > 0) && i < len(lines) {
				h := lines[i]
				switch {
				case strings.HasPrefix(h, "\\"):
					i++
				case strings.HasPrefix(h, "+"):
					newN--
					i++
				case strings.HasPrefix(h, "-"):
					oldN--
					i++
				case strings.HasPrefix(h, " "):
					oldN--
					newN--
					i++
				default:
					return parsedPatch{}, errNotDiff
				}
				if oldN < 0 || newN < 0 {
					return parsedPatch{}, errNotDiff
				}
			}
			if oldN != 0 || newN != 0 {
				return parsedPatch{}, errNotDiff
			}
		default:
			i++
		}
	}
	if !seenHunk {
		return parsedPatch{}, errNotDiff
	}
	if out.badKind == "" && len(out.paths) == 0 {
		return parsedPatch{}, errNotDiff
	}
	return out, nil
}

func notePath(out *parsedPatch, seen map[string]bool, raw string, p1 bool) {
	if out.badKind != "" {
		return
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "/dev/null" {
		return
	}
	raw = unquoteGit(raw)
	if raw == "/dev/null" {
		return
	}
	if unsafeRaw(raw) {
		out.badKind = badOutside
		out.badPath = raw
		return
	}
	rel := raw
	if p1 {
		slash := strings.IndexByte(raw, '/')
		if slash <= 0 {
			out.badKind = badOutside
			out.badPath = raw
			return
		}
		rel = raw[slash+1:]
	}
	clean, ok := cleanRel(rel)
	if !ok {
		out.badKind = badOutside
		out.badPath = raw
		return
	}
	if !seen[clean] {
		seen[clean] = true
		out.paths = append(out.paths, clean)
	}
}

func unsafeRaw(p string) bool {
	if p == "" || strings.ContainsAny(p, "\n\r\x00\\") {
		return true
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") {
		return true
	}
	if len(p) >= 2 && p[1] == ':' && isASCIIAlpha(p[0]) {
		return true
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// cleanRel keeps a slash-separated path that cannot escape the worktree.
// ".git" as a component is rejected so a patch cannot rewrite git metadata.
func cleanRel(p string) (string, bool) {
	if p == "" || strings.ContainsAny(p, "\n\r\x00\\") || strings.HasPrefix(p, "/") {
		return "", false
	}
	var parts []string
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "", ".":
			continue
		case "..", ".git":
			return "", false
		default:
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "/"), true
}

func reviewFileSet(files []string) map[string]struct{} {
	set := make(map[string]struct{}, len(files))
	for _, f := range files {
		f = unquoteGit(strings.TrimSpace(f))
		clean, ok := cleanRel(f)
		if !ok {
			continue
		}
		set[clean] = struct{}{}
	}
	return set
}

func headerPath(rest string) string {
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "\"") {
		if tok, ok := quotedToken(rest); ok {
			return tok
		}
	}
	if i := strings.IndexByte(rest, '\t'); i >= 0 {
		rest = rest[:i]
	}
	return strings.TrimSpace(rest)
}

func splitDiffGit(rest string) (string, string, bool) {
	toks, ok := scanTokens(strings.TrimSpace(rest))
	if !ok || len(toks) != 2 {
		return "", "", false
	}
	return toks[0], toks[1], true
}

func quotedToken(s string) (string, bool) {
	toks, ok := scanTokens(s)
	if !ok || len(toks) == 0 {
		return "", false
	}
	return toks[0], true
}

func scanTokens(s string) ([]string, bool) {
	var out []string
	i := 0
	for i < len(s) {
		for i < len(s) && s[i] == ' ' {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' {
			j := i + 1
			closed := false
			for j < len(s) {
				if s[j] == '\\' {
					if j+1 >= len(s) {
						return nil, false
					}
					j += 2
					continue
				}
				if s[j] == '"' {
					out = append(out, s[i:j+1])
					i = j + 1
					closed = true
					break
				}
				j++
			}
			if !closed {
				return nil, false
			}
			continue
		}
		j := i
		for j < len(s) && s[j] != ' ' {
			j++
		}
		out = append(out, s[i:j])
		i = j
	}
	return out, true
}

func unquoteGit(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	var b strings.Builder
	for i := 1; i < len(s)-1; i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s)-1 {
			return s
		}
		i++
		switch s[i] {
		case '\\', '"':
			b.WriteByte(s[i])
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		default:
			if s[i] < '0' || s[i] > '7' {
				return s
			}
			oct := []byte{s[i]}
			for n := 0; n < 2 && i+1 < len(s)-1 && s[i+1] >= '0' && s[i+1] <= '7'; n++ {
				i++
				oct = append(oct, s[i])
			}
			v, err := strconv.ParseInt(string(oct), 8, 32)
			if err != nil || v > 255 {
				return s
			}
			b.WriteByte(byte(v))
		}
	}
	return b.String()
}

func hunkCounts(line string) (int, int, bool) {
	if !strings.HasPrefix(line, "@@") {
		return 0, 0, false
	}
	rest := line[2:]
	end := strings.Index(rest, "@@")
	if end < 0 {
		return 0, 0, false
	}
	fields := strings.Fields(strings.TrimSpace(rest[:end]))
	if len(fields) < 2 {
		return 0, 0, false
	}
	oldN, ok1 := spanCount(fields[0], '-')
	newN, ok2 := spanCount(fields[1], '+')
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return oldN, newN, true
}

func spanCount(spec string, sign byte) (int, bool) {
	if len(spec) < 2 || spec[0] != sign {
		return 0, false
	}
	spec = spec[1:]
	if i := strings.IndexByte(spec, ','); i >= 0 {
		n, err := strconv.Atoi(spec[i+1:])
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	}
	return 1, true
}
