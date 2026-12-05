package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

type slashCommandSpec struct {
	Name        string
	Args        string
	Aliases     []string
	DescKey     string
	RequiresArg bool
}

type slashSuggestion struct {
	Spec         slashCommandSpec
	MatchedAlias string
	UsageCount   int
	MatchRank    int // 0 = prefix canonical, 1 = prefix alias, 2 = substring
}

var chatSlashCatalog = []slashCommandSpec{
	{Name: "/model", Args: "<name> <reasoning>", DescKey: "chat_cmd_desc_model"},
	{Name: "/effort", Args: "[level]", Aliases: []string{"/think", "/reasoning"}, DescKey: "chat_cmd_desc_effort"},
	{Name: "/run", Args: "[n]", Aliases: []string{"/exec", "/execute"}, DescKey: "chat_cmd_desc_run"},
	{Name: "/copy", Args: "[n|git]", Aliases: []string{"/cp", "/yank"}, DescKey: "chat_cmd_desc_copy"},
	{Name: "/settings", Aliases: []string{"/config"}, DescKey: "chat_cmd_desc_settings"},
	{Name: "/diff", Aliases: []string{"/changes"}, DescKey: "chat_cmd_desc_diff"},
	{Name: "/show", Args: "<sha>", DescKey: "chat_cmd_desc_show", RequiresArg: true},
	{Name: "/refresh", Aliases: []string{"/reload"}, DescKey: "chat_cmd_desc_refresh"},
	{Name: "/clear", Aliases: []string{"/reset"}, DescKey: "chat_cmd_desc_clear"},
	{Name: "/help", Aliases: []string{"/?"}, DescKey: "chat_cmd_desc_help"},
	{Name: "/exit", Aliases: []string{"/quit", "/q"}, DescKey: "chat_cmd_desc_exit"},
}

// canonicalSlashCommand resolves a slash command or any of its aliases to the
// canonical primary command name (e.g. "/quit" -> "/exit"). Returns "" for
// unknown commands.
func canonicalSlashCommand(cmd string) string {
	low := strings.ToLower(strings.TrimSpace(cmd))
	for _, spec := range chatSlashCatalog {
		if spec.Name == low {
			return spec.Name
		}
		for _, a := range spec.Aliases {
			if a == low {
				return spec.Name
			}
		}
	}
	return ""
}

// shouldShowSlashPopup reports whether the current raw textarea input is typing
// a slash command name (single-line, starts with "/", no whitespace yet).
func shouldShowSlashPopup(rawInput string) bool {
	if !strings.HasPrefix(rawInput, "/") {
		return false
	}
	if strings.ContainsAny(rawInput, " \t\r\n") {
		return false
	}
	return true
}

