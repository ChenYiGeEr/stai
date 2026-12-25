package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// loadFile parses a minimal TOML subset: [section] headers, [[review.rule]]
// array-of-table headers, scalar key = value pairs (strings, integers,
// booleans), single- and multi-line arrays of strings, # comments. That covers
// every config stai defines without pulling in a TOML dependency.
func loadFile(cfg *Config, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	section := ""
	sc := bufio.NewScanner(f)
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimSpace(sc.Text())
		line = stripComment(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
			section = strings.TrimSpace(line[2 : len(line)-2])
			if section != "review.rule" {
				return fmt.Errorf("%s:%d: unsupported table [[%s]] (only [[review.rule]])", path, lineNo, section)
			}
			cfg.Review.RuleSets = append(cfg.Review.RuleSets, ReviewRule{})
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("%s:%d: expected key = value", path, lineNo)
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		startLine := lineNo
		if strings.HasPrefix(val, "[") {
			depth := arrayBracketDelta(val)
			for depth > 0 {
				if !sc.Scan() {
					if err := sc.Err(); err != nil {
						return err
					}
					return fmt.Errorf("%s:%d: unclosed array for key %q", path, startLine, key)
				}
				lineNo++
				next := stripComment(strings.TrimSpace(sc.Text()))
				if next == "" {
					continue
				}
				val += " " + next
				depth += arrayBracketDelta(next)
			}
		}
		if section == "review.rule" {
			if len(cfg.Review.RuleSets) == 0 {
				return fmt.Errorf("%s:%d: key %q before any [[review.rule]] header", path, startLine, key)
			}
			if err := setRule(&cfg.Review.RuleSets[len(cfg.Review.RuleSets)-1], key, val); err != nil {
				return fmt.Errorf("%s:%d: %w", path, startLine, err)
			}
			continue
		}
		if err := set(cfg, section, key, val); err != nil {
			return fmt.Errorf("%s:%d: %w", path, startLine, err)
		}
	}
	return sc.Err()
}

// arrayBracketDelta returns the net count of '[' minus ']' outside quoted
// strings in s, used to detect multi-line arrays in loadFile.
func arrayBracketDelta(s string) int {
	var quote byte
	escaped := false
	delta := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[':
			delta++
		case ']':
			delta--
		}
	}
	return delta
}

