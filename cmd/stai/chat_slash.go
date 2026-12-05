package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func (m chatModel) handleSlashCommand(raw string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return m, nil
	}
	cmd := strings.ToLower(fields[0])
	arg := ""
	if len(fields) > 1 {
		arg = strings.TrimSpace(raw[len(fields[0]):])
	}
	m.recordSlashUsage(cmd)

	switch cmd {
	case "/exit", "/quit", "/q":
		return m, tea.Quit

	case "/help", "/?":
		m.followBottom = true
		m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_help_text")})
		m.syncLayout()
		return m, nil

	case "/clear", "/reset":
		m.history = nil
		m.entries = nil
		m.feedGen++
		m.suggestedCmds = nil
		m.followBottom = true
		m.hasUnseenOutput = false
		m.notice = i18n.T("chat_cleared")
		m.syncLayout()
		return m, nil

	case "/refresh", "/reload":
		if snap, err := git.CollectRepoSnapshot(m.snap.Root); err == nil {
			m.snap = snap
			m.followBottom = true
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_refreshed", m.snap.Badge())})
		} else {
			m.appendEntry(chatEntry{Kind: entryError, Text: "stai: " + err.Error()})
		}
		m.syncLayout()
		return m, nil

	case "/diff", "/changes":
		diff, err := diffOrFallback(m.cfg.Global.IgnorePatterns,
			func() ([]byte, error) {
				return git.WorkingTreeDiffDirExclude(m.snap.Root, m.cfg.Global.IgnorePatterns)
			},
			func() ([]byte, error) { return git.WorkingTreeDiffDir(m.snap.Root) },
		)
		if err != nil {
			m.appendEntry(chatEntry{Kind: entryError, Text: "stai: " + err.Error()})
			m.syncLayout()
			return m, nil
		}
		if len(bytes.TrimSpace(diff)) == 0 {
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_diff_empty")})
			m.syncLayout()
			return m, nil
		}
		text := string(diff)
		if limit := m.cfg.Commit.MaxDiffChars; limit > 0 && len(text) > limit {
			cut := limit
			for cut > 0 && (text[cut]&0xC0) == 0x80 {
				cut--
			}
			text = text[:cut] + "\n...(diff truncated)"
		}
		m.appendHistory(ai.ChatTurn{
			Role:    "user",
			Content: ai.WrapChatUserContext("diff", "Current working-tree/staged diff injected via /diff:", text),
		})
		m.followBottom = true
		m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_diff_injected", len(text))})
		m.syncLayout()
		return m, nil

	case "/show":
		rev := strings.TrimSpace(arg)
		if rev == "" {
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_show_usage")})
			m.syncLayout()
			return m, nil
		}
		if strings.HasPrefix(rev, "-") {
			m.appendEntry(chatEntry{Kind: entryError, Text: "stai: invalid revision: must not start with '-'"})
			m.syncLayout()
			return m, nil
		}
		out, err := git.ShowCommitDir(m.snap.Root, rev, m.cfg.Global.IgnorePatterns)
		if err != nil {
			m.appendEntry(chatEntry{Kind: entryError, Text: "stai: " + err.Error()})
			m.syncLayout()
			return m, nil
		}
		text := string(out)
		if limit := m.cfg.Commit.MaxDiffChars; limit > 0 && len(text) > limit {
			cut := limit
			for cut > 0 && (text[cut]&0xC0) == 0x80 {
				cut--
			}
			text = text[:cut] + "\n...(commit truncated)"
		}
		m.appendHistory(ai.ChatTurn{
			Role:    "user",
			Content: ai.WrapChatUserContext("commit", fmt.Sprintf("Commit details for %s injected via /show:", rev), text),
		})
		m.followBottom = true
		m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_show_injected", rev, len(text))})
		m.syncLayout()
		return m, nil

	case "/run", "/exec", "/execute":
		if len(m.suggestedCmds) == 0 {
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_no_suggested_cmd")})
			m.syncLayout()
			return m, nil
		}
		idx := len(m.suggestedCmds) - 1
		if arg != "" {
			n, err := strconv.Atoi(arg)
			if err != nil || n < 1 || n > len(m.suggestedCmds) {
				m.appendEntry(chatEntry{Kind: entryError, Text: fmt.Sprintf("stai: invalid command index %q (1..%d)", arg, len(m.suggestedCmds))})
				m.syncLayout()
				return m, nil
			}
			idx = n - 1
		}
		m.ta.SetValue("!" + m.suggestedCmds[idx])
		m.ta.CursorEnd()
		m.notice = i18n.T("chat_run_prefilled")
		m.syncLayout()
		return m, nil

	case "/copy", "/cp", "/yank":
		return m.handleCopyCommand(arg)

	case "/model":
		if strings.EqualFold(arg, "reset") {
			st := config.LoadChatState()
			st.LastModel = ""
			_ = config.SaveChatState(st)
			m.activeModel = config.ResolveChatModel(m.cfg, "", os.Getenv("STAI_MODEL"), "")
			m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
			m.followBottom = true
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_model_reset", m.activeModel)})
			m.syncLayout()
			return m, nil
		}
		if arg != "" {
			parts := strings.Fields(arg)
			if len(parts) >= 2 {
				norm, ok := config.NormalizeReasoningEffort(parts[1])
				if !ok {
					m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("chat_effort_invalid", parts[1])})
					m.syncLayout()
					return m, nil
				}
				return m.switchModelAndEffort(parts[0], norm)
			}
			return m.switchModel(parts[0])
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		m.reqID++
		reqID := m.reqID
		m.cancelReq = cancel
		m.mode = modeLoadingModels
		m.ta.Blur()
		m.syncLayout()
		client := m.client
		return m, tea.Batch(m.spin.Tick, func() tea.Msg {
			defer cancel()
			models, err := client.ListModels(ctx)
			return modelsLoadedMsg{reqID: reqID, models: models, err: err}
		})

	case "/effort", "/think", "/reasoning":
		if strings.EqualFold(arg, "reset") {
			st := config.LoadChatState()
			st.LastEffort = ""
			_ = config.SaveChatState(st)
			m.activeEffort = config.ResolveChatEffort(m.cfg, "", os.Getenv("STAI_REASONING_EFFORT"), "")
			m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
			m.followBottom = true
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_effort_reset", formatEffortLabel(m.activeEffort))})
			m.syncLayout()
			return m, nil
		}
		if arg != "" {
			norm, ok := config.NormalizeReasoningEffort(arg)
			if !ok {
				m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("chat_effort_invalid", arg)})
				m.syncLayout()
				return m, nil
			}
			return m.switchEffort(norm)
		}
		m.effortCursor = 0
		for i, opt := range effortOptions {
			if opt == m.activeEffort {
				m.effortCursor = i
				break
			}
		}
		m.mode = modeEffortPicker
		m.ta.Blur()
		m.syncLayout()
		return m, nil

	case "/settings", "/config":
		m.mode = modeSettings
		m.settingErr = ""
		m.ta.Blur()
		m.syncLayout()
		return m, nil

	default:
		m.followBottom = true
		m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("chat_unknown_slash", cmd)})
		m.syncLayout()
		return m, nil
	}
}