// filterSlashCommands returns matching slash commands sorted by historical
// usage frequency descending, then match quality, then default catalog order.
func filterSlashCommands(rawInput string, counts map[string]int) []slashSuggestion {
	if !shouldShowSlashPopup(rawInput) {
		return nil
	}
	q := strings.ToLower(strings.TrimPrefix(rawInput, "/"))
	var out []slashSuggestion
	for _, spec := range chatSlashCatalog {
		count := 0
		if counts != nil {
			count = counts[spec.Name]
		}
		if q == "" {
			out = append(out, slashSuggestion{Spec: spec, UsageCount: count})
			continue
		}
		base := strings.TrimPrefix(spec.Name, "/")
		if strings.HasPrefix(base, q) {
			out = append(out, slashSuggestion{Spec: spec, UsageCount: count, MatchRank: 0})
			continue
		}
		matchedAlias := ""
		rank := -1
		for _, a := range spec.Aliases {
			ab := strings.TrimPrefix(a, "/")
			if strings.HasPrefix(ab, q) {
				matchedAlias = ab
				rank = 1
				break
			}
		}
		if rank < 0 {
			if strings.Contains(base, q) {
				rank = 2
			} else {
				for _, a := range spec.Aliases {
					ab := strings.TrimPrefix(a, "/")
					if strings.Contains(ab, q) {
						matchedAlias = ab
						rank = 2
						break
					}
				}
			}
		}
		if rank >= 0 {
			out = append(out, slashSuggestion{
				Spec:         spec,
				MatchedAlias: matchedAlias,
				UsageCount:   count,
				MatchRank:    rank,
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UsageCount != out[j].UsageCount {
			return out[i].UsageCount > out[j].UsageCount
		}
		if q != "" && out[i].MatchRank != out[j].MatchRank {
			return out[i].MatchRank < out[j].MatchRank
		}
		return false
	})
	return out
}

func formatSlashLeftCol(s slashSuggestion) string {
	left := s.Spec.Name
	if s.Spec.Args != "" {
		left += " " + s.Spec.Args
	}
	if s.MatchedAlias != "" {
		left += fmt.Sprintf(" (/%s)", s.MatchedAlias)
	}
	return left
}

// renderSlashPopup renders the interactive slash-command palette directly above
// the bottom divider with aligned command and i18n description columns.
func renderSlashPopup(matches []slashSuggestion, cursor, width int) string {
	if len(matches) == 0 {
		return ""
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(matches) {
		cursor = len(matches) - 1
	}

	maxVisible := 8
	start, end := visibleWindow(cursor, len(matches), maxVisible)

	leftWidth := 26
	for i := start; i < end; i++ {
		if w := visibleLen(formatSlashLeftCol(matches[i])); w > leftWidth {
			leftWidth = w
		}
	}
	if leftWidth > 34 {
		leftWidth = 34
	}
	maxRowCols := maxInt(36, width-8)
	descMaxCols := maxRowCols - leftWidth - 5

	var lines []string
	for i := start; i < end; i++ {
		m := matches[i]
		left := formatSlashLeftCol(m)
		pad := leftWidth - visibleLen(left)
		if pad < 0 {
			pad = 0
		}
		desc := i18n.T(m.Spec.DescKey)
		if descMaxCols > 8 && visibleLen(desc) > descMaxCols {
			desc = truncateRightCols(desc, descMaxCols)
		}
		if i == cursor {
			row := fmt.Sprintf("▸ %s%s  %s ", left, strings.Repeat(" ", pad), desc)
			lines = append(lines, styleSelected.Render(row))
		} else {
			cmdPart := styleStatusBar.Render(left) + strings.Repeat(" ", pad)
			descPart := styleMuted.Render(desc)
			lines = append(lines, "  "+cmdPart+"  "+descPart)
		}
	}

	hint := i18n.T("chat_slash_hint")
	if len(matches) > maxVisible {
		hint = fmt.Sprintf("(%d/%d) %s", cursor+1, len(matches), hint)
	}
	lines = append(lines, styleMuted.Render("  "+hint))

	panel := stylePanelBox.Width(minInt(maxInt(38, width-4), 104)).Render(strings.Join(lines, "\n"))
	return indentBlock(panel, " ")
}

func truncateRightCols(s string, maxCols int) string {
	if visibleLen(s) <= maxCols {
		return s
	}
	if maxCols <= 2 {
		return "…"
	}
	var b strings.Builder
	cols := 0
	for _, r := range s {
		rw := 1
		if isWideRune(r) {
			rw = 2
		}
		if cols+rw > maxCols-1 {
			break
		}
		b.WriteRune(r)
		cols += rw
	}
	b.WriteRune('…')
	return b.String()
}

type runSuggestion struct {
	Index int // 1-based index matching `/run <n>`
	Cmd   string
}

// parseRunPickerQuery checks whether rawInput is typing arguments to `/run `
// (or its aliases `/exec `, `/execute `) on a single line, returning the
// trimmed filter query and true when active.
func parseRunPickerQuery(rawInput string) (string, bool) {
	if strings.ContainsAny(rawInput, "\r\n") {
		return "", false
	}
	low := strings.ToLower(rawInput)
	for _, prefix := range []string{"/run ", "/exec ", "/execute "} {
		if strings.HasPrefix(low, prefix) {
			return strings.TrimSpace(rawInput[len(prefix):]), true
		}
	}
	return "", false
}

// filterRunCommands filters suggested git commands for the `/run ` picker,
// matching either the 1-based command number or a substring of the command.
func filterRunCommands(rawInput string, cmds []string) []runSuggestion {
	if len(cmds) == 0 {
		return nil
	}
	q, ok := parseRunPickerQuery(rawInput)
	if !ok {
		return nil
	}
	qLow := strings.ToLower(q)
	var out []runSuggestion
	for i, c := range cmds {
		idx := i + 1
		if qLow == "" || strings.HasPrefix(fmt.Sprintf("%d", idx), qLow) || strings.Contains(strings.ToLower(c), qLow) {
			out = append(out, runSuggestion{Index: idx, Cmd: c})
		}
	}
	return out
}

// renderRunPopup renders the numbered `/run ` command selector above the divider.
func renderRunPopup(matches []runSuggestion, cursor, width int) string {
	if len(matches) == 0 {
		return ""
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(matches) {
		cursor = len(matches) - 1
	}

	maxVisible := 8
	start, end := visibleWindow(cursor, len(matches), maxVisible)
	maxCmdCols := maxInt(24, minInt(width-14, 92))

	var lines []string
	for i := start; i < end; i++ {
		item := matches[i]
		cmdText := "!" + item.Cmd
		if visibleLen(cmdText) > maxCmdCols {
			cmdText = truncateRightCols(cmdText, maxCmdCols)
		}
		if i == cursor {
			row := fmt.Sprintf("▸ [%d] %s ", item.Index, cmdText)
			lines = append(lines, styleSelected.Render(row))
		} else {
			lines = append(lines, "  "+styleCmdIndex.Render(fmt.Sprintf("[%d]", item.Index))+" "+styleMdCodeGit.Render(cmdText))
		}
	}

	hint := i18n.T("chat_run_picker_hint")
	if len(matches) > maxVisible {
		hint = fmt.Sprintf("(%d/%d) %s", cursor+1, len(matches), hint)
	}
	lines = append(lines, styleMuted.Render("  "+hint))

	panel := stylePanelBox.Width(minInt(maxInt(38, width-4), 104)).Render(strings.Join(lines, "\n"))
	return indentBlock(panel, " ")
}
