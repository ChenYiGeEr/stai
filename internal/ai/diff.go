package ai

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// bundleSuffixRe strips locale/platform/test suffixes so related files
// (message_en.properties + message_zh.properties, foo.go + foo_test.go,
// term_darwin.go + term_linux.go) share one bundle key.
var bundleSuffixRe = regexp.MustCompile(
	`_(en|zh(-[A-Za-z]{2,4})?|ja|ko|ru|fr|de|es|it|pt|da|darwin|linux|windows|other|test|spec)$`)

// reorderDiff reorders a diff's per-file chunks so related files are
// adjacent; groupDiff then naturally packs them into the same group.
// With bundle=false (or a single-file diff) the input is returned as-is.
func reorderDiff(diff []byte, bundle bool) []byte {
	if !bundle {
		return diff
	}
	chunks := splitDiffFiles(diff)
	if len(chunks) <= 1 {
		return diff
	}
	type keyed struct {
		key   string
		order int
	}
	keys := make([]keyed, len(chunks))
	for i, ch := range chunks {
		keys[i] = keyed{bundleKey(diffFilePaths(ch)), i}
	}
	sort.SliceStable(keys, func(a, b int) bool { return keys[a].key < keys[b].key })
	var out bytes.Buffer
	for _, k := range keys {
		out.Write(chunks[k.order])
	}
	return out.Bytes()
}

// bundleKey derives the bundling key from a chunk's file paths: files in
// the same directory whose names share a stripped base and extension are
// related. A chunk with no parseable path (e.g. the diff preamble) sorts
// first.
func bundleKey(paths []string) string {
	if len(paths) == 0 {
		return "\x00\x00"
	}
	p := paths[0]
	dir, base := path.Split(p)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	stem = bundleSuffixRe.ReplaceAllString(stem, "")
	return dir + "\x00" + stem + ext
}

// diffFilePaths lists the new-file paths a diff chunk touches (the
// "+++ b/<path>" headers); deleted files ("/dev/null") are skipped.
func diffFilePaths(chunk []byte) []string {
	var out []string
	for _, line := range strings.Split(string(chunk), "\n") {
		if !strings.HasPrefix(line, "+++ ") {
			continue
		}
		p := strings.TrimPrefix(strings.TrimSpace(line), "+++ ")
		p = strings.TrimPrefix(p, "b/")
		if p == "/dev/null" || p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

// allDiffFilePaths returns the deduplicated list of all file paths touched by
// a diff (including deleted files via "diff --git a/<p> b/<p>" headers) in
// appearance order, used to give multi-group reviews whole-change context.
func allDiffFilePaths(diff []byte) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "/dev/null" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	inHunk := false
	for _, line := range strings.Split(string(diff), "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			inHunk = false
			rest := strings.TrimPrefix(line, "diff --git ")
			if idx := strings.LastIndex(rest, " b/"); idx >= 0 {
				add(rest[idx+3:])
			}
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
			continue
		}
		if !inHunk && strings.HasPrefix(line, "+++ ") {
			p := strings.TrimPrefix(strings.TrimSpace(line), "+++ ")
			p = strings.TrimPrefix(p, "b/")
			add(p)
		}
	}
	return out
}

// groupDiff splits a diff into review groups: each file becomes a chunk
// (split on "diff --git" headers), chunks are batched into groups whose
// combined changed-line count (added + removed, excluding file headers)
// stays <= maxLines. A single file always stays whole when maxChars <= 0.
func groupDiff(diff []byte, maxLines int) [][]byte {
	return groupDiffWithLimit(diff, maxLines, 0)
}