func (m chatModel) handleCopyCommand(arg string) (tea.Model, tea.Cmd) {
	a := strings.TrimSpace(arg)
	// /copy <n> -> copy nth suggested git command
	if n, err := strconv.Atoi(a); err == nil {
		if n < 1 || n > len(m.suggestedCmds) {
			m.appendEntry(chatEntry{Kind: entryError, Text: fmt.Sprintf("stai: invalid command index %q (1..%d)", a, len(m.suggestedCmds))})
			m.syncLayout()
			return m, nil
		}
		cmdText := m.suggestedCmds[n-1]
		if cerr := chatWriteClipboardFn(cmdText); cerr != nil {
			m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("clipboard_failed", cerr)})
		} else {
			m.followBottom = true
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_copied_cmd", n, cmdText)})
		}
		m.syncLayout()
		return m, nil
	}

	// /copy git -> copy latest !git execution output
	if strings.EqualFold(a, "git") {
		for i := len(m.entries) - 1; i >= 0; i-- {
			if m.entries[i].Kind == entryGit {
				payload := m.entries[i].Text
				if strings.TrimSpace(payload) == "" {
					payload = m.entries[i].CmdDisplay
				}
				if cerr := chatWriteClipboardFn(payload); cerr != nil {
					m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("clipboard_failed", cerr)})
				} else {
					m.followBottom = true
					m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_copied_git", len(payload))})
				}
				m.syncLayout()
				return m, nil
			}
		}
		m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_copy_nothing")})
		m.syncLayout()
		return m, nil
	}

	// /copy -> copy latest AI reply
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].Kind == entryAssistant && strings.TrimSpace(m.entries[i].Text) != "" {
			payload := m.entries[i].Text
			if cerr := chatWriteClipboardFn(payload); cerr != nil {
				m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("clipboard_failed", cerr)})
			} else {
				m.followBottom = true
				m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_copied_reply", len(payload))})
			}
			m.syncLayout()
			return m, nil
		}
	}
	m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_copy_nothing")})
	m.syncLayout()
	return m, nil
}

