package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

type chatEntryKind int

const (
	entryUser chatEntryKind = iota
	entryAssistant
	entryGit
	entrySystem
	entryError
)

type chatEntry struct {
	Kind          chatEntryKind
	Text          string
	Model         string
	Effort        string
	CmdDisplay    string
	ExitCode      int
	Interactive   bool
	Cancelled     bool
	Timestamp     time.Time
	Duration      time.Duration
	Tokens        int64
	SuggestedCmds []string

	// Per-entry render cache keyed by terminal width and active i18n language.
	// Completed chatEntry values are append-only (immutable once pushed to
	// m.entries; streaming replies render separately via renderStreamingEntry),
	// so appending new turns stays O(1) even in long conversations.
	renderedCache string
	renderedWidth int
	renderedLang  string
}

// 3D ANSI Shadow ASCII/Unicode art for "STAI" (6 lines, 28 display columns).
var staiBannerArt = []string{
	"███████╗████████╗ █████╗ ██╗",
	"██╔════╝╚══██╔══╝██╔══██╗██║",
	"███████╗   ██║   ███████║██║",
	"╚════██║   ██║   ██╔══██║██║",
	"███████║   ██║   ██║  ██║██║",
	"╚══════╝   ╚═╝   ╚═╝  ╚═╝╚═╝",
}

type rgbColor struct{ r, g, b int }

var bannerGradientStops = []rgbColor{
	{34, 211, 238}, // Electric Cyan  #22D3EE
	{59, 130, 246}, // Bright Azure   #3B82F6
	{168, 85, 247}, // Vibrant Violet #A855F7
	{236, 72, 153}, // Neon Rose      #EC4899
}

var (
	styleBannerShadow = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#565B7A"})
	styleBannerTitle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#F8FAFC"})
	styleBannerVer    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"})
	styleMetaKey      = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"})
	styleMetaVal      = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#1E293B", Dark: "#E2E8F0"})
	styleMetaPath     = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#7DD3FC"})
	styleDivider      = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#334155"})
	stylePromptGlyph  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#2563EB", Dark: "#38BDF8"})

	styleEffortDefault = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"})
	styleEffortLow     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"})
	styleEffortMedium  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FBBF24"})
	styleEffortHigh    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#DB2777", Dark: "#F472B6"})

	styleUserDivider = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"})
	styleAIDivider   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#818CF8"})
	styleGitDivider  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#F59E0B"})
	styleGitOK       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"})
	styleCmdIndex    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"})
	styleEmptyCard   = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#334155"}).
				Foreground(lipgloss.AdaptiveColor{Light: "#475569", Dark: "#94A3B8"}).
				Padding(0, 2)

	styleMdHeading = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#67E8F9"})
	styleMdBold    = lipgloss.NewStyle().Bold(true)
	styleMdCode    = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#BE185D", Dark: "#F472B6"}).
			Background(lipgloss.AdaptiveColor{Light: "#F1F5F9", Dark: "#1E293B"})
	styleMdFenceBorder = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#475569"})
	styleMdFenceLang   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#64748B"}).Italic(true)
	styleMdCodeGit     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"})
	styleMdCodeBody    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#1E293B", Dark: "#CBD5E1"})
	styleMdBullet      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#A78BFA"})
)

func interpolateGradient(t float64) lipgloss.Color {
	if t <= 0 {
		c := bannerGradientStops[0]
		return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b))
	}
	if t >= 1 {
		c := bannerGradientStops[len(bannerGradientStops)-1]
		return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b))
	}
	seg := t * float64(len(bannerGradientStops)-1)
	idx := int(seg)
	if idx >= len(bannerGradientStops)-1 {
		idx = len(bannerGradientStops) - 2
	}
	local := seg - float64(idx)
	a, b := bannerGradientStops[idx], bannerGradientStops[idx+1]
	r := a.r + int(float64(b.r-a.r)*local+0.5)
	g := a.g + int(float64(b.g-a.g)*local+0.5)
	bl := a.b + int(float64(b.b-a.b)*local+0.5)
	return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", r, g, bl))
}

