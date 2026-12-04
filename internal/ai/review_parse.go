package ai

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/applyfixes"
)

var reviewFinding = regexp.MustCompile(`(?i)^\[(high|medium|low)\]\s*([^\s]+)\s*-\s*(.+)$`)

// splitLocation parses a finding location like "path/to/file.go:42" into its
// path and line. A location without a trailing integer (e.g. "path/to/file.go"
// or "path:colon:name") yields line 0, meaning "file-level finding".
func splitLocation(loc string) (path string, line int) {
	i := strings.LastIndex(loc, ":")
	if i < 0 {
		return loc, 0
	}
	n, err := strconv.Atoi(loc[i+1:])
	if err != nil {
		return loc, 0
	}
	return loc[:i], n
}

// filterValidLocations drops findings whose location cannot be confirmed
// inside the reviewed diff, protecting against drifted file names or line
// numbers in the model reply. It returns the input slice unchanged when
// validation is disabled or the diff could not be parsed.
func (c *Client) filterValidLocations(p ReviewParams, findings []Finding, ranges map[string][][2]int) []Finding {
	if !p.ValidateLocations || ranges == nil {
		return findings
	}
	kept := findings[:0]
	for _, f := range findings {
		if f.Location == "" {
			kept = append(kept, f)
			continue
		}
		filePath, line := splitLocation(f.Location)
		rs, ok := ranges[filePath]
		if !ok {
			c.logDroppedLocation(p, f, "file not in diff")
			continue
		}
		if line == 0 {
			kept = append(kept, f)
			continue
		}
		valid := false
		for _, r := range rs {
			if line >= r[0] && line <= r[1] {
				valid = true
				break
			}
		}
		if !valid {
			c.logDroppedLocation(p, f, "line out of diff range")
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

func (c *Client) logDroppedLocation(p ReviewParams, f Finding, why string) {
	if p.Logf != nil {
		p.Logf("review location dropped (%s): %s", why, f.line())
	}
}

// severityRank orders findings high → medium → low; advisory findings
// (empty severity) rank last — without the "" entry Go's zero value would
// tie them with high.
var severityRank = map[string]int{"high": 0, "medium": 1, "low": 2, "": 3}

// sortFindings orders findings high → medium → low → advisory, keeping the
// order within one severity stable.
func sortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		return severityRank[findings[i].Severity] < severityRank[findings[j].Severity]
	})
}

// line renders a finding in its canonical "[sev] location - message" form,
// used as the merge/dedup key across retry rounds.
func (f Finding) line() string {
	switch {
	case f.Severity == "":
		return "[?] " + f.Message
	case f.Location != "":
		return fmt.Sprintf("[%s] %s - %s", f.Severity, f.Location, f.Message)
	default:
		return fmt.Sprintf("[%s] %s", f.Severity, f.Message)
	}
}

// mergeFindings appends findings that are not already present (exact line
// match), preserving order. A later copy may fill in a one-line suggestion
// or a unified diff the earlier copy did not have.
func mergeFindings(existing, added []Finding) []Finding {
	seen := make(map[string]int, len(existing))
	for i, f := range existing {
		seen[f.line()] = i
	}
	for _, f := range added {
		if i, ok := seen[f.line()]; ok {
			if existing[i].SuggestedFix == "" && f.SuggestedFix != "" {
				existing[i].SuggestedFix = f.SuggestedFix
			}
			if existing[i].Patch == "" && f.Patch != "" {
				existing[i].Patch = f.Patch
			}
			continue
		}
		seen[f.line()] = len(existing)
		existing = append(existing, f)
	}
	return existing
}

// fixLinePrefixes are the suggestion-line markers a model may emit; the
// parser accepts both languages so a reply is understood regardless of the
// active output language.
var fixLinePrefixes = []string{"> 建议修改:", "> Suggested fix:"}