func (m chatModel) switchModel(modelName string) (tea.Model, tea.Cmd) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return m, nil
	}
	m.activeModel = modelName
	m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
	st := config.LoadChatState()
	st.LastModel = modelName
	if err := config.SaveChatState(st); err != nil {
		logf("chat state save failed: %v", err)
	}
	m.followBottom = true
	m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_model_switched", modelName)})
	m.syncLayout()
	return m, nil
}

func (m chatModel) switchModelAndEffort(modelName, effort string) (tea.Model, tea.Cmd) {
	modelName = strings.TrimSpace(modelName)
	norm, ok := config.NormalizeReasoningEffort(effort)
	if modelName == "" || !ok {
		return m, nil
	}
	m.activeModel = modelName
	m.activeEffort = norm
	m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
	st := config.LoadChatState()
	st.LastModel = modelName
	st.LastEffort = norm
	if err := config.SaveChatState(st); err != nil {
		logf("chat state save failed: %v", err)
	}
	m.followBottom = true
	m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_model_effort_switched", modelName, formatEffortLabel(norm))})
	m.syncLayout()
	return m, nil
}

func (m chatModel) switchEffort(effort string) (tea.Model, tea.Cmd) {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return m, nil
	}
	m.activeEffort = norm
	m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
	st := config.LoadChatState()
	st.LastEffort = norm
	if err := config.SaveChatState(st); err != nil {
		logf("chat state save failed: %v", err)
	}
	m.followBottom = true
	m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_effort_switched", formatEffortLabel(norm))})
	m.syncLayout()
	return m, nil
}

func (m chatModel) saveSetting(item chatSettingItem, rawVal string) (tea.Model, tea.Cmd) {
	tomlLit, disp, err := formatSettingTOML(item, rawVal)
	if err != nil {
		m.settingErr = err.Error()
		m.syncLayout()
		return m, nil
	}
	if err := config.UpdateGlobalKey(item.Section, item.Key, tomlLit); err != nil {
		m.settingErr = err.Error()
		m.syncLayout()
		return m, nil
	}
	if reloaded, lerr := config.LoadForDir(m.snap.Root); lerr == nil {
		m.cfg = reloaded
		setLangFromConfig(m.cfg)
		m.ta.Placeholder = i18n.T("chat_placeholder")
		if item.Section == "chat" && item.Key == "reasoning_effort" {
			if norm, ok := config.NormalizeReasoningEffort(m.cfg.Chat.ReasoningEffort); ok {
				m.activeEffort = norm
			}
		}
		m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
	} else {
		logf("config reload after save failed: %v", lerr)
	}
	m.settingErr = ""
	m.settingInput.Blur()
	m.mode = modeSettings
	m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_settings_saved", item.Section, item.Key, disp)})
	m.syncLayout()
	return m, nil
}

func (m *chatModel) appendHistory(turn ai.ChatTurn) {
	m.history = append(m.history, turn)
	maxMsgs := m.cfg.Chat.MaxHistory * 2
	if maxMsgs < 2 {
		maxMsgs = 40
	}
	if len(m.history) > maxMsgs {
		m.history = append([]ai.ChatTurn(nil), m.history[len(m.history)-maxMsgs:]...)
	}
}