// renderGradientLogo renders the 6-line 3D ANSI Shadow "STAI" logo with a
// smooth horizontal multi-color gradient on main block strokes and cool shadow
// tinting on the 3D box-drawing drop shadows.
func renderGradientLogo() string {
	maxCols := 0
	for _, line := range staiBannerArt {
		if n := len([]rune(line)); n > maxCols {
			maxCols = n
		}
	}
	if maxCols < 2 {
		maxCols = 2
	}
	var out strings.Builder
	for li, line := range staiBannerArt {
		runes := []rune(line)
		for col, ch := range runes {
			switch ch {
			case '█':
				t := float64(col) / float64(maxCols-1)
				out.WriteString(lipgloss.NewStyle().Foreground(interpolateGradient(t)).Render("█"))
			case ' ':
				out.WriteByte(' ')
			default:
				out.WriteString(styleBannerShadow.Render(string(ch)))
			}
		}
		if li < len(staiBannerArt)-1 {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func formatEffortLabel(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	default:
		return "default"
	}
}

func renderEffortBadge(effort string) string {
	label := formatEffortLabel(effort)
	switch label {
	case "low":
		return styleEffortLow.Render(label)
	case "medium":
		return styleEffortMedium.Render(label)
	case "high":
		return styleEffortHigh.Render(label)
	default:
		return styleEffortDefault.Render(label)
	}
}

func shortenHomePath(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

// truncatePathLeft trims the left side of a path by rune display width so
// multi-byte UTF-8 paths are never split mid-rune.
func truncatePathLeft(p string, maxCols int) string {
	if visibleLen(p) <= maxCols {
		return p
	}
	if maxCols <= 2 {
		return "…"
	}
	runes := []rune(p)
	cols := 1 // leading "…"
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := 1
		if isWideRune(runes[i]) {
			rw = 2
		}
		if cols+rw > maxCols {
			break
		}
		cols += rw
		start = i
	}
	return "…" + string(runes[start:])
}

// renderChatBanner builds the top-of-conversation hero banner: artistic 3D
// gradient STAI logo on the left, paired with Stai CLI version, active model &
// reasoning effort, and git repository path on the right.
func renderChatBanner(snap git.RepoSnapshot, activeModel, activeEffort string, width int) string {
	logo := renderGradientLogo()
	repoDisp := shortenHomePath(snap.Root)
	if repoDisp == "" {
		repoDisp = snap.Name
	}

	// Keep metadata lines concise when width is tight.
	maxMetaWidth := width - 34
	if width < 76 {
		maxMetaWidth = width - 4
	}
	if maxMetaWidth < 24 {
		maxMetaWidth = 24
	}
	repoDisp = truncatePathLeft(repoDisp, maxInt(16, maxMetaWidth-16))

	metaLines := []string{
		styleBannerTitle.Render("Stai CLI") + " " + styleBannerVer.Render(version),
		styleMetaKey.Render("Model:  ") + styleStatusModel.Render(activeModel) +
			styleMetaKey.Render(" · Effort: ") + renderEffortBadge(activeEffort),
		styleMetaKey.Render("Repo:   ") + styleMetaPath.Render(repoDisp) +
			" " + styleMuted.Render("("+snap.Badge()+")"),
		styleMuted.Render("Tips:   !git <cmd> · /model · /effort · /settings · /help"),
	}
	meta := strings.Join(metaLines, "\n")

	var body string
	if width >= 76 {
		body = lipgloss.JoinHorizontal(lipgloss.Center, logo, "    ", meta)
	} else {
		body = logo + "\n\n" + meta
	}
	return " " + strings.ReplaceAll(body, "\n", "\n ")
}

// renderChatStaticFeed renders the banner, divider, optional empty-state tips,
// and all completed entries without the active streaming block. Callers cache
// this string during SSE streaming so every incoming token only re-renders the
// active streaming block instead of the entire conversation history.
func renderChatStaticFeed(
	snap git.RepoSnapshot,
	activeModel, activeEffort string,
	entries []chatEntry,
	streaming bool,
	width int,
) string {
	if width < 28 {
		width = 28
	}
	innerW := width - 2
	if innerW < 24 {
		innerW = 24
	}

	var sections []string
	// Add 1 blank top margin line so the STAI banner doesn't sit flush against the top edge.
	sections = append(sections, "\n"+renderChatBanner(snap, activeModel, activeEffort, innerW))
	sections = append(sections, styleDivider.Render(strings.Repeat("─", width)))

	if len(entries) == 0 && !streaming {
		tipBox := styleEmptyCard.Width(minInt(innerW, 68)).Render(i18n.T("chat_empty_tips"))
		sections = append(sections, " "+strings.ReplaceAll(tipBox, "\n", "\n "))
	}

	lang := i18n.Current()
	for i := range entries {
		if entries[i].renderedCache == "" || entries[i].renderedWidth != width || entries[i].renderedLang != lang {
			entries[i].renderedCache = renderChatEntry(entries[i], width)
			entries[i].renderedWidth = width
			entries[i].renderedLang = lang
		}
		sections = append(sections, entries[i].renderedCache)
	}
	return strings.Join(sections, "\n\n")
}

// renderChatFeed renders the entire scrollable viewport content: hero banner,
// empty-state tips (when no messages yet), all completed chat entries, and any
// active streaming reply or thinking indicator.
func renderChatFeed(
	snap git.RepoSnapshot,
	activeModel, activeEffort string,
	entries []chatEntry,
	streaming bool,
	streamText string,
	streamStart time.Time,
	spinView string,
	width int,
) string {
	static := renderChatStaticFeed(snap, activeModel, activeEffort, entries, streaming, width)
	if !streaming {
		return static + "\n"
	}
	if width < 28 {
		width = 28
	}
	return static + "\n\n" + renderStreamingEntry(activeModel, activeEffort, streamText, streamStart, spinView, width) + "\n"
}

func formatTimestamp(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	return ts.Format("15:04:05")
}

func formatDurationShort(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Second {
		ms := d.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		return fmt.Sprintf("%dms", ms)
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

func maxBlockWidth(s string) int {
	best := 0
	for _, line := range strings.Split(s, "\n") {
		if w := lipgloss.Width(line); w > best {
			best = w
		}
	}
	return best
}

func renderSuggestedCmdList(cmds []string, maxWidth int) string {
	if len(cmds) == 0 {
		return ""
	}
	var lines []string
	lines = append(lines, styleMuted.Render(i18n.T("chat_suggested_list_header")))
	for i, c := range cmds {
		prefix := fmt.Sprintf("  [%d] ", i+1)
		cmdText := "!" + c
		avail := maxWidth - visibleLen(prefix)
		if avail > 12 && visibleLen(cmdText) > avail {
			cmdText = truncateRightCols(cmdText, avail)
		}
		lines = append(lines, styleCmdIndex.Render(prefix)+styleMdCodeGit.Render(cmdText))
	}
	return strings.Join(lines, "\n")
}

func renderChatEntry(e chatEntry, width int) string {
	switch e.Kind {
	case entryUser:
		maxBlock := clampInt(width*68/100, 22, 84)
		if maxBlock > width-4 {
			maxBlock = maxInt(16, width-4)
		}
		wrapped := wrapPlainText(e.Text, maxBlock)
		label := styleUserLabel.Render("you")
		if ts := formatTimestamp(e.Timestamp); ts != "" {
			label += " " + styleMuted.Render("· "+ts)
		}
		headerLine := lipgloss.PlaceHorizontal(width-1, lipgloss.Right, label)
		rule := styleUserDivider.Render(strings.Repeat("─", width))
		bodyW := clampInt(maxBlockWidth(wrapped), 1, maxBlock)
		alignedBody := lipgloss.NewStyle().Width(bodyW).Align(lipgloss.Right).Render(wrapped)
		placedBody := lipgloss.PlaceHorizontal(width-1, lipgloss.Right, alignedBody)
		return headerLine + "\n" + rule + "\n" + placedBody + "\n" + rule

	case entryAssistant:
		maxBlock := clampInt(width*82/100, 26, 104)
		if maxBlock > width-4 {
			maxBlock = maxInt(20, width-4)
		}
		var metaParts []string
		header := styleAILabel.Render("✦ stai")
		if e.Model != "" {
			metaParts = append(metaParts, styleStatusModel.Render(e.Model))
		}
		if e.Effort != "" && e.Effort != "off" {
			metaParts = append(metaParts, renderEffortBadge(e.Effort))
		}
		if ts := formatTimestamp(e.Timestamp); ts != "" {
			metaParts = append(metaParts, styleMuted.Render(ts))
		}
		if dur := formatDurationShort(e.Duration); dur != "" {
			metaParts = append(metaParts, styleMuted.Render(dur))
		}
		if e.Tokens > 0 {
			metaParts = append(metaParts, styleMuted.Render(fmt.Sprintf("%d tok", e.Tokens)))
		}
		if len(metaParts) > 0 {
			header += " " + styleMuted.Render("·") + " " + strings.Join(metaParts, " "+styleMuted.Render("·")+" ")
		}
		body := renderMarkdown(e.Text, maxBlock)
		if e.Cancelled {
			if body != "" {
				body += "\n"
			}
			body += styleMuted.Render(i18n.T("chat_cancelled"))
		}
		if len(e.SuggestedCmds) > 0 {
			if body != "" {
				body += "\n\n"
			}
			body += renderSuggestedCmdList(e.SuggestedCmds, maxBlock)
		}
		rule := styleAIDivider.Render(strings.Repeat("─", width))
		return " " + header + "\n" + rule + "\n" + indentBlock(body, " ") + "\n" + rule

	case entryGit:
		maxBlock := clampInt(width*78/100, 26, 96)
		if maxBlock > width-4 {
			maxBlock = maxInt(20, width-4)
		}
		var metaParts []string
		if e.Interactive {
			metaParts = append(metaParts, styleMuted.Render("interactive"))
		}
		if ts := formatTimestamp(e.Timestamp); ts != "" {
			metaParts = append(metaParts, styleMuted.Render(ts))
		}
		if dur := formatDurationShort(e.Duration); dur != "" {
			metaParts = append(metaParts, styleMuted.Render(dur))
		}
		if e.ExitCode == 0 {
			metaParts = append(metaParts, styleGitOK.Render("✓"))
		} else {
			metaParts = append(metaParts, styleErrText.Render(fmt.Sprintf("✖ exit %d", e.ExitCode)))
		}
		header := styleGitLabel.Render("⚡ git")
		if len(metaParts) > 0 {
			header += " " + styleMuted.Render("·") + " " + strings.Join(metaParts, " "+styleMuted.Render("·")+" ")
		}

		var body strings.Builder
		body.WriteString(styleGitLabel.Render("$ " + wrapPlainText(e.CmdDisplay, maxBlock)))
		if trimmed := strings.TrimRight(e.Text, "\n"); trimmed != "" {
			body.WriteByte('\n')
			body.WriteString(wrapPlainText(trimmed, maxBlock))
		}
		bodyStr := body.String()
		headerLine := lipgloss.PlaceHorizontal(width-1, lipgloss.Right, header)
		rule := styleGitDivider.Render(strings.Repeat("─", width))
		bodyW := clampInt(maxBlockWidth(bodyStr), 1, maxBlock)
		// Entire git block sits on the right (user action), while lines inside stay left-aligned so output columns stay neat.
		alignedBody := lipgloss.NewStyle().Width(bodyW).Align(lipgloss.Left).Render(bodyStr)
		placedBody := lipgloss.PlaceHorizontal(width-1, lipgloss.Right, alignedBody)
		return headerLine + "\n" + rule + "\n" + placedBody + "\n" + rule

	case entryError:
		wrapped := wrapPlainText(e.Text, maxInt(20, width-4))
		return indentBlock(styleErrText.Render("✖ "+wrapped), " ")

	default: // entrySystem
		wrapped := wrapPlainText(e.Text, maxInt(20, width-4))
		return indentBlock(styleMuted.Render(wrapped), " ")
	}
}

func renderStreamingEntry(model, effort, streamText string, streamStart time.Time, spinView string, width int) string {
	maxBlock := clampInt(width*82/100, 26, 104)
	if maxBlock > width-4 {
		maxBlock = maxInt(20, width-4)
	}
	var metaParts []string
	if model != "" {
		metaParts = append(metaParts, styleStatusModel.Render(model))
	}
	if effort != "" && effort != "off" {
		metaParts = append(metaParts, renderEffortBadge(effort))
	}
	if ts := formatTimestamp(streamStart); ts != "" {
		metaParts = append(metaParts, styleMuted.Render(ts))
	}
	header := styleAILabel.Render("✦ stai")
	if len(metaParts) > 0 {
		header += " " + styleMuted.Render("·") + " " + strings.Join(metaParts, " "+styleMuted.Render("·")+" ")
	}
	var body string
	if strings.TrimSpace(streamText) != "" {
		body = renderMarkdown(streamText, maxBlock) + "\n" + spinView + " " + styleMuted.Render(i18n.T("chat_thinking"))
	} else {
		body = spinView + " " + styleMuted.Render(i18n.T("chat_thinking")+" (Ctrl+C / Esc)")
	}
	rule := styleAIDivider.Render(strings.Repeat("─", width))
	return " " + header + "\n" + rule + "\n" + indentBlock(body, " ") + "\n" + rule
}

// renderMarkdown provides lightweight, zero-dependency Markdown styling for AI
// replies (headings, bold, inline code, bullet lists, and fenced code blocks),
// tolerating unclosed code fences cleanly during live SSE streaming.
func renderMarkdown(src string, maxWidth int) string {
	if maxWidth < 16 {
		maxWidth = 16
	}
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []string
	inFence := false
	fenceLang := ""

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				inFence = true
				fenceLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				header := "┌─"
				if fenceLang != "" {
					header += " " + styleMdFenceLang.Render(fenceLang) + " "
				}
				rem := maxWidth - lipgloss.Width(header) - 2
				if rem < 4 {
					rem = 4
				}
				out = append(out, styleMdFenceBorder.Render("┌─")+func() string {
					if fenceLang != "" {
						return " " + styleMdFenceLang.Render(fenceLang) + " "
					}
					return ""
				}()+styleMdFenceBorder.Render(strings.Repeat("─", minInt(rem, 36))))
			} else {
				inFence = false
				fenceLang = ""
				out = append(out, styleMdFenceBorder.Render("└"+strings.Repeat("─", minInt(maxWidth-4, 38))))
			}
			continue
		}

		if inFence {
			codeLine := rawLine
			wrapped := wrapPlainText(codeLine, maxInt(12, maxWidth-4))
			for _, wl := range strings.Split(wrapped, "\n") {
				t := strings.TrimSpace(wl)
				var styled string
				if strings.HasPrefix(t, "git ") || strings.HasPrefix(t, "!git ") || strings.HasPrefix(t, "$ git ") {
					styled = styleMdCodeGit.Render(wl)
				} else {
					styled = styleMdCodeBody.Render(wl)
				}
				out = append(out, styleMdFenceBorder.Render("│ ")+styled)
			}
			continue
		}

		if trimmed == "" {
			out = append(out, "")
			continue
		}

		// Headings: #, ##, ###
		if strings.HasPrefix(trimmed, "### ") || strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "# ") {
			h := strings.TrimLeft(trimmed, "#")
			h = strings.TrimSpace(h)
			for _, wl := range strings.Split(wrapPlainText(h, maxWidth), "\n") {
				out = append(out, styleMdHeading.Render(wl))
			}
			continue
		}

		// Bullet items: "- " or "* "
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			leadSpaces := len(rawLine) - len(strings.TrimLeft(rawLine, " "))
			indent := strings.Repeat(" ", minInt(leadSpaces, 4))
			itemText := strings.TrimSpace(trimmed[2:])
			wrapped := wrapPlainText(itemText, maxInt(12, maxWidth-len(indent)-2))
			parts := strings.Split(wrapped, "\n")
			for idx, p := range parts {
				if idx == 0 {
					out = append(out, indent+styleMdBullet.Render("•")+" "+renderInlineMarkdown(p))
				} else {
					out = append(out, indent+"  "+renderInlineMarkdown(p))
				}
			}
			continue
		}

		// Regular paragraph line
		wrapped := wrapPlainText(rawLine, maxWidth)
		for _, wl := range strings.Split(wrapped, "\n") {
			out = append(out, renderInlineMarkdown(wl))
		}
	}

	if inFence {
		out = append(out, styleMdFenceBorder.Render("└"+strings.Repeat("─", minInt(maxWidth-4, 38))))
	}
	return strings.Join(out, "\n")
}