// groupDiffWithLimit behaves like groupDiff, and additionally splits any
// single-file chunk that exceeds maxChars (> 0) along "@@" hunk boundaries
// (repeating the file header on each sub-chunk) so large single-file edits
// are reviewed completely instead of losing tail hunks to truncation.
func groupDiffWithLimit(diff []byte, maxLines, maxChars int) [][]byte {
	if maxLines <= 0 && (maxChars <= 0 || len(diff) <= maxChars) {
		return [][]byte{diff}
	}
	rawChunks := splitDiffFiles(diff)
	var chunks [][]byte
	for _, ch := range rawChunks {
		if maxChars > 0 && len(ch) > maxChars {
			chunks = append(chunks, splitLargeFileChunk(ch, maxChars)...)
		} else {
			chunks = append(chunks, ch)
		}
	}
	if len(chunks) <= 1 {
		return [][]byte{diff}
	}
	var groups [][]byte
	var cur strings.Builder
	curLines := 0
	flush := func() {
		if cur.Len() > 0 {
			groups = append(groups, []byte(cur.String()))
			cur.Reset()
			curLines = 0
		}
	}
	for _, ch := range chunks {
		n := changedLines(ch)
		exceedsLines := maxLines > 0 && curLines+n > maxLines
		exceedsChars := maxChars > 0 && cur.Len()+len(ch) > maxChars
		if cur.Len() > 0 && (exceedsLines || exceedsChars) {
			flush()
		}
		cur.Write(ch)
		curLines += n
	}
	flush()
	return groups
}

// splitLargeFileChunk splits one single-file diff chunk along "@@" hunk
// headers so every returned sub-chunk keeps the original file header and
// stays within maxChars when individual hunks fit. A chunk with 0 or 1 hunks
// is returned unchanged.
func splitLargeFileChunk(chunk []byte, maxChars int) [][]byte {
	if maxChars <= 0 || len(chunk) <= maxChars {
		return [][]byte{chunk}
	}
	s := string(chunk)
	var hunkStarts []int
	rest := s
	offset := 0
	for {
		i := strings.Index(rest, "\n@@ ")
		if i < 0 {
			break
		}
		hunkStarts = append(hunkStarts, offset+i+1)
		offset += i + 1
		rest = s[offset:]
	}
	if len(hunkStarts) <= 1 {
		return [][]byte{chunk}
	}

	header := s[:hunkStarts[0]]
	hunks := make([]string, 0, len(hunkStarts))
	for i, start := range hunkStarts {
		end := len(s)
		if i+1 < len(hunkStarts) {
			end = hunkStarts[i+1]
		}
		hunks = append(hunks, s[start:end])
	}

	var parts [][]byte
	var cur strings.Builder
	cur.WriteString(header)
	hasHunk := false
	for _, h := range hunks {
		if hasHunk && cur.Len()+len(h) > maxChars {
			parts = append(parts, []byte(cur.String()))
			cur.Reset()
			cur.WriteString(header)
			hasHunk = false
		}
		cur.WriteString(h)
		hasHunk = true
	}
	if hasHunk {
		parts = append(parts, []byte(cur.String()))
	}
	return parts
}

// splitDiffFiles cuts a diff into per-file chunks on "diff --git" headers,
// keeping each header with its chunk.
func splitDiffFiles(diff []byte) [][]byte {
	s := string(diff)
	var starts []int
	rest := s
	offset := 0
	for {
		i := strings.Index(rest, "\ndiff --git ")
		if i < 0 {
			break
		}
		starts = append(starts, offset+i+1)
		offset += i + 1
		rest = s[offset:]
	}
	if len(starts) == 0 {
		return [][]byte{diff}
	}
	var chunks [][]byte
	prev := 0
	for _, k := range starts {
		chunks = append(chunks, []byte(s[prev:k]))
		prev = k
	}
	chunks = append(chunks, []byte(s[prev:]))
	return chunks
}

