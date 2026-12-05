package main

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func (m chatModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.mode {
	case modeStreaming:
		switch msg.String() {
		case "ctrl+c", "esc":
			if m.cancelReq != nil {
				m.cancelReq()
			}
		case "pgup", "ctrl+u":
			m.vp.HalfViewUp()
			m.followBottom = m.vp.AtBottom()
			m.syncViewportHeight()
		case "pgdown", "ctrl+f":
			m.vp.HalfViewDown()
			m.followBottom = m.vp.AtBottom()
			if m.followBottom {
				m.hasUnseenOutput = false
			}
			m.syncViewportHeight()
		case "alt+up":
			m.vp.LineUp(3)
			m.followBottom = m.vp.AtBottom()
			m.syncViewportHeight()
		case "alt+down":
			m.vp.LineDown(3)
			m.followBottom = m.vp.AtBottom()
			if m.followBottom {
				m.hasUnseenOutput = false
			}
			m.syncViewportHeight()
		case "end", "ctrl+g":
			m.vp.GotoBottom()
			m.followBottom = true
			m.hasUnseenOutput = false
			m.syncViewportHeight()
		}
		return m, nil

	case modeLoadingModels, modeRunningGit:
		if msg.String() == "ctrl+c" {
			if m.cancelReq != nil {
				m.cancelReq()
				m.cancelReq = nil
			}
			m.reqID++
			m.mode = modeInput
			focusCmd := m.ta.Focus()
			m.syncLayout()
			return m, focusCmd
		}
		return m, nil

	case modeConfirmDanger:
		switch strings.ToLower(msg.String()) {
		case "y":
			args := m.pendingGitArgs
			disp := m.pendingGitDisp
			m.pendingGitArgs = nil
			m.pendingGitDisp = ""
			m.pendingReason = ""
			return m.executeGitArgs(args, disp)
		case "n", "esc", "ctrl+c", "enter":
			m.pendingGitArgs = nil
			m.pendingGitDisp = ""
			m.pendingReason = ""
			m.mode = modeInput
			focusCmd := m.ta.Focus()
			m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_danger_aborted")})
			m.syncLayout()
			return m, focusCmd
		}
		return m, nil

	case modeModelPicker:
		switch msg.String() {
		case "up", "k":
			if m.modelCursor > 0 {
				m.modelCursor--
			}
		case "down", "j":
			if m.modelCursor < len(m.modelList)-1 {
				m.modelCursor++
			}
		case "esc", "ctrl+c", "q":
			m.mode = modeInput
			focusCmd := m.ta.Focus()
			m.syncLayout()
			return m, focusCmd
		case "enter":
			if len(m.modelList) == 0 {
				m.mode = modeInput
				focusCmd := m.ta.Focus()
				m.syncLayout()
				return m, focusCmd
			}
			chosen := m.modelList[m.modelCursor]
			m.activeModel = chosen
			m.client = newChatAIClient(m.cfg, m.activeModel, m.activeEffort)
			st := config.LoadChatState()
			st.LastModel = chosen
			if err := config.SaveChatState(st); err != nil {
				logf("chat state save failed: %v", err)
			}
			// Step 2 of interactive /model: offer reasoning effort selection
			// right after picking the model (cursor defaults to current effort).
			m.effortCursor = 0
			for i, opt := range effortOptions {
				if opt == m.activeEffort {
					m.effortCursor = i
					break
				}
			}
			m.effortFromModelPicker = true
			m.mode = modeEffortPicker
			m.syncLayout()
			return m, nil
		}
		return m, nil

	case modeEffortPicker:
		switch msg.String() {
		case "up", "k":
			if m.effortCursor > 0 {
				m.effortCursor--
			}
		case "down", "j":
			if m.effortCursor < len(effortOptions)-1 {
				m.effortCursor++
			}
		case "esc", "ctrl+c", "q":
			fromModel := m.effortFromModelPicker
			m.effortFromModelPicker = false
			m.mode = modeInput
			focusCmd := m.ta.Focus()
			if fromModel {
				m.followBottom = true
				m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_model_switched", m.activeModel)})
			}
			m.syncLayout()
			return m, focusCmd
		case "enter":
			fromModel := m.effortFromModelPicker
			m.effortFromModelPicker = false
			chosen := effortOptions[m.effortCursor]
			m.mode = modeInput
			focusCmd := m.ta.Focus()
			if fromModel {
				next, _ := m.switchModelAndEffort(m.activeModel, chosen)
				nm := next.(chatModel)
				nm.syncLayout()
				return nm, focusCmd
			}
			next, _ := m.switchEffort(chosen)
			nm := next.(chatModel)
			nm.syncLayout()
			return nm, focusCmd
		}
		return m, nil

	case modeSettings:
		switch msg.String() {
		case "up", "k":
			if m.settingCursor > 0 {
				m.settingCursor--
				m.syncViewportHeight()
			}
		case "down", "j":
			if m.settingCursor < len(m.settings)-1 {
				m.settingCursor++
				m.syncViewportHeight()
			}
		case "esc", "ctrl+c", "q":
			m.mode = modeInput
			m.settingErr = ""
			focusCmd := m.ta.Focus()
			m.syncLayout()
			return m, focusCmd
		case "enter", " ":
			item := m.settings[m.settingCursor]
			if item.Kind == settingBool {
				cur := item.Get(m.cfg)
				next := "true"
				if cur == "true" {
					next = "false"
				}
				return m.saveSetting(item, next)
			}
			if item.Kind == settingEnum && len(item.Options) > 0 {
				cur := item.Get(m.cfg)
				next := item.Options[0]
				for i, o := range item.Options {
					if o == cur {
						next = item.Options[(i+1)%len(item.Options)]
						break
					}
				}
				return m.saveSetting(item, next)
			}
			// Text / number / secret inline edit
			m.settingErr = ""
			m.settingInput.SetValue("")
			if item.Kind == settingSecret {
				m.settingInput.EchoMode = textinput.EchoPassword
				m.settingInput.Placeholder = maskKey(item.Get(m.cfg))
			} else {
				m.settingInput.EchoMode = textinput.EchoNormal
				m.settingInput.SetValue(item.Get(m.cfg))
				m.settingInput.CursorEnd()
			}
			focusCmd := m.settingInput.Focus()
			m.mode = modeSettingsEdit
			m.syncLayout()
			return m, focusCmd
		}
		return m, nil

	case modeSettingsEdit:
		switch msg.String() {
		case "esc", "ctrl+c":
			m.mode = modeSettings
			m.settingErr = ""
			m.settingInput.Blur()
			m.syncLayout()
			return m, nil
		case "enter":
			item := m.settings[m.settingCursor]
			return m.saveSetting(item, m.settingInput.Value())
		}
		var cmd tea.Cmd
		m.settingInput, cmd = m.settingInput.Update(msg)
		return m, cmd
	}

	// modeInput: handle active `/run ` numbered picker keys first.
	if len(m.runMatches) > 0 {
		switch msg.String() {
		case "up":
			if m.runCursor > 0 {
				m.runCursor--
			} else {
				m.runCursor = len(m.runMatches) - 1
			}
			return m, nil
		case "down":
			if m.runCursor < len(m.runMatches)-1 {
				m.runCursor++
			} else {
				m.runCursor = 0
			}
			return m, nil
		case "esc":
			m.runDismissedRaw = m.ta.Value()
			m.runMatches = nil
			m.runCursor = 0
			m.syncViewportHeight()
			return m, nil
		case "tab", "enter":
			chosen := m.runMatches[m.runCursor]
			m.recordSlashUsage("/run")
			m.runMatches = nil
			m.runCursor = 0
			m.ta.SetValue("!" + chosen.Cmd)
			m.ta.CursorEnd()
			m.notice = i18n.T("chat_run_prefilled")
			m.syncLayout()
			return m, nil
		}
	}

	// modeInput: handle active slash-command autocomplete popup keys first.
	if len(m.slashMatches) > 0 {
		switch msg.String() {
		case "up":
			if m.slashCursor > 0 {
				m.slashCursor--
			} else {
				m.slashCursor = len(m.slashMatches) - 1
			}
			return m, nil
		case "down":
			if m.slashCursor < len(m.slashMatches)-1 {
				m.slashCursor++
			} else {
				m.slashCursor = 0
			}
			return m, nil
		case "esc":
			m.slashDismissedRaw = m.ta.Value()
			m.slashMatches = nil
			m.slashCursor = 0
			m.syncViewportHeight()
			return m, nil
		case "tab":
			chosen := m.slashMatches[m.slashCursor]
			m.ta.SetValue(chosen.Spec.Name + " ")
			m.ta.CursorEnd()
			m.updateSlashPopup()
			m.syncLayout()
			return m, nil
		case "enter":
			chosen := m.slashMatches[m.slashCursor]
			m.slashMatches = nil
			m.slashCursor = 0
			if chosen.Spec.RequiresArg {
				m.ta.SetValue(chosen.Spec.Name + " ")
				m.ta.CursorEnd()
				m.syncLayout()
				return m, nil
			}
			m.ta.Reset()
			m.histCursor = -1
			m.notice = ""
			m.inputHistory = append(m.inputHistory, chosen.Spec.Name)
			return m.dispatchInput(chosen.Spec.Name)
		}
	}

	// modeInput
	switch msg.String() {
	case "ctrl+c":
		if strings.TrimSpace(m.ta.Value()) != "" {
			m.ta.Reset()
			m.histCursor = -1
			m.updateSlashPopup()
			m.syncLayout()
			return m, nil
		}
		return m, tea.Quit
	case "ctrl+d":
		if strings.TrimSpace(m.ta.Value()) == "" {
			return m, tea.Quit
		}
	case "pgup", "ctrl+u":
		m.vp.HalfViewUp()
		m.followBottom = m.vp.AtBottom()
		m.syncViewportHeight()
		return m, nil
	case "pgdown", "ctrl+f":
		m.vp.HalfViewDown()
		m.followBottom = m.vp.AtBottom()
		if m.followBottom {
			m.hasUnseenOutput = false
		}
		m.syncViewportHeight()
		return m, nil
	case "alt+up":
		m.vp.LineUp(3)
		m.followBottom = m.vp.AtBottom()
		m.syncViewportHeight()
		return m, nil
	case "alt+down":
		m.vp.LineDown(3)
		m.followBottom = m.vp.AtBottom()
		if m.followBottom {
			m.hasUnseenOutput = false
		}
		m.syncViewportHeight()
		return m, nil
	case "ctrl+g":
		m.vp.GotoBottom()
		m.followBottom = true
		m.hasUnseenOutput = false
		m.syncViewportHeight()
		return m, nil
	case "end":
		if strings.TrimSpace(m.ta.Value()) == "" {
			m.vp.GotoBottom()
			m.followBottom = true
			m.hasUnseenOutput = false
			m.syncViewportHeight()
			return m, nil
		}
	case "up":
		if !strings.Contains(m.ta.Value(), "\n") && len(m.inputHistory) > 0 {
			if m.histCursor < 0 {
				m.histCursor = len(m.inputHistory) - 1
			} else if m.histCursor > 0 {
				m.histCursor--
			}
			m.ta.SetValue(m.inputHistory[m.histCursor])
			m.ta.CursorEnd()
			m.updateSlashPopup()
			m.syncLayout()
			return m, nil
		}
	case "down":
		if !strings.Contains(m.ta.Value(), "\n") && m.histCursor >= 0 {
			if m.histCursor < len(m.inputHistory)-1 {
				m.histCursor++
				m.ta.SetValue(m.inputHistory[m.histCursor])
				m.ta.CursorEnd()
			} else {
				m.histCursor = -1
				m.ta.Reset()
			}
			m.updateSlashPopup()
			m.syncLayout()
			return m, nil
		}
	case "enter":
		raw := strings.TrimSpace(m.ta.Value())
		m.ta.Reset()
		m.histCursor = -1
		m.notice = ""
		m.slashMatches = nil
		m.slashCursor = 0
		if raw == "" {
			return m, nil
		}
		m.inputHistory = append(m.inputHistory, raw)
		return m.dispatchInput(raw)
	}

	prevLines := strings.Count(m.ta.Value(), "\n")
	prevPopupCount := len(m.slashMatches) + len(m.runMatches)
	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	m.updateSlashPopup()
	if strings.Count(m.ta.Value(), "\n") != prevLines || (len(m.slashMatches)+len(m.runMatches)) != prevPopupCount {
		m.syncLayout()
	}
	return m, cmd
}

