package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/i18n"
	"github.com/ChenYiGeEr/stai/internal/redact"
)

const (
	maxBangContextBytes = 4000
	maxBangCaptureBytes = 512 * 1024
)

// cappedBuffer stores at most limit bytes of command output so huge commands
// like `!git log -p` cannot blow up memory before truncation.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if rem := c.limit - c.buf.Len(); rem > 0 {
		if len(p) > rem {
			c.buf.Write(p[:rem])
			c.truncated = true
		} else {
			c.buf.Write(p)
		}
	} else if len(p) > 0 {
		c.truncated = true
	}
	return total, nil
}

func (c *cappedBuffer) String() string {
	s := c.buf.String()
	if c.truncated {
		s += "\n...(output truncated at 512 KiB)...\n"
	}
	return s
}

// parseBangGitCommand parses a `!git ...` input line into argv without invoking
// a shell. Single/double quotes and backslash escapes are supported so messages
// like `!git commit -m "fix: a & b"` work naturally, while unquoted shell
// operators (;, &&, ||, |, `, $(...)) and non-git binaries are explicitly rejected.
func parseBangGitCommand(raw string) ([]string, error) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "!"))
	if s == "" {
		return nil, fmt.Errorf("%s", i18n.T("chat_bang_git_only"))
	}

	var args []string
	var cur strings.Builder
	inArg := false
	var quote rune

	for i := 0; i < len(s); {
		r := rune(s[i])
		if quote != 0 {
			if quote == '"' && r == '\\' && i+1 < len(s) {
				next := s[i+1]
				if next == '"' || next == '\\' {
					cur.WriteByte(next)
					i += 2
					continue
				}
			}
			if r == quote {
				quote = 0
				i++
				continue
			}
			cur.WriteByte(s[i])
			i++
			continue
		}

		// Outside quotes: reject shell chaining/redirection operators clearly.
		if r == ';' || r == '|' || r == '&' || r == '`' || r == '>' || r == '<' {
			return nil, fmt.Errorf("%s", i18n.T("chat_bang_no_shell"))
		}
		if r == '$' && i+1 < len(s) && s[i+1] == '(' {
			return nil, fmt.Errorf("%s", i18n.T("chat_bang_no_shell"))
		}
		if r == '\'' || r == '"' {
			quote = r
			inArg = true
			i++
			continue
		}
		if r == '\\' && i+1 < len(s) {
			cur.WriteByte(s[i+1])
			inArg = true
			i += 2
			continue
		}
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r' {
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
			i++
			continue
		}
		cur.WriteByte(s[i])
		inArg = true
		i++
	}
	if quote != 0 {
		return nil, fmt.Errorf("%s", i18n.T("chat_bang_unclosed_quote"))
	}
	if inArg {
		args = append(args, cur.String())
	}
	if len(args) == 0 || args[0] != "git" {
		return nil, fmt.Errorf("%s", i18n.T("chat_bang_git_only"))
	}
	if len(args) == 1 {
		return nil, fmt.Errorf("%s", i18n.T("chat_bang_missing_subcmd"))
	}
	return args[1:], nil
}

// gitSubcommand locates the git subcommand and its trailing arguments,
// skipping leading global git flags such as -C <dir>, -c <k=v>, --no-pager.
func gitSubcommand(gitArgs []string) (sub string, subArgs []string) {
	for i := 0; i < len(gitArgs); i++ {
		a := gitArgs[i]
		if a == "-C" || a == "-c" || a == "--config-env" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a, gitArgs[i+1:]
	}
	return "", nil
}

// dangerousGlobalFlagReason checks leading global git flags (before the
// subcommand) that can override execution configuration or escape the bound
// repository root.
func dangerousGlobalFlagReason(gitArgs []string) string {
	for i := 0; i < len(gitArgs); i++ {
		a := gitArgs[i]
		switch {
		case a == "-c" || a == "--config-env" || strings.HasPrefix(a, "--config-env=") || (strings.HasPrefix(a, "-c") && len(a) > 2):
			return i18n.T("chat_danger_config_override")
		case a == "-C" || a == "--git-dir" || a == "--work-tree" ||
			strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree=") ||
			(strings.HasPrefix(a, "-C") && len(a) > 2):
			return i18n.T("chat_danger_repo_override")
		case a == "--namespace":
			i++
			continue
		case strings.HasPrefix(a, "-"):
			continue
		default:
			// Reached the subcommand.
			return ""
		}
	}
	return ""
}