// stripComment removes a trailing # comment, leaving # inside quoted strings
// untouched (URLs and messages may legitimately contain it). Escaped quotes
// inside double-quoted strings do not prematurely end the quote.
func stripComment(s string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

func set(cfg *Config, section, key, raw string) error {
	// The 2026-11-12 mergetool slice does not implement auto_apply. A config
	// that still names the key must load; the key changes no behavior.
	// Legacy [review_loop] keys are also ignored so existing configs keep loading.
	if key == "auto_apply" || section == "review_loop" {
		return nil
	}
	var err error
	switch section + "." + key {
	case "global.lang":
		err = setString(raw, &cfg.Global.Lang)
	case "global.ignore_patterns":
		err = setStrings(raw, &cfg.Global.IgnorePatterns)
	case "provider.base_url":
		err = setString(raw, &cfg.Provider.BaseURL)
	case "provider.api_key":
		err = setString(raw, &cfg.Provider.APIKey)
	case "provider.model":
		err = setString(raw, &cfg.Provider.Model)
	case "provider.timeout_seconds":
		err = setInt(raw, &cfg.Provider.TimeoutSec)
	case "provider.temperature":
		err = setFloat(raw, &cfg.Provider.Temperature)
	case "commit.style":
		err = setString(raw, &cfg.Commit.Style)
	case "commit.types":
		err = setStrings(raw, &cfg.Commit.Types)
	case "commit.subject_max":
		err = setInt(raw, &cfg.Commit.SubjectMax)
	case "commit.body_min_lines":
		err = setInt(raw, &cfg.Commit.BodyMinLines)
	case "commit.body_min_files":
		err = setInt(raw, &cfg.Commit.BodyMinFiles)
	case "commit.body_max_items":
		err = setInt(raw, &cfg.Commit.BodyMaxItems)
	case "commit.max_diff_chars":
		err = setInt(raw, &cfg.Commit.MaxDiffChars)
	case "commit.retries":
		err = setInt(raw, &cfg.Commit.Retries)
	case "review.strict":
		err = setBool(raw, &cfg.Review.Strict)
	case "review.notify_max_findings":
		err = setInt(raw, &cfg.Review.NotifyMaxFindings)
	case "review.report_path":
		err = setString(raw, &cfg.Review.ReportPath)
	case "review.group_max_lines":
		err = setInt(raw, &cfg.Review.GroupMaxLines)
	case "review.concurrency":
		err = setInt(raw, &cfg.Review.Concurrency)
	case "review.suggest_fixes":
		err = setBool(raw, &cfg.Review.SuggestFixes)
	case "review.deterministic":
		err = setBool(raw, &cfg.Review.Deterministic)
	case "review.seed":
		err = setBool(raw, &cfg.Review.Seed)
	case "review.cache":
		err = setBool(raw, &cfg.Review.Cache)
	case "review.validate_locations":
		err = setBool(raw, &cfg.Review.ValidateLocations)
	case "review.bundle":
		err = setBool(raw, &cfg.Review.Bundle)
	case "review.agent":
		err = setBool(raw, &cfg.Review.Agent)
	case "review.max_tool_rounds":
		err = setInt(raw, &cfg.Review.MaxToolRounds)
	case "review.rules":
		err = setStrings(raw, &cfg.Review.Rules)
	case "review.base_url":
		err = setString(raw, &cfg.Review.BaseURL)
	case "review.api_key":
		err = setString(raw, &cfg.Review.APIKey)
	case "review.model":
		err = setString(raw, &cfg.Review.Model)
	case "review.temperature":
		err = setFloatPtr(raw, &cfg.Review.Temperature)
	case "chat.model":
		err = setString(raw, &cfg.Chat.Model)
	case "chat.temperature":
		err = setFloatPtr(raw, &cfg.Chat.Temperature)
	case "chat.max_history":
		err = setInt(raw, &cfg.Chat.MaxHistory)
	case "chat.reasoning_effort":
		err = setString(raw, &cfg.Chat.ReasoningEffort)
	case "pre_push.base_ref":
		err = setString(raw, &cfg.PrePush.BaseRef)
	case "pre_push.strict":
		err = setBool(raw, &cfg.PrePush.Strict)
	case "pr.template_path":
		err = setString(raw, &cfg.PR.TemplatePath)
	case "security.redact_secrets":
		err = setBool(raw, &cfg.Security.RedactSecrets)
	case "security.allow_patterns":
		err = setStrings(raw, &cfg.Security.AllowPatterns)
	case "hook.timeout_seconds":
		err = setInt(raw, &cfg.Hook.TimeoutSec)
	case "notify.title":
		err = setString(raw, &cfg.Notify.Title)
	case "notify.subtitle":
		err = setString(raw, &cfg.Notify.Subtitle)
	case "sourcetree.action_caption":
		err = setString(raw, &cfg.SourceTree.ActionCaption)
	case "sourcetree.shortcut_key_code":
		err = setInt(raw, &cfg.SourceTree.ShortcutKeyCode)
	case "sourcetree.shortcut_modifiers":
		err = setInt(raw, &cfg.SourceTree.ShortcutModifiers)
	case "sourcetree.shortcut_display":
		err = setString(raw, &cfg.SourceTree.ShortcutDisplay)
	case "sourcetree.review_action_caption":
		err = setString(raw, &cfg.SourceTree.ReviewActionCaption)
	case "sourcetree.review_shortcut_key_code":
		err = setInt(raw, &cfg.SourceTree.ReviewShortcutKeyCode)
	case "sourcetree.review_shortcut_modifiers":
		err = setInt(raw, &cfg.SourceTree.ReviewShortcutModifiers)
	case "sourcetree.review_shortcut_display":
		err = setString(raw, &cfg.SourceTree.ReviewShortcutDisplay)
	case "sourcetree.pr_action_caption":
		err = setString(raw, &cfg.SourceTree.PRActionCaption)
	case "sourcetree.pr_shortcut_key_code":
		err = setInt(raw, &cfg.SourceTree.PRShortcutKeyCode)
	case "sourcetree.pr_shortcut_modifiers":
		err = setInt(raw, &cfg.SourceTree.PRShortcutModifiers)
	case "sourcetree.pr_shortcut_display":
		err = setString(raw, &cfg.SourceTree.PRShortcutDisplay)
	case "sourcetree.review_branch_action_caption":
		err = setString(raw, &cfg.SourceTree.ReviewBranchActionCaption)
	case "sourcetree.review_branch_shortcut_key_code":
		err = setInt(raw, &cfg.SourceTree.ReviewBranchShortcutKeyCode)
	case "sourcetree.review_branch_shortcut_modifiers":
		err = setInt(raw, &cfg.SourceTree.ReviewBranchShortcutModifiers)
	case "sourcetree.review_branch_shortcut_display":
		err = setString(raw, &cfg.SourceTree.ReviewBranchShortcutDisplay)
	case "sourcetree.stash_msg_action_caption":
		err = setString(raw, &cfg.SourceTree.StashMsgActionCaption)
	case "sourcetree.stash_msg_shortcut_key_code":
		err = setInt(raw, &cfg.SourceTree.StashMsgShortcutKeyCode)
	case "sourcetree.stash_msg_shortcut_modifiers":
		err = setInt(raw, &cfg.SourceTree.StashMsgShortcutModifiers)
	case "sourcetree.stash_msg_shortcut_display":
		err = setString(raw, &cfg.SourceTree.StashMsgShortcutDisplay)
	case "sourcetree.pr_title_action_caption":
		err = setString(raw, &cfg.SourceTree.PRTitleActionCaption)
	case "sourcetree.explain_action_caption":
		err = setString(raw, &cfg.SourceTree.ExplainActionCaption)
	case "sourcetree.explain_commit_action_caption":
		err = setString(raw, &cfg.SourceTree.ExplainCommitActionCaption)
	case "sourcetree.review_commit_action_caption":
		err = setString(raw, &cfg.SourceTree.ReviewCommitActionCaption)
	case "sourcetree.split_action_caption":
		err = setString(raw, &cfg.SourceTree.SplitActionCaption)
	case "sourcetree.changelog_action_caption":
		err = setString(raw, &cfg.SourceTree.ChangelogActionCaption)
	case "log.path":
		var p string
		if err = setString(raw, &p); err == nil {
			cfg.Log.Path = expandHome(p)
		}
	default:
		return fmt.Errorf("unknown key %q in section [%s]", key, section)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// setRule parses one key inside a [[review.rule]] table.
func setRule(rs *ReviewRule, key, raw string) error {
	if key == "auto_apply" {
		return nil
	}
	var err error
	switch key {
	case "include":
		err = setStrings(raw, &rs.Include)
	case "exclude":
		err = setStrings(raw, &rs.Exclude)
	case "rules":
		err = setStrings(raw, &rs.Rules)
	default:
		return fmt.Errorf("unknown key %q in [[review.rule]]", key)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func setString(raw string, dst *string) error {
	v, err := parseString(raw)
	if err != nil {
		return err
	}
	*dst = v
	return nil
}

func setBool(raw string, dst *bool) error {
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return err
	}
	*dst = b
	return nil
}

func setInt(raw string, dst *int) error {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("expected an integer, got %q", raw)
	}
	*dst = n
	return nil
}

func setFloat(raw string, dst *float64) error {
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fmt.Errorf("expected a number, got %q", raw)
	}
	*dst = f
	return nil
}

// setFloatPtr parses a number into a *float64, allocating on first set.
func setFloatPtr(raw string, dst **float64) error {
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fmt.Errorf("expected a number, got %q", raw)
	}
	*dst = &f
	return nil
}

// setStrings parses a TOML array of quoted strings such as ["feat", "fix"],
// supporting commas and escaped quotes inside elements as well as trailing
// commas (including multi-line arrays joined by loadFile).
func setStrings(raw string, dst *[]string) error {
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return fmt.Errorf("expected an array like [\"a\", \"b\"], got %q", raw)
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	out := []string{}
	if inner == "" {
		*dst = out
		return nil
	}
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r' || inner[i] == '\n') {
			i++
		}
		if i >= len(inner) {
			break
		}
		q := inner[i]
		if q != '"' && q != '\'' {
			start := i
			for i < len(inner) && inner[i] != ',' {
				i++
			}
			return fmt.Errorf("unsupported value %q (use a quoted string)", strings.TrimSpace(inner[start:i]))
		}
		start := i
		i++ // consume opening quote
		escaped := false
		closed := false
		for i < len(inner) {
			c := inner[i]
			if q == '"' && escaped {
				escaped = false
				i++
				continue
			}
			if q == '"' && c == '\\' {
				escaped = true
				i++
				continue
			}
			if c == q {
				i++
				closed = true
				break
			}
			i++
		}
		if !closed {
			return fmt.Errorf("unterminated string in array: %s", inner[start:])
		}
		v, err := parseString(inner[start:i])
		if err != nil {
			return err
		}
		out = append(out, v)
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r' || inner[i] == '\n') {
			i++
		}
		if i >= len(inner) {
			break
		}
		if inner[i] != ',' {
			return fmt.Errorf("expected ',' between array elements near %q", inner[i:])
		}
		i++ // consume comma (trailing comma before closing ']' is allowed)
	}
	*dst = out
	return nil
}

