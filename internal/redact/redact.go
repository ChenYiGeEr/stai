// Package redact provides deterministic local secret scanning and redaction
// so plaintext credentials never leave the machine when diffs or files are
// sent to an LLM, while newly introduced secrets in diffs are surfaced as
// high-severity review findings with zero model latency.
package redact

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Options controls secret scanning behavior.
type Options struct {
	// AllowPatterns are optional regular expressions; a matched secret value
	// matching any pattern is ignored (useful for dummy test keys).
	AllowPatterns []string
}

// Hit records one secret detected on an added line of a unified diff.
type Hit struct {
	Rule string // e.g. "GITHUB_TOKEN", "PEM_PRIVATE_KEY"
	File string // repo-relative path from "+++ b/<path>"
	Line int    // 1-based new-file line number (0 if unknown)
}

type patternRule struct {
	name     string
	re       *regexp.Regexp
	submatch int // 0 = replace full match; >0 = replace only that capture group
	check    func(val string) bool
}

var (
	pemBeginRe = regexp.MustCompile(`-----BEGIN ([A-Z0-9 ]+ )?PRIVATE KEY-----`)
	pemEndRe   = regexp.MustCompile(`-----END ([A-Z0-9 ]+ )?PRIVATE KEY-----`)
)

var defaultRules = []patternRule{
	{
		name: "GITHUB_TOKEN",
		re:   regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b|\bgithub_pat_[A-Za-z0-9_]{22,}\b`),
	},
	{
		name: "GITLAB_TOKEN",
		re:   regexp.MustCompile(`\bglpat-[A-Za-z0-9\-_]{20,}\b`),
	},
	{
		name: "AWS_ACCESS_KEY",
		re:   regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	},
	{
		name: "SLACK_TOKEN",
		re:   regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z\-]{10,}\b`),
	},
	{
		name: "STRIPE_KEY",
		re:   regexp.MustCompile(`\b[rs]k_(?:live|test)_[0-9a-zA-Z]{16,}\b`),
	},
	{
		name: "ANTHROPIC_KEY",
		re:   regexp.MustCompile(`\bsk-ant-[A-Za-z0-9\-_]{20,}\b`),
	},
	{
		name: "OPENAI_KEY",
		re:   regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9\-_]{20,}\b`),
	},
	{
		name: "GOOGLE_API_KEY",
		re:   regexp.MustCompile(`\bAIza[0-9A-Za-z\-_]{35}\b`),
	},
	{
		name: "JWT",
		re:   regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	},
	{
		name:     "DB_PASSWORD",
		re:       regexp.MustCompile(`\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|amqp)://[^/\s:@]+:([^/\s@]{6,})@`),
		submatch: 1,
		check:    isLikelyRealSecret,
	},
	{
		name:     "BEARER_TOKEN",
		re:       regexp.MustCompile(`(?i)\bAuthorization\b\s*[:=]\s*["']?Bearer\s+([A-Za-z0-9._\-+/=]{20,})["']?`),
		submatch: 1,
		check:    isLikelyRealSecret,
	},
	{
		name:     "GENERIC_SECRET",
		re:       regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|private[_-]?key|client[_-]?secret|password|passwd)\b\s*[:=]\s*["']([^"'\s]{12,})["']`),
		submatch: 1,
		check:    isLikelyRealSecret,
	},
	{
		name:     "HIGH_ENTROPY_SECRET",
		re:       regexp.MustCompile(`(?i)\b[A-Z0-9_]*(?:TOKEN|SECRET|API_KEY|ACCESS_KEY|AUTH_KEY|PRIVATE_KEY|PASSWORD)\b\s*=\s*["']?([A-Za-z0-9_\-+/=.]{24,})["']?`),
		submatch: 1,
		check:    isHighEntropySecret,
	},
}

// ValidatePatterns checks that every regex in patterns compiles cleanly.
func ValidatePatterns(patterns []string) error {
	for _, p := range patterns {
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("invalid allow pattern %q: %w", p, err)
		}
	}
	return nil
}

