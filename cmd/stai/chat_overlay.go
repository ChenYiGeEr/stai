package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func (m chatModel) renderOverlay() string {
	switch m.mode {
	case modeLoadingModels:
		return " " + m.spin.View() + " " + styleMuted.Render(i18n.T("chat_loading_models"))

	case modeRunningGit:
		return " " + m.spin.View() + " " + styleMuted.Render("git...")

	case modeConfirmDanger:
		warnText := i18n.T("chat_danger_prompt", m.pendingGitDisp, m.pendingReason)
		return " " + strings.ReplaceAll(styleDangerBox.Width(minInt(m.width-4, 96)).Render("⚠ "+warnText), "\n", "\n ")

	case modeModelPicker:
		var lines []string
		lines = append(lines, styleStatusBar.Render(i18n.T("chat_model_picker_title")))
		start, end := visibleWindow(m.modelCursor, len(m.modelList), 8)
		for i := start; i < end; i++ {
			name := m.modelList[i]
			mark := "  "
			if name == m.activeModel {
				mark = "● "
			}
			row := mark + name
			if i == m.modelCursor {
				lines = append(lines, styleSelected.Render("> "+row+" "))
			} else {
				lines = append(lines, "  "+row)
			}
		}
		return indentBlock(stylePanelBox.Render(strings.Join(lines, "\n")), " ")

	case modeEffortPicker:
		var lines []string
		lines = append(lines, styleStatusBar.Render(i18n.T("chat_effort_picker_title")))
		for i, opt := range effortOptions {
			mark := "  "
			if opt == m.activeEffort {
				mark = "● "
			}
			label := opt
			if opt == "off" {
				label = "off (default)"
			}
			row := mark + label
			if i == m.effortCursor {
				lines = append(lines, styleSelected.Render("> "+row+" "))
			} else {
				lines = append(lines, "  "+row)
			}
		}
		return indentBlock(stylePanelBox.Render(strings.Join(lines, "\n")), " ")

	case modeSettings, modeSettingsEdit:
		panelW := minInt(maxInt(42, m.width-4), 104)
		innerW := panelW - 4
		var lines []string
		lines = append(lines, styleStatusBar.Render(i18n.T("chat_settings_title")))
		start, end := visibleWindow(m.settingCursor, len(m.settings), 7)
		for i := start; i < end; i++ {
			it := m.settings[i]
			row := fmt.Sprintf("%-26s = %s", it.Section+"."+it.Key, displaySettingValue(it, m.cfg))
			if i == m.settingCursor {
				lines = append(lines, styleSelected.Render("> "+row+" "))
			} else {
				lines = append(lines, "  "+row)
			}
		}
		if m.settingCursor >= 0 && m.settingCursor < len(m.settings) {
			it := m.settings[m.settingCursor]
			if it.DescKey != "" {
				desc := wrapPlainText(i18n.T(it.DescKey), maxInt(20, innerW-4))
				lines = append(lines, styleDivider.Render(strings.Repeat("─", maxInt(16, innerW))))
				lines = append(lines, styleStatusBar.Render("ℹ "+it.Section+"."+it.Key)+": "+styleMetaVal.Render(desc))
			}
		}
		if m.mode == modeSettingsEdit && m.settingCursor >= 0 && m.settingCursor < len(m.settings) {
			it := m.settings[m.settingCursor]
			lines = append(lines, "")
			lines = append(lines, styleMuted.Render(i18n.T("chat_settings_edit_hint", it.Section, it.Key)))
			lines = append(lines, m.settingInput.View())
		}
		if m.settingErr != "" {
			lines = append(lines, styleErrText.Render("error: "+m.settingErr))
		}
		return indentBlock(stylePanelBox.Width(panelW).Render(strings.Join(lines, "\n")), " ")

	default:
		if len(m.runMatches) > 0 {
			return renderRunPopup(m.runMatches, m.runCursor, m.width)
		}
		if len(m.slashMatches) > 0 {
			return renderSlashPopup(m.slashMatches, m.slashCursor, m.width)
		}
		if m.hasUnseenOutput && !m.followBottom {
			return " " + styleStatusBar.Render(i18n.T("chat_new_output_hint"))
		}
		if !m.followBottom && !m.vp.AtBottom() {
			pct := int(m.vp.ScrollPercent() * 100)
			return " " + styleMuted.Render(i18n.T("chat_scrolled_hint", pct))
		}
		if m.notice != "" {
			return " " + styleMuted.Render(m.notice)
		}
		if len(m.suggestedCmds) == 1 {
			return " " + styleMuted.Render("▸ "+i18n.T("chat_suggested_hint", m.suggestedCmds[0]))
		}
		if len(m.suggestedCmds) > 1 {
			n := len(m.suggestedCmds)
			return " " + styleMuted.Render("▸ "+i18n.T("chat_suggested_multi_hint", n, n))
		}
		return ""
	}
}

func (m chatModel) renderStatusFooter() string {
	left := fmt.Sprintf(" %s %s %s %s %s %s",
		styleStatusBar.Render("●"),
		styleStatusModel.Render(m.activeModel),
		styleMuted.Render("·"),
		renderEffortBadge(m.activeEffort),
		styleMuted.Render("·"),
		styleMuted.Render(fmt.Sprintf("%s (%s)", m.snap.Name, m.snap.Badge())),
	)
	right := styleMuted.Render(i18n.T("chat_footer_keys")) + " "
	leftW := lipgloss.Width(left)
	rightW := lipgloss.Width(right)
	if leftW+rightW+2 <= m.width {
		gap := strings.Repeat(" ", m.width-leftW-rightW)
		return left + gap + right
	}
	// Narrow terminal: keep left status clean on one single line.
	if leftW > m.width {
		return " " + styleStatusModel.Render(m.activeModel) + " · " + renderEffortBadge(m.activeEffort)
	}
	return left
}

func (m chatModel) renderFooter() string {
	var parts []string
	if overlay := m.renderOverlay(); overlay != "" {
		parts = append(parts, overlay)
	}
	parts = append(parts, styleDivider.Render(strings.Repeat("─", maxInt(10, m.width))))
	parts = append(parts, indentBlock(m.ta.View(), " "))
	parts = append(parts, m.renderStatusFooter())
	return strings.Join(parts, "\n")
}

func (m chatModel) View() string {
	return m.vp.View() + "\n" + m.renderFooter()
}

func visibleWindow(cursor, total, maxVisible int) (int, int) {
	if total <= maxVisible {
		return 0, total
	}
	start := cursor - maxVisible/2
	if start < 0 {
		start = 0
	}
	if start+maxVisible > total {
		start = total - maxVisible
	}
	return start, start + maxVisible
}