// parseString handles "double-quoted" (with standard escape sequences) and
// 'single-quoted' (literal, no escaping) TOML strings. For backwards
// compatibility with older configs that stored raw backslashes inside double
// quotes (e.g. Windows paths like "C:\Users\x"), an unquoted escape failure
// falls back to the raw inner content as long as there is no unescaped inner
// double quote.
func parseString(raw string) (string, error) {
	if len(raw) >= 2 {
		if raw[0] == '"' && raw[len(raw)-1] == '"' {
			v, err := strconv.Unquote(raw)
			if err == nil {
				return v, nil
			}
			inner := raw[1 : len(raw)-1]
			if !hasUnescapedDoubleQuote(inner) {
				return inner, nil
			}
			return "", fmt.Errorf("invalid string %q: %w", raw, err)
		}
		if raw[0] == '\'' && raw[len(raw)-1] == '\'' {
			inner := raw[1 : len(raw)-1]
			if strings.ContainsRune(inner, '\'') {
				return "", fmt.Errorf("invalid literal string %q", raw)
			}
			return inner, nil
		}
	}
	return "", fmt.Errorf("unsupported value %q (use a quoted string)", raw)
}

func hasUnescapedDoubleQuote(s string) bool {
	escaped := false
	for i := 0; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			return true
		}
	}
	return false
}