func compileAllows(patterns []string) []*regexp.Regexp {
	if len(patterns) == 0 {
		return nil
	}
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		if re, err := regexp.Compile(p); err == nil {
			out = append(out, re)
		}
	}
	return out
}

func isAllowed(val string, allows []*regexp.Regexp) bool {
	for _, re := range allows {
		if re.MatchString(val) {
			return true
		}
	}
	return false
}

// isLikelyRealSecret filters obvious placeholders and template references out
// of generic key=value or DB password matches to keep false positives low.
func isLikelyRealSecret(val string) bool {
	if strings.HasPrefix(val, "<REDACTED") || strings.Contains(val, "${") || strings.HasPrefix(val, "$") {
		return false
	}
	lower := strings.ToLower(val)
	for _, ph := range []string{
		"example", "placeholder", "changeme", "your_", "your-", "replace",
		"dummy", "sample", "fake", "mock", "test_", "_test", "xxxx", "****",
		"redacted", "localhost",
	} {
		if strings.Contains(lower, ph) {
			return false
		}
	}
	// Require at least two character classes (e.g. letter + digit/symbol) to
	// avoid flagging plain words or snake_case identifiers.
	var hasLetter, hasDigit, hasOther bool
	for _, r := range val {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			hasLetter = true
		case r >= '0' && r <= '9':
			hasDigit = true
		default:
			hasOther = true
		}
	}
	classes := 0
	if hasLetter {
		classes++
	}
	if hasDigit {
		classes++
	}
	if hasOther {
		classes++
	}
	return classes >= 2
}

// isHighEntropySecret gates unquoted/env-style secret assignments on Shannon
// entropy (>= 3.8 bits/char) plus multi-class characters while excluding
// pure-hex hashes (like git commit SHAs) and URLs/paths.
func isHighEntropySecret(val string) bool {
	if !isLikelyRealSecret(val) || len(val) < 24 {
		return false
	}
	if strings.Contains(val, "://") || strings.HasPrefix(val, "/") || strings.HasPrefix(val, "./") || strings.HasPrefix(val, "../") || strings.Count(val, "/") >= 3 {
		return false
	}
	// Exclude pure hexadecimal digests (MD5/SHA-1/SHA-256).
	allHex := true
	for i := 0; i < len(val); i++ {
		c := val[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			allHex = false
			break
		}
	}
	if allHex {
		return false
	}
	return shannonEntropy(val) >= 3.8
}

func shannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	entropy := 0.0
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}

// redactLine replaces all matching secrets on a single line and returns the
// redacted line plus the names of matched rules.
func redactLine(line string, allows []*regexp.Regexp) (string, []string) {
	var matched []string
	out := line
	for _, rule := range defaultRules {
		locs := rule.re.FindAllStringSubmatchIndex(out, -1)
		if len(locs) == 0 {
			continue
		}
		var b strings.Builder
		last := 0
		changed := false
		for _, loc := range locs {
			start, end := loc[0], loc[1]
			if rule.submatch > 0 {
				gi := rule.submatch * 2
				if gi+1 >= len(loc) || loc[gi] < 0 {
					continue
				}
				start, end = loc[gi], loc[gi+1]
			}
			val := out[start:end]
			if strings.HasPrefix(val, "<REDACTED:") {
				continue
			}
			if rule.check != nil && !rule.check(val) {
				continue
			}
			if isAllowed(val, allows) {
				continue
			}
			b.WriteString(out[last:start])
			b.WriteString("<REDACTED:")
			b.WriteString(rule.name)
			b.WriteByte('>')
			last = end
			changed = true
			matched = append(matched, rule.name)
		}
		if changed {
			b.WriteString(out[last:])
			out = b.String()
		}
	}
	return out, matched
}