func (m chatModel) dispatchInput(raw string) (tea.Model, tea.Cmd) {
	if strings.HasPrefix(raw, "!") {
		return m.handleBangCommand(raw)
	}
	if strings.HasPrefix(raw, "/") {
		return m.handleSlashCommand(raw)
	}
	return m.startChatTurn(raw)
}

func (m chatModel) handleBangCommand(raw string) (tea.Model, tea.Cmd) {
	gitArgs, err := parseBangGitCommand(raw)
	if err != nil {
		m.followBottom = true
		m.appendEntry(chatEntry{Kind: entryError, Text: "stai: " + err.Error()})
		m.syncLayout()
		return m, nil
	}
	disp := formatGitArgv(gitArgs)
	if reason := dangerousGitReason(gitArgs); reason != "" {
		m.pendingGitArgs = gitArgs
		m.pendingGitDisp = disp
		m.pendingReason = reason
		m.mode = modeConfirmDanger
		m.ta.Blur()
		m.syncLayout()
		return m, nil
	}
	return m.executeGitArgs(gitArgs, disp)
}

func (m chatModel) executeGitArgs(gitArgs []string, disp string) (tea.Model, tea.Cmd) {
	root := m.snap.Root
	started := time.Now()
	if isInteractiveGitCommand(gitArgs) {
		m.mode = modeRunningGit
		m.syncLayout()
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = root
		return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
			snap, _ := git.CollectRepoSnapshot(root)
			return interactiveGitDoneMsg{
				cmdDisplay: disp,
				err:        err,
				snap:       snap,
				finishedAt: time.Now(),
				elapsed:    time.Since(started),
			}
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.reqID++
	reqID := m.reqID
	m.cancelReq = cancel
	m.mode = modeRunningGit
	m.syncLayout()
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		out, code, err := runGitCaptured(ctx, root, gitArgs)
		snap, _ := git.CollectRepoSnapshot(root)
		return gitExecDoneMsg{
			reqID:      reqID,
			cmdDisplay: disp,
			output:     out,
			exitCode:   code,
			err:        err,
			snap:       snap,
			finishedAt: time.Now(),
			elapsed:    time.Since(started),
		}
	})
}
