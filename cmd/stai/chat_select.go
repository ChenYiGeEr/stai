package main

import (
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// csiRe matches ANSI CSI escape sequences (SGR colors, cursor controls, etc.).
var csiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

type textSelection struct {
	active   bool
	dragging bool
	startRow int
	startCol int
	endRow   int
	endCol   int
}

func (s textSelection) normalized() (r0, c0, r1, c1 int) {
	if s.startRow < s.endRow || (s.startRow == s.endRow && s.startCol <= s.endCol) {
		return s.startRow, s.startCol, s.endRow, s.endCol
	}
	return s.endRow, s.endCol, s.startRow, s.startCol
}

func (s textSelection) isEmpty() bool {
	if !s.active {
		return true
	}
	r0, c0, r1, c1 := s.normalized()
	return r0 == r1 && c0 == c1
}

// extractSelectionText extracts plain text (with ANSI sequences stripped and
// trailing padding spaces trimmed) from the selected cell range in content.
func extractSelectionText(content string, sel textSelection) string {
	if sel.isEmpty() {
		return ""
	}
	lines := strings.Split(content, "\n")
	if len(lines) == 0 {
		return ""
	}
	r0, c0, r1, c1 := sel.normalized()
	if r0 < 0 {
		r0 = 0
	}
	if r1 >= len(lines) {
		r1 = len(lines) - 1
	}
	if r0 > r1 {
		return ""
	}

	var out []string
	for r := r0; r <= r1; r++ {
		plain := csiRe.ReplaceAllString(lines[r], "")
		startCol := 0
		endCol := math.MaxInt
		if r == r0 {
			startCol = c0
		}
		if r == r1 {
			endCol = c1
		}
		seg := sliceLineByCols(plain, startCol, endCol)
		seg = strings.TrimRight(seg, " ")
		out = append(out, seg)
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

// sliceLineByCols returns runes from plain whose display column overlaps the
// inclusive range [startCol, endCol].
func sliceLineByCols(plain string, startCol, endCol int) string {
	if startCol > endCol {
		return ""
	}
	var b strings.Builder
	col := 0
	for _, r := range plain {
		rw := 1
		if isWideRune(r) {
			rw = 2
		}
		runeEnd := col + rw - 1
		if runeEnd >= startCol && col <= endCol {
			b.WriteRune(r)
		}
		col += rw
		if col > endCol {
			break
		}
	}
	return b.String()
}

// applySelectionHighlight overlays reverse-video ANSI highlighting (\x1b[7m /
// \x1b[27m) onto the selected range of an already ANSI-styled viewport string
// without disturbing underlying foreground colors or multi-byte UTF-8 glyphs.
func applySelectionHighlight(content string, sel textSelection) string {
	if sel.isEmpty() {
		return content
	}
	lines := strings.Split(content, "\n")
	if len(lines) == 0 {
		return content
	}
	r0, c0, r1, c1 := sel.normalized()
	if r0 < 0 {
		r0 = 0
	}
	if r1 >= len(lines) {
		r1 = len(lines) - 1
	}
	if r0 > r1 {
		return content
	}

	for r := r0; r <= r1; r++ {
		startCol := 0
		endCol := math.MaxInt
		if r == r0 {
			startCol = c0
		}
		if r == r1 {
			endCol = c1
		}
		lines[r] = highlightANSILine(lines[r], startCol, endCol)
	}
	return strings.Join(lines, "\n")
}

func highlightANSILine(line string, startCol, endCol int) string {
	if startCol > endCol || line == "" {
		return line
	}
	var b strings.Builder
	b.Grow(len(line) + 16)

	col := 0
	inHL := false
	i := 0
	for i < len(line) {
		// Copy CSI escape sequences verbatim; if currently highlighted,
		// re-assert reverse video right after any SGR sequence so embedded
		// resets (\x1b[0m) never cancel the selection highlight mid-line.
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			loc := csiRe.FindStringIndex(line[i:])
			if loc != nil && loc[0] == 0 {
				seq := line[i : i+loc[1]]
				b.WriteString(seq)
				if inHL && strings.HasSuffix(seq, "m") {
					b.WriteString("\x1b[7m")
				}
				i += loc[1]
				continue
			}
		}

		r, size := utf8.DecodeRuneInString(line[i:])
		rw := 1
		if isWideRune(r) {
			rw = 2
		}
		runeEnd := col + rw - 1
		wantHL := runeEnd >= startCol && col <= endCol
		if wantHL && !inHL {
			b.WriteString("\x1b[7m")
			inHL = true
		} else if !wantHL && inHL {
			b.WriteString("\x1b[27m")
			inHL = false
		}
		b.WriteString(line[i : i+size])
		col += rw
		i += size
	}
	if inHL {
		b.WriteString("\x1b[27m")
	}
	return b.String()
}
