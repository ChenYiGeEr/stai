package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

var (
	styleHelpSection = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"})
	styleHelpCmd = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#059669", Dark: "#34D399"})
	styleHelpBadge = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#C084FC"})
	styleHelpExCmd = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#1E293B", Dark: "#E2E8F0"})
	styleHelpBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#334155"}).
			Padding(0, 2)
)

// renderHelp produces the rich Lip Gloss CLI help output for `stai --help`.
func renderHelp() string {
	var b strings.Builder

	// Hero section: 3D gradient STAI logo + version & usage overview.
	logo := renderGradientLogo()
	heroMeta := strings.Join([]string{
		styleBannerTitle.Render("Stai CLI") + " " + styleBannerVer.Render(version),
		styleMuted.Render(i18n.T("usage_subtitle")),
		"",
		styleHelpCmd.Render("▸ ") + styleHelpExCmd.Render(i18n.T("usage_syntax_default")),
		styleMuted.Render("  " + i18n.T("usage_syntax_cmd")),
	}, "\n")
	b.WriteByte('\n')
	b.WriteString(indentBlock(lipgloss.JoinHorizontal(lipgloss.Center, logo, "    ", heroMeta), " "))
	b.WriteString("\n\n")

	// Quick Start examples box.
	examples := []struct{ cmd, key string }{
		{"stai", "usage_ex_chat"},
		{"stai gen", "usage_ex_gen"},
		{"stai review -rev HEAD", "usage_ex_review"},
		{"stai pr", "usage_ex_pr"},
		{"stai install", "usage_ex_install"},
	}
	exMax := 0
	for _, ex := range examples {
		if len(ex.cmd) > exMax {
			exMax = len(ex.cmd)
		}
	}
	var exLines []string
	exLines = append(exLines, styleHelpSection.Render(i18n.T("usage_section_examples")))
	for _, ex := range examples {
		pad := strings.Repeat(" ", exMax-len(ex.cmd)+2)
		exLines = append(exLines, fmt.Sprintf("  %s %s%s%s",
			stylePromptGlyph.Render("$"),
			styleHelpExCmd.Render(ex.cmd),
			pad,
			styleMuted.Render(i18n.T(ex.key)),
		))
	}
	b.WriteString(indentBlock(styleHelpBox.Render(strings.Join(exLines, "\n")), " "))
	b.WriteString("\n\n")

	// Command groups.
	groups := []struct {
		title string
		cmds  []string
	}{
		{i18n.T("usage_group_chat"), []string{"chat"}},
		{i18n.T("usage_group_generate"), []string{"gen", "pr", "pr-title", "squash-msg", "stash-msg", "split", "changelog"}},
		{i18n.T("usage_group_review"), []string{"review", "review-branch", "apply-fixes"}},
		{i18n.T("usage_group_explain"), []string{"explain", "why"}},
		{i18n.T("usage_group_setup"), []string{"install", "uninstall", "config", "doctor", "mcp", "version"}},
		{i18n.T("usage_group_system"), []string{"hook", "mergetool"}},
	}

	colWidth := 16
	for _, g := range groups {
		b.WriteString(" " + styleHelpSection.Render("▸ "+g.title) + "\n")
		for _, c := range g.cmds {
			key := "usage_cmd_" + strings.ReplaceAll(c, "-", "_")
			label := c
			extra := ""
			if c == "chat" {
				extra = " " + styleHelpBadge.Render("[default]")
			}
			rawLen := len(label)
			if c == "chat" {
				rawLen += len(" [default]")
			}
			pad := colWidth - rawLen
			if pad < 2 {
				pad = 2
			}
			b.WriteString(fmt.Sprintf("   %s%s%s%s\n",
				styleHelpCmd.Render(label),
				extra,
				strings.Repeat(" ", pad),
				styleMetaVal.Render(i18n.T(key)),
			))
		}
		b.WriteByte('\n')
	}

	// Config & Environment footer card.
	cfgRows := []struct{ labelKey, valKey string }{
		{"usage_cfg_files_label", "usage_cfg_files_val"},
		{"usage_cfg_env_label", "usage_cfg_env_val"},
		{"usage_cfg_disable_label", "usage_cfg_disable_val"},
	}
	lblW := 0
	for _, r := range cfgRows {
		if w := visibleLen(i18n.T(r.labelKey)); w > lblW {
			lblW = w
		}
	}
	var cfgLines []string
	cfgLines = append(cfgLines, styleHelpSection.Render(i18n.T("usage_section_config")))
	for _, r := range cfgRows {
		lbl := i18n.T(r.labelKey)
		pad := strings.Repeat(" ", maxInt(1, lblW-visibleLen(lbl)+2))
		cfgLines = append(cfgLines, fmt.Sprintf("  %s%s%s",
			styleMetaKey.Render(lbl+":"),
			pad,
			styleMuted.Render(i18n.T(r.valKey)),
		))
	}
	b.WriteString(indentBlock(styleHelpBox.Render(strings.Join(cfgLines, "\n")), " "))
	b.WriteByte('\n')

	return b.String()
}

func printHelp(w io.Writer) {
	_, _ = io.WriteString(w, renderHelp())
}