// splitFixLine strips a known fix-line prefix, returning the suggestion
// body and whether the line was a fix line at all.
func splitFixLine(line string) (body string, ok bool) {
	for _, p := range fixLinePrefixes {
		if strings.HasPrefix(line, p) {
			return strings.TrimSpace(strings.TrimPrefix(line, p)), true
		}
	}
	return "", false
}

// parseReview splits a model reply into findings and unparsable lines.
// A suggestion line is attached to a finding only when it directly
// follows that finding's line — any blank or other line in between resets the
// association, so a stray suggestion can never bind to the wrong finding.
// Patches are not collected; that is the pre-slice behavior used when
// suggest_fixes is off.
func parseReview(raw string) (findings []Finding, bad []string) {
	return parseReviewMode(raw, false)
}

// parseReviewMode is parseReview. When allowPatch is true, a unified diff
// placed immediately after a finding or its one-line suggestion is kept on
// that finding. A block that is not a unified diff is not adoptable and is
// not turned into extra findings, so the review does not fail for it.
func parseReviewMode(raw string, allowPatch bool) (findings []Finding, bad []string) {
	s := cleanMessage(raw)
	if s == "" || strings.EqualFold(s, "OK") || meansNoIssues(s) && !strings.Contains(s, "[") {
		return nil, nil
	}
	lines := strings.Split(s, "\n")
	lastIdx := -1
	prevWasFinding := false
	afterFix := false
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			prevWasFinding = false
			afterFix = false
			continue
		}
		if m := reviewFinding.FindStringSubmatch(line); m != nil {
			findings = append(findings, Finding{
				Severity: strings.ToLower(m[1]),
				Location: m[2],
				Message:  strings.TrimSpace(m[3]),
			})
			lastIdx = len(findings) - 1
			prevWasFinding = true
			afterFix = false
			continue
		}
		if prevWasFinding {
			if body, ok := splitFixLine(line); ok {
				findings[lastIdx].SuggestedFix = body
				prevWasFinding = false
				afterFix = true
				continue
			}
		}
		if allowPatch && lastIdx >= 0 && (prevWasFinding || afterFix) && diffStart(line) {
			patch, next := collectPatch(lines, i)
			i = next - 1
			prevWasFinding = false
			afterFix = false
			if applyfixes.IsUnifiedDiff(patch) {
				findings[lastIdx].Patch = patch
			}
			continue
		}
		bad = append(bad, line)
		prevWasFinding = false
		afterFix = false
	}
	return findings, bad
}

func diffStart(line string) bool {
	switch {
	case strings.HasPrefix(line, "diff --git "):
		return true
	case strings.HasPrefix(line, "--- "):
		return true
	case strings.HasPrefix(line, "+++ "):
		return true
	case strings.HasPrefix(line, "```"):
		return true
	default:
		return false
	}
}

// collectPatch reads a unified diff starting at lines[start]. The returned
// index is the first line the caller should examine next. Context lines keep
// their leading space; only the caller's trimmed copy is used to detect the
// start.
func collectPatch(lines []string, start int) (string, int) {
	var b strings.Builder
	i := start
	if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
		i++
		for i < len(lines) {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
				i++
				break
			}
			b.WriteString(strings.TrimRight(lines[i], "\r"))
			b.WriteByte('\n')
			i++
		}
		return b.String(), i
	}
	for i < len(lines) {
		raw := strings.TrimRight(lines[i], "\r")
		trim := strings.TrimSpace(raw)
		if trim == "" {
			break
		}
		if i != start && reviewFinding.MatchString(trim) {
			break
		}
		if i != start && strings.HasPrefix(trim, "```") {
			i++
			break
		}
		b.WriteString(raw)
		b.WriteByte('\n')
		i++
	}
	return b.String(), i
}

// meansNoIssues recognizes replies like "无问题" or "no issues found" that
// some models emit instead of the bare OK token.
func meansNoIssues(s string) bool {
	if strings.Contains(s, "无问题") {
		return true
	}
	return strings.Contains(strings.ToLower(s), "no issues")
}