// RedactText scans arbitrary text (files, logs, prompts) and replaces detected
// secrets with <REDACTED:TYPE>, returning the redacted text and match count.
func RedactText(input string, opts Options) (string, int) {
	allows := compileAllows(opts.AllowPatterns)
	lines := strings.Split(input, "\n")
	inPEM := false
	count := 0
	for i, line := range lines {
		if inPEM {
			if pemEndRe.MatchString(line) {
				inPEM = false
			}
			lines[i] = "<REDACTED:PEM_PRIVATE_KEY>"
			continue
		}
		if pemBeginRe.MatchString(line) && !isAllowed(line, allows) {
			count++
			if !pemEndRe.MatchString(line) {
				inPEM = true
			}
			lines[i] = "<REDACTED:PEM_PRIVATE_KEY>"
			continue
		}
		red, rules := redactLine(line, allows)
		if len(rules) > 0 {
			lines[i] = red
			count += len(rules)
		}
	}
	return strings.Join(lines, "\n"), count
}

// RedactAndScanDiff redacts secrets across all lines of a unified diff (so no
// raw credentials leave the machine) while preserving diff headers and line
// numbers, and returns Hits only for newly added ("+") lines so reviews flag
// newly introduced secrets without alarming on deleted lines.
func RedactAndScanDiff(diff []byte, opts Options) ([]byte, []Hit) {
	allows := compileAllows(opts.AllowPatterns)
	lines := strings.Split(string(diff), "\n")
	var hits []Hit

	filePath := ""
	inHunk := false
	newLine := 0
	inPEM := false
	pemReported := false

	for i, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			inHunk = false
			inPEM = false
			pemReported = false
			continue
		}
		if !inHunk && strings.HasPrefix(line, "+++ ") {
			p := strings.TrimPrefix(strings.TrimSpace(line), "+++ ")
			p = strings.TrimPrefix(p, "b/")
			if p == "/dev/null" {
				filePath = ""
			} else {
				filePath = p
			}
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
			inPEM = false
			pemReported = false
			newLine = parseHunkNewStart(line)
			continue
		}
		if !inHunk {
			continue
		}

		var prefix, body string
		isAdded := false
		switch {
		case strings.HasPrefix(line, "+"):
			prefix, body = "+", line[1:]
			isAdded = true
		case strings.HasPrefix(line, "-"):
			prefix, body = "-", line[1:]
		case strings.HasPrefix(line, " "):
			prefix, body = " ", line[1:]
		default:
			// e.g. "\ No newline at end of file"
			continue
		}

		curLine := newLine
		if isAdded || prefix == " " {
			newLine++
		}

		if inPEM {
			if pemEndRe.MatchString(body) {
				inPEM = false
			}
			lines[i] = prefix + "<REDACTED:PEM_PRIVATE_KEY>"
			if isAdded && !pemReported && filePath != "" {
				hits = append(hits, Hit{Rule: "PEM_PRIVATE_KEY", File: filePath, Line: curLine})
				pemReported = true
			}
			continue
		}
		if pemBeginRe.MatchString(body) && !isAllowed(body, allows) {
			if !pemEndRe.MatchString(body) {
				inPEM = true
			}
			lines[i] = prefix + "<REDACTED:PEM_PRIVATE_KEY>"
			if isAdded && filePath != "" {
				hits = append(hits, Hit{Rule: "PEM_PRIVATE_KEY", File: filePath, Line: curLine})
				pemReported = true
			}
			continue
		}

		red, rules := redactLine(body, allows)
		if len(rules) > 0 {
			lines[i] = prefix + red
			if isAdded && filePath != "" {
				for _, r := range rules {
					hits = append(hits, Hit{Rule: r, File: filePath, Line: curLine})
				}
			}
		}
	}

	return []byte(strings.Join(lines, "\n")), hits
}

func parseHunkNewStart(hunkHeader string) int {
	plus := strings.IndexByte(hunkHeader, '+')
	if plus < 0 {
		return 0
	}
	rest := hunkHeader[plus+1:]
	if end := strings.IndexByte(rest, ' '); end >= 0 {
		rest = rest[:end]
	}
	if comma := strings.IndexByte(rest, ','); comma >= 0 {
		rest = rest[:comma]
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0
	}
	return n
}