// renderInlineMarkdown styles inline `code` and **bold** spans without
// mutating unmatched delimiters.
func renderInlineMarkdown(line string) string {
	var b strings.Builder
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			end := strings.IndexByte(line[i+1:], '`')
			if end >= 0 {
				code := line[i+1 : i+1+end]
				b.WriteString(styleMdCode.Render(" " + code + " "))
				i += end + 2
				continue
			}
		}
		if i+1 < len(line) && line[i] == '*' && line[i+1] == '*' {
			end := strings.Index(line[i+2:], "**")
			if end > 0 {
				boldText := line[i+2 : i+2+end]
				b.WriteString(styleMdBold.Render(boldText))
				i += end + 4
				continue
			}
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

// wrapPlainText wraps text by display column width (CJK-aware via visibleLen)
// while preserving explicit newlines.
func wrapPlainText(s string, maxWidth int) string {
	if maxWidth < 8 {
		maxWidth = 8
	}
	srcLines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	for _, line := range srcLines {
		if line == "" || visibleLen(line) <= maxWidth {
			out = append(out, line)
			continue
		}
		var cur strings.Builder
		curW := 0
		for _, r := range line {
			rw := 1
			if isWideRune(r) {
				rw = 2
			}
			if curW+rw > maxWidth && curW > 0 {
				out = append(out, cur.String())
				cur.Reset()
				curW = 0
			}
			cur.WriteRune(r)
			curW += rw
		}
		if cur.Len() > 0 {
			out = append(out, cur.String())
		}
	}
	return strings.Join(out, "\n")
}

func indentBlock(s, prefix string) string {
	if s == "" {
		return ""
	}
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