// parseDiffRanges returns the new-file line ranges each diff path touches.
// The map key is the new path (the "+++ b/<path>" form); a deleted file is
// absent because its +++ header is /dev/null.
func parseDiffRanges(diff []byte) map[string][][2]int {
	ranges := map[string][][2]int{}
	filePath := ""
	inHunk := false
	for _, line := range strings.Split(string(diff), "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			inHunk = false
			continue
		}
		if !inHunk && strings.HasPrefix(line, "+++ ") {
			p := strings.TrimPrefix(strings.TrimSpace(line), "+++ ")
			p = strings.TrimPrefix(p, "b/")
			if p == "/dev/null" {
				filePath = ""
				continue
			}
			filePath = p
			continue
		}
		if filePath == "" || !strings.HasPrefix(line, "@@ ") {
			continue
		}
		inHunk = true
		// @@ -<old>[,<n>] +<new>[,<n>] @@
		plus := strings.Index(line, "+")
		if plus < 0 {
			continue
		}
		rest := line[plus+1:]
		if end := strings.IndexByte(rest, ' '); end >= 0 {
			rest = rest[:end]
		}
		parts := strings.SplitN(rest, ",", 2)
		start, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		count := 1
		if len(parts) == 2 {
			if n, err := strconv.Atoi(parts[1]); err == nil {
				count = n
			}
		}
		if count > 0 {
			ranges[filePath] = append(ranges[filePath], [2]int{start, start + count - 1})
		}
	}
	return ranges
}

// changedLines counts added and removed lines in a diff chunk, excluding
// the +++/--- file headers.
func changedLines(chunk []byte) int {
	n := 0
	for _, line := range strings.Split(string(chunk), "\n") {
		if (strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++")) ||
			(strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---")) {
			n++
		}
	}
	return n
}

// hasGoFiles reports whether a diff chunk touches Go source files.
func hasGoFiles(chunk []byte) bool {
	for _, langID := range diffLanguages(chunk) {
		if langID == "go" {
			return true
		}
	}
	return false
}

// diffLanguages detects which languages with built-in review checklists are
// touched by chunk, returning deduplicated language keys in stable order.
func diffLanguages(chunk []byte) []string {
	seen := map[string]bool{}
	for _, p := range diffFilePaths(chunk) {
		switch strings.ToLower(path.Ext(p)) {
		case ".go":
			seen["go"] = true
		case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
			seen["js"] = true
		case ".py":
			seen["py"] = true
		case ".rs":
			seen["rs"] = true
		case ".java", ".kt", ".kts":
			seen["jvm"] = true
		}
	}
	order := []string{"go", "js", "py", "rs", "jvm"}
	var out []string
	for _, id := range order {
		if seen[id] {
			out = append(out, id)
		}
	}
	return out
}

// diffStats counts touched files and changed lines (additions + deletions)
// in a unified diff, driving the body/no-body rule told to the model. Lines
// are only counted inside a hunk, so a removed line that starts with "--"
// is still a change, while ---/+++ file headers are not.
func diffStats(diff []byte) (files, changedLines int) {
	inHunk := false
	for _, line := range strings.Split(string(diff), "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git"):
			files++
			inHunk = false
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk:
			// file header lines (index, ---, +++, mode, ...)
		case strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-"):
			changedLines++
		}
	}
	return files, changedLines
}

// diffStatsLine tells the model how many files and lines changed, in the
// active language.
func diffStatsLine(files, changedLines int, en bool) string {
	if en {
		return fmt.Sprintf("Stats: %d files, %d changed lines (additions + deletions).", files, changedLines)
	}
	return fmt.Sprintf("改动统计:%d 个文件,%d 行变更(增删合计)。", files, changedLines)
}

// truncateUTF8 cuts s to at most n bytes without splitting a multi-byte rune.
func truncateUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// cleanMessage strips markdown fences, surrounding quotes and stray
// whitespace the model may add around the message.
func cleanMessage(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		// drop the opening fence line (``` or ```text) and the closing fence
		if idx := strings.Index(s, "\n"); idx >= 0 {
			s = s[idx+1:]
		}
		s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
	}
	s = strings.Trim(strings.TrimSpace(s), `"'`)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