// dangerousGitReason returns a short bilingual risk description when gitArgs
// represents a destructive or history-rewriting operation that requires
// explicit `[y/N]` user confirmation before execution; returns "" otherwise.
func dangerousGitReason(gitArgs []string) string {
	if r := dangerousGlobalFlagReason(gitArgs); r != "" {
		return r
	}
	sub, rest := gitSubcommand(gitArgs)
	switch sub {
	case "reset":
		for _, a := range rest {
			if a == "--hard" || a == "--merge" {
				return i18n.T("chat_danger_reset_hard")
			}
		}
	case "push":
		for _, a := range rest {
			if a == "-f" || a == "--force" || a == "--force-with-lease" ||
				strings.HasPrefix(a, "--force-with-lease=") || a == "--force-if-includes" ||
				a == "--delete" || a == "-d" || strings.HasPrefix(a, "+") {
				return i18n.T("chat_danger_push_force")
			}
		}
	case "clean":
		for _, a := range rest {
			if a == "--force" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'f')) {
				return i18n.T("chat_danger_clean")
			}
		}
	case "branch":
		for _, a := range rest {
			if a == "-D" {
				return i18n.T("chat_danger_branch_delete")
			}
		}
	case "checkout":
		for _, a := range rest {
			if a == "--" || a == "." || a == "--force" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'f')) {
				return i18n.T("chat_danger_discard")
			}
		}
	case "switch":
		for _, a := range rest {
			if a == "--force" || a == "--discard-changes" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'f')) {
				return i18n.T("chat_danger_discard")
			}
		}
	case "restore":
		stagedOnly := false
		worktree := false
		for _, a := range rest {
			if a == "--staged" || a == "-S" {
				stagedOnly = true
			}
			if a == "--worktree" || a == "-W" {
				worktree = true
			}
		}
		if !stagedOnly || worktree {
			return i18n.T("chat_danger_discard")
		}
	case "rebase":
		return i18n.T("chat_danger_rebase")
	case "filter-branch", "filter-repo":
		return i18n.T("chat_danger_rewrite")
	case "gc":
		for _, a := range rest {
			if strings.HasPrefix(a, "--prune") {
				return i18n.T("chat_danger_rewrite")
			}
		}
	case "reflog":
		for _, a := range rest {
			if a == "expire" || a == "delete" {
				return i18n.T("chat_danger_rewrite")
			}
		}
	}
	return ""
}

// isInteractiveGitCommand reports whether gitArgs requires direct TTY control
// (opening $EDITOR or interactive hunk selection), in which case Bubble Tea
// hands over the terminal via tea.ExecProcess.
func isInteractiveGitCommand(gitArgs []string) bool {
	sub, rest := gitSubcommand(gitArgs)
	hasShortFlag := func(flag rune) bool {
		for _, a := range rest {
			if a == "--" {
				return false
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], flag) {
				return true
			}
		}
		return false
	}
	hasLongFlag := func(names ...string) bool {
		for _, a := range rest {
			if a == "--" {
				return false
			}
			for _, n := range names {
				if a == n || strings.HasPrefix(a, n+"=") {
					return true
				}
			}
		}
		return false
	}

	switch sub {
	case "commit":
		if hasShortFlag('e') || hasLongFlag("--edit") {
			return true
		}
		if hasShortFlag('m') || hasShortFlag('F') || hasShortFlag('C') ||
			hasLongFlag("--message", "--file", "--reuse-message", "--no-edit") {
			return false
		}
		return true
	case "rebase":
		return hasShortFlag('i') || hasLongFlag("--interactive")
	case "add", "checkout", "reset", "restore", "stash":
		return hasShortFlag('p') || hasShortFlag('i') || hasLongFlag("--patch", "--interactive")
	case "mergetool", "difftool":
		return true
	case "tag":
		if (hasShortFlag('a') || hasShortFlag('s') || hasShortFlag('u') || hasLongFlag("--annotate", "--sign")) &&
			!(hasShortFlag('m') || hasShortFlag('F') || hasLongFlag("--message", "--file")) {
			return true
		}
	}
	return false
}

// runGitCaptured executes `git <args...>` in repoRoot without a shell,
// returning combined output and exit code.
func runGitCaptured(ctx context.Context, repoRoot string, gitArgs []string) (output string, exitCode int, err error) {
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Dir = repoRoot
	buf := &cappedBuffer{limit: maxBangCaptureBytes}
	cmd.Stdout = buf
	cmd.Stderr = buf
	runErr := cmd.Run()
	out := buf.String()
	if runErr == nil {
		return out, 0, nil
	}
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		return out, ee.ExitCode(), nil
	}
	return out, -1, runErr
}

// formatBangOutputForLLM bounds and redacts `!git` command output before
// feeding it back into the conversation history.
func formatBangOutputForLLM(cmdDisplay, output string, exitCode int, redactSecrets bool, allowPatterns []string) string {
	text := strings.TrimSpace(output)
	if redactSecrets && text != "" {
		text, _ = redact.RedactText(text, redact.Options{AllowPatterns: allowPatterns})
	}
	if len(text) > maxBangContextBytes {
		headLen := maxBangContextBytes * 2 / 3
		tailLen := maxBangContextBytes - headLen
		for headLen > 0 && (text[headLen]&0xC0) == 0x80 {
			headLen--
		}
		tailStart := len(text) - tailLen
		for tailStart < len(text) && (text[tailStart]&0xC0) == 0x80 {
			tailStart++
		}
		text = text[:headLen] + "\n...(output truncated)...\n" + text[tailStart:]
	}
	if text == "" {
		return fmt.Sprintf("Command: %s\nExit code: %d\n(no output)", cmdDisplay, exitCode)
	}
	return fmt.Sprintf("Command: %s\nExit code: %d\nOutput:\n%s", cmdDisplay, exitCode, text)
}

// formatGitArgv reconstructs a readable shell-like display string for gitArgs.
func formatGitArgv(gitArgs []string) string {
	parts := make([]string, 0, len(gitArgs)+1)
	parts = append(parts, "git")
	for _, a := range gitArgs {
		if a == "" || strings.ContainsAny(a, " \t\n\"'") {
			parts = append(parts, fmt.Sprintf("%q", a))
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}
