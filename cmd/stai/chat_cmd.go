package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// chatIsTTYFn checks whether stdin and stdout are interactive terminals.
// Overridable in tests.
var chatIsTTYFn = func() bool {
	return isTerminal(os.Stdin.Fd()) && isTerminal(os.Stdout.Fd())
}

// chatWriteClipboardFn writes text to the OS clipboard. Overridable in tests.
var chatWriteClipboardFn = writeClipboard

var effortOptions = []string{"off", "low", "medium", "high"}

// cmdChat implements "stai chat [-model <name>] [-effort <off|low|medium|high>] [repo]":
// a full-screen Bubble Tea TUI grounded in the target git repository.
func cmdChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	modelFlag := fs.String("model", "", "override model for this chat session")
	effortFlag := fs.String("effort", "", "override reasoning effort (off|low|medium|high)")
	fs.Parse(args)

	if fs.NArg() > 1 {
		fmt.Fprintln(os.Stderr, i18n.T("usage_chat"))
		exitFunc(2)
		return
	}
	if strings.TrimSpace(*effortFlag) != "" {
		if _, ok := config.NormalizeReasoningEffort(*effortFlag); !ok {
			fmt.Fprintf(os.Stderr, "stai: "+i18n.T("chat_effort_invalid")+"\n", *effortFlag)
			exitFunc(2)
			return
		}
	}

	repoDir, err := resolveRepoDir(fs.Arg(0))
	fatal(err)

	snap, err := git.CollectRepoSnapshot(repoDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stai: "+i18n.T("chat_not_git_repo")+"\n", repoDir)
		fmt.Fprintln(os.Stderr, i18n.T("usage_try_help"))
		exitFunc(2)
		return
	}
	if !chatIsTTYFn() {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("chat_no_tty"))
		fmt.Fprintln(os.Stderr, i18n.T("usage_try_help"))
		exitFunc(2)
		return
	}

	cfg := loadConfigForDir(snap.Root)
	state := config.LoadChatState()
	activeModel := config.ResolveChatModel(cfg, *modelFlag, os.Getenv("STAI_MODEL"), state.LastModel)
	activeEffort := config.ResolveChatEffort(cfg, *effortFlag, os.Getenv("STAI_REASONING_EFFORT"), state.LastEffort)

	m := newChatModel(cfg, snap, activeModel, activeEffort)
	// Keep mouse cell motion enabled so wheel scrolling and in-viewport
	// left-click drag selection (auto-copy on release) work simultaneously.
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fatal(err)
	}
}

type chatMode int

const (
	modeInput chatMode = iota
	modeStreaming
	modeConfirmDanger
	modeLoadingModels
	modeModelPicker
	modeEffortPicker
	modeSettings
	modeSettingsEdit
	modeRunningGit
)

type streamChunkMsg struct {
	reqID uint64
	delta string
}
type streamDoneMsg struct {
	reqID      uint64
	full       string
	err        error
	finishedAt time.Time
	elapsed    time.Duration
	tokens     int64
}
type gitExecDoneMsg struct {
	reqID      uint64
	cmdDisplay string
	output     string
	exitCode   int
	err        error
	snap       git.RepoSnapshot
	finishedAt time.Time
	elapsed    time.Duration
}
type interactiveGitDoneMsg struct {
	cmdDisplay string
	err        error
	snap       git.RepoSnapshot
	finishedAt time.Time
	elapsed    time.Duration
}
type modelsLoadedMsg struct {
	reqID  uint64
	models []string
	err    error
}

type chatModel struct {
	cfg           config.Config
	snap          git.RepoSnapshot
	activeModel   string
	activeEffort  string
	client        *ai.Client
	history       []ai.ChatTurn
	entries       []chatEntry
	inputHistory  []string
	histCursor    int
	suggestedCmds []string

	mode             chatMode
	width            int
	height           int
	vp               viewport.Model
	followBottom     bool
	hasUnseenOutput  bool
	rawFeedContent   string
	feedGen          uint64
	cachedFeedKey    string
	cachedFeedPrefix string
	sel              textSelection
	ta               textarea.Model
	spin             spinner.Model
	streamBuf        *strings.Builder
	streamStart      time.Time
	streamCh         chan tea.Msg
	cancelReq        context.CancelFunc
	reqID            uint64

	// Slash-command & `/run ` autocomplete popup + frequency counts
	cmdCounts         map[string]int
	slashMatches      []slashSuggestion
	slashCursor       int
	slashDismissedRaw string
	runMatches        []runSuggestion
	runCursor         int
	runDismissedRaw   string

	// Danger confirmation state
	pendingGitArgs []string
	pendingGitDisp string
	pendingReason  string

	// Model picker state
	modelList   []string
	modelCursor int

	// Effort picker state
	effortCursor          int
	effortFromModelPicker bool

	// Settings panel state
	settings      []chatSettingItem
	settingCursor int
	settingInput  textinput.Model
	settingErr    string

	// One-line transient status message
	notice string
}

var (
	styleStatusBar = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"})
	styleStatusModel = lipgloss.NewStyle().
				Foreground(lipgloss.AdaptiveColor{Light: "#DB2777", Dark: "#F472B6"}).
				Bold(true)
	styleMuted = lipgloss.NewStyle().
			Foreground(lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"})
	styleDangerBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("196")).
			Foreground(lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#FCA5A5"}).
			Padding(0, 1)
	stylePanelBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.AdaptiveColor{Light: "#6366F1", Dark: "#818CF8"}).
			Padding(0, 1)
	styleUserLabel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"})
	styleAILabel   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#A78BFA"})
	styleGitLabel  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FBBF24"})
	styleErrText   = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"})
	styleSelected  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("62"))
)

func newChatAIClient(cfg config.Config, activeModel, activeEffort string) *ai.Client {
	client := newAIClient(cfg)
	if activeModel != "" {
		client.SetModel(activeModel)
	}
	if cfg.Chat.Temperature != nil {
		client.Temperature = *cfg.Chat.Temperature
	}
	client.SetReasoningEffort(activeEffort)
	return client
}

func newChatModel(cfg config.Config, snap git.RepoSnapshot, activeModel, activeEffort string) chatModel {
	if norm, ok := config.NormalizeReasoningEffort(activeEffort); ok {
		activeEffort = norm
	} else {
		activeEffort = "off"
	}

	ta := textarea.New()
	ta.Placeholder = i18n.T("chat_placeholder")
	ta.Focus()
	ta.SetPromptFunc(2, func(lineIdx int) string {
		if lineIdx == 0 {
			return stylePromptGlyph.Render("❯ ")
		}
		return "  "
	})
	ta.CharLimit = 8000
	ta.SetWidth(94)
	ta.SetHeight(2)
	ta.ShowLineNumbers = false
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.BlurredStyle.CursorLine = lipgloss.NewStyle()
	ta.KeyMap.InsertNewline.SetKeys("alt+enter", "ctrl+j")

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#C084FC"})

	ti := textinput.New()
	ti.CharLimit = 512
	ti.Width = 56

	vp := viewport.New(100, 22)
	vp.MouseWheelEnabled = true
	vp.MouseWheelDelta = 3

	loadedCounts := config.LoadChatState().CommandCounts
	cmdCounts := make(map[string]int, len(loadedCounts))
	for k, v := range loadedCounts {
		cmdCounts[k] = v
	}

	m := chatModel{
		cfg:          cfg,
		snap:         snap,
		activeModel:  activeModel,
		activeEffort: activeEffort,
		client:       newChatAIClient(cfg, activeModel, activeEffort),
		histCursor:   -1,
		mode:         modeInput,
		width:        100,
		height:       30,
		vp:           vp,
		followBottom: true,
		ta:           ta,
		spin:         sp,
		streamBuf:    &strings.Builder{},
		cmdCounts:    cmdCounts,
		settings:     chatSettingItems(),
		settingInput: ti,
	}
	m.syncLayout()
	return m
}

func (m chatModel) Init() tea.Cmd {
	return textarea.Blink
}

func (m *chatModel) appendEntry(e chatEntry) {
	m.entries = append(m.entries, e)
	m.feedGen++
	if !m.followBottom {
		m.hasUnseenOutput = true
	}
	m.refreshViewport()
}

func (m *chatModel) refreshViewport() {
	streaming := m.mode == modeStreaming
	cacheKey := fmt.Sprintf("%d|%d|%s|%s|%s|%s|%d|%v",
		m.feedGen, m.width, m.cfg.Global.Lang, m.activeModel, m.activeEffort, m.snap.Badge(), len(m.entries), streaming)
	if m.cachedFeedKey != cacheKey {
		m.cachedFeedPrefix = renderChatStaticFeed(m.snap, m.activeModel, m.activeEffort, m.entries, streaming, m.width)
		m.cachedFeedKey = cacheKey
	}
	if streaming {
		streamText := ""
		if m.streamBuf != nil {
			streamText = m.streamBuf.String()
		}
		w := m.width
		if w < 28 {
			w = 28
		}
		m.rawFeedContent = m.cachedFeedPrefix + "\n\n" + renderStreamingEntry(m.activeModel, m.activeEffort, streamText, m.streamStart, m.spin.View(), w) + "\n"
	} else {
		m.rawFeedContent = m.cachedFeedPrefix + "\n"
	}
	m.applyViewportContent()
	if m.followBottom {
		m.vp.GotoBottom()
		m.hasUnseenOutput = false
	}
}

func (m *chatModel) applyViewportContent() {
	if m.sel.active && !m.sel.isEmpty() {
		m.vp.SetContent(applySelectionHighlight(m.rawFeedContent, m.sel))
	} else {
		m.vp.SetContent(m.rawFeedContent)
	}
}

func (m *chatModel) syncLayout() {
	if m.width < 28 {
		m.width = 28
	}
	if m.height < 10 {
		m.height = 10
	}
	taWidth := m.width - 4
	if taWidth < 20 {
		taWidth = 20
	}
	m.ta.SetWidth(taWidth)
	lines := strings.Count(m.ta.Value(), "\n") + 1
	m.ta.SetHeight(clampInt(lines, 2, 4))

	siWidth := m.width - 10
	if siWidth < 20 {
		siWidth = 20
	}
	m.settingInput.Width = siWidth

	footerH := lipgloss.Height(m.renderFooter())
	vpH := m.height - footerH
	if vpH < 3 {
		vpH = 3
	}
	m.vp.Width = m.width
	m.vp.Height = vpH
	m.refreshViewport()
}

// syncViewportHeight keeps vp.Height + footer height == terminal height when
// overlays or hints appear/disappear, without resetting scroll offset.
func (m *chatModel) syncViewportHeight() {
	footerH := lipgloss.Height(m.renderFooter())
	vpH := m.height - footerH
	if vpH < 3 {
		vpH = 3
	}
	m.vp.Height = vpH
}

func (m *chatModel) updateSlashPopup() {
	raw := m.ta.Value()
	if m.mode != modeInput {
		m.slashMatches = nil
		m.slashCursor = 0
		m.slashDismissedRaw = ""
		m.runMatches = nil
		m.runCursor = 0
		m.runDismissedRaw = ""
		return
	}

	// 1. Slash command name autocomplete (`/`, `/mo`, `/qu`, ...)
	if shouldShowSlashPopup(raw) {
		m.runMatches = nil
		m.runCursor = 0
		m.runDismissedRaw = ""
		if m.slashDismissedRaw != "" && m.slashDismissedRaw == raw {
			m.slashMatches = nil
			return
		}
		m.slashDismissedRaw = ""
		m.slashMatches = filterSlashCommands(raw, m.cmdCounts)
		if m.slashCursor >= len(m.slashMatches) {
			m.slashCursor = 0
		}
		return
	}
	m.slashMatches = nil
	m.slashCursor = 0
	m.slashDismissedRaw = ""

	// 2. `/run ` numbered command picker
	if _, ok := parseRunPickerQuery(raw); ok && len(m.suggestedCmds) > 0 {
		if m.runDismissedRaw != "" && m.runDismissedRaw == raw {
			m.runMatches = nil
			return
		}
		m.runDismissedRaw = ""
		m.runMatches = filterRunCommands(raw, m.suggestedCmds)
		if m.runCursor >= len(m.runMatches) {
			m.runCursor = 0
		}
		return
	}
	m.runMatches = nil
	m.runCursor = 0
	m.runDismissedRaw = ""
}

func (m *chatModel) recordSlashUsage(rawCmd string) {
	canon := canonicalSlashCommand(rawCmd)
	if canon == "" {
		return
	}
	if m.cmdCounts == nil {
		m.cmdCounts = make(map[string]int)
	}
	m.cmdCounts[canon]++
	st := config.LoadChatState()
	if st.CommandCounts == nil {
		st.CommandCounts = make(map[string]int)
	}
	st.CommandCounts[canon] = m.cmdCounts[canon]
	if err := config.SaveChatState(st); err != nil {
		logf("chat command count save failed: %v", err)
	}
}

func (m chatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.syncLayout()
		return m, nil

	case tea.MouseMsg:
		if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
			var cmd tea.Cmd
			m.vp, cmd = m.vp.Update(msg)
			m.followBottom = m.vp.AtBottom()
			if m.followBottom {
				m.hasUnseenOutput = false
			}
			if m.sel.dragging {
				m.sel.endRow = m.vp.YOffset + clampInt(msg.Y, 0, maxInt(0, m.vp.Height-1))
				m.sel.endCol = maxInt(0, msg.X)
				m.applyViewportContent()
			}
			m.syncViewportHeight()
			return m, cmd
		}
		// Left button press inside viewport starts drag selection; clicking
		// outside clears any existing highlight.
		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			if msg.Y >= 0 && msg.Y < m.vp.Height {
				row := m.vp.YOffset + msg.Y
				col := maxInt(0, msg.X)
				m.sel = textSelection{
					active:   true,
					dragging: true,
					startRow: row,
					startCol: col,
					endRow:   row,
					endCol:   col,
				}
				m.applyViewportContent()
			} else if m.sel.active {
				m.sel = textSelection{}
				m.applyViewportContent()
			}
			return m, nil
		}
		// Drag motion updates live highlight (with edge auto-scroll).
		if msg.Action == tea.MouseActionMotion && m.sel.dragging {
			if msg.Y <= 0 && m.vp.YOffset > 0 {
				m.vp.LineUp(1)
				m.followBottom = m.vp.AtBottom()
			} else if msg.Y >= m.vp.Height-1 && !m.vp.AtBottom() {
				m.vp.LineDown(1)
				m.followBottom = m.vp.AtBottom()
			}
			m.sel.endRow = m.vp.YOffset + clampInt(msg.Y, 0, maxInt(0, m.vp.Height-1))
			m.sel.endCol = maxInt(0, msg.X)
			m.applyViewportContent()
			return m, nil
		}
		// Release copies selected plain text to clipboard automatically.
		if msg.Action == tea.MouseActionRelease && m.sel.dragging {
			m.sel.dragging = false
			m.sel.endRow = m.vp.YOffset + clampInt(msg.Y, 0, maxInt(0, m.vp.Height-1))
			m.sel.endCol = maxInt(0, msg.X)
			if m.sel.isEmpty() {
				m.sel = textSelection{}
				m.applyViewportContent()
				return m, nil
			}
			selected := extractSelectionText(m.rawFeedContent, m.sel)
			if selected != "" {
				if cerr := chatWriteClipboardFn(selected); cerr != nil {
					m.notice = i18n.T("clipboard_failed", cerr)
				} else {
					m.notice = i18n.T("chat_sel_copied", len([]rune(selected)))
				}
			}
			m.applyViewportContent()
			m.syncViewportHeight()
			return m, nil
		}
		return m, nil

	case spinner.TickMsg:
		if m.mode == modeStreaming || m.mode == modeLoadingModels || m.mode == modeRunningGit {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			if m.mode == modeStreaming {
				m.refreshViewport()
			}
			return m, cmd
		}
		return m, nil

	case streamChunkMsg:
		if m.mode != modeStreaming || msg.reqID != m.reqID {
			return m, nil
		}
		if m.streamBuf == nil {
			m.streamBuf = &strings.Builder{}
		}
		m.streamBuf.WriteString(msg.delta)
		if !m.followBottom {
			m.hasUnseenOutput = true
		}
		m.refreshViewport()
		return m, waitForStreamMsg(m.streamCh)

	case streamDoneMsg:
		if msg.reqID != m.reqID {
			return m, nil
		}
		if m.cancelReq != nil {
			m.cancelReq()
			m.cancelReq = nil
		}
		m.streamCh = nil
		m.mode = modeInput
		focusCmd := m.ta.Focus()
		if msg.err != nil {
			partial := ""
			if m.streamBuf != nil {
				partial = strings.TrimSpace(m.streamBuf.String())
			}
			m.streamBuf = &strings.Builder{}
			if errors.Is(msg.err, context.Canceled) {
				if partial != "" {
					m.appendEntry(chatEntry{
						Kind:      entryAssistant,
						Text:      partial,
						Model:     m.activeModel,
						Effort:    m.activeEffort,
						Cancelled: true,
						Timestamp: msg.finishedAt,
						Duration:  msg.elapsed,
					})
				} else {
					m.appendEntry(chatEntry{Kind: entrySystem, Text: i18n.T("chat_cancelled")})
				}
				m.syncLayout()
				return m, focusCmd
			}
			errText := "stai: " + msg.err.Error()
			if m.activeEffort != "off" && strings.Contains(msg.err.Error(), "400") {
				errText += "\n" + i18n.T("chat_effort_400_hint")
			}
			m.appendEntry(chatEntry{Kind: entryError, Text: errText})
			m.syncLayout()
			return m, focusCmd
		}
		reply := strings.TrimSpace(msg.full)
		if reply == "" && m.streamBuf != nil {
			reply = strings.TrimSpace(m.streamBuf.String())
		}
		m.streamBuf = &strings.Builder{}
		m.appendHistory(ai.ChatTurn{Role: "assistant", Content: reply})
		m.suggestedCmds = ai.ExtractGitCommands(reply)
		m.appendEntry(chatEntry{
			Kind:          entryAssistant,
			Text:          reply,
			Model:         m.activeModel,
			Effort:        m.activeEffort,
			Timestamp:     msg.finishedAt,
			Duration:      msg.elapsed,
			Tokens:        msg.tokens,
			SuggestedCmds: append([]string(nil), m.suggestedCmds...),
		})
		m.syncLayout()
		return m, focusCmd

	case gitExecDoneMsg:
		if msg.reqID != m.reqID {
			return m, nil
		}
		if m.cancelReq != nil {
			m.cancelReq()
			m.cancelReq = nil
		}
		m.mode = modeInput
		focusCmd := m.ta.Focus()
		if msg.snap.Root != "" {
			m.snap = msg.snap
		}
		text := strings.TrimRight(msg.output, "\n")
		if msg.err != nil {
			if text != "" {
				text += "\n"
			}
			text += "error: " + msg.err.Error()
		}
		// Feed redacted, truncated execution output back into chat history so the model stays in sync.
		ctxMsg := formatBangOutputForLLM(msg.cmdDisplay, msg.output, msg.exitCode, m.cfg.Security.RedactSecrets, m.cfg.Security.AllowPatterns)
		m.appendHistory(ai.ChatTurn{
			Role:    "user",
			Content: ai.WrapChatUserContext("command_output", "User executed a local git command:", ctxMsg),
		})
		m.followBottom = true
		m.appendEntry(chatEntry{
			Kind:       entryGit,
			CmdDisplay: msg.cmdDisplay,
			Text:       text,
			ExitCode:   msg.exitCode,
			Timestamp:  msg.finishedAt,
			Duration:   msg.elapsed,
		})
		m.syncLayout()
		return m, focusCmd

	case interactiveGitDoneMsg:
		m.mode = modeInput
		focusCmd := m.ta.Focus()
		if msg.snap.Root != "" {
			m.snap = msg.snap
		}
		exitCode := 0
		errText := ""
		if msg.err != nil {
			exitCode = 1
			var ee *exec.ExitError
			if errors.As(msg.err, &ee) {
				exitCode = ee.ExitCode()
			}
			errText = msg.err.Error()
		}
		m.appendHistory(ai.ChatTurn{
			Role:    "user",
			Content: ai.WrapChatUserContext("command_output", "User executed an interactive git command:", fmt.Sprintf("Command: %s\nExit code: %d", msg.cmdDisplay, exitCode)),
		})
		m.followBottom = true
		m.appendEntry(chatEntry{
			Kind:        entryGit,
			CmdDisplay:  msg.cmdDisplay,
			Text:        errText,
			ExitCode:    exitCode,
			Interactive: true,
			Timestamp:   msg.finishedAt,
			Duration:    msg.elapsed,
		})
		m.syncLayout()
		return m, focusCmd

	case modelsLoadedMsg:
		if msg.reqID != m.reqID {
			return m, nil
		}
		if m.cancelReq != nil {
			m.cancelReq()
			m.cancelReq = nil
		}
		if msg.err != nil || len(msg.models) == 0 {
			m.mode = modeInput
			focusCmd := m.ta.Focus()
			errMsg := msg.err
			if errMsg == nil {
				errMsg = errors.New("empty model list")
			}
			m.appendEntry(chatEntry{Kind: entryError, Text: i18n.T("chat_model_fetch_failed", errMsg)})
			m.syncLayout()
			return m, focusCmd
		}
		m.modelList = msg.models
		m.modelCursor = 0
		for i, name := range m.modelList {
			if name == m.activeModel {
				m.modelCursor = i
				break
			}
		}
		m.mode = modeModelPicker
		m.syncLayout()
		return m, nil

	case tea.KeyMsg:
		if m.sel.active && !m.sel.dragging {
			m.sel = textSelection{}
			m.applyViewportContent()
		}
		return m.handleKey(msg)
	}

	if m.mode == modeInput {
		var cmd tea.Cmd
		m.ta, cmd = m.ta.Update(msg)
		return m, cmd
	}
	if m.mode == modeSettingsEdit {
		var cmd tea.Cmd
		m.settingInput, cmd = m.settingInput.Update(msg)
		return m, cmd
	}
	return m, nil
}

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

func (m chatModel) handleSlashCommand(raw string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(raw)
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

func (m chatModel) startChatTurn(userText string) (tea.Model, tea.Cmd) {
	now := time.Now()
	m.appendHistory(ai.ChatTurn{Role: "user", Content: userText})
	m.followBottom = true
	m.hasUnseenOutput = false
	m.entries = append(m.entries, chatEntry{Kind: entryUser, Text: userText, Timestamp: now})
	m.feedGen++
	m.mode = modeStreaming
	m.streamStart = now
	m.streamBuf = &strings.Builder{}
	m.ta.Blur()

	ch := make(chan tea.Msg, 64)
	m.streamCh = ch
	m.reqID++
	reqID := m.reqID
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(m.cfg.Provider.TimeoutSec)*time.Second)
	m.cancelReq = cancel

	lang, _ := i18n.Normalize(m.cfg.Global.Lang)
	en := lang == "en"
	sysPrompt := ai.ChatSystemPrompt(m.snap.FormatForPrompt(8000), en)
	histSnap := append([]ai.ChatTurn(nil), m.history...)
	client := m.client
	tokensBefore := client.Usage().TotalTokens

	go func() {
		full, err := client.ChatConversation(ctx, sysPrompt, histSnap, func(delta string) {
			select {
			case ch <- streamChunkMsg{reqID: reqID, delta: delta}:
			case <-ctx.Done():
			}
		})
		tokDelta := client.Usage().TotalTokens - tokensBefore
		if tokDelta < 0 {
			tokDelta = 0
		}
		ch <- streamDoneMsg{
			reqID:      reqID,
			full:       full,
			err:        err,
			finishedAt: time.Now(),
			elapsed:    time.Since(now),
			tokens:     tokDelta,
		}
	}()

	m.syncLayout()
	return m, tea.Batch(m.spin.Tick, waitForStreamMsg(ch))
}

func waitForStreamMsg(ch <-chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return streamDoneMsg{}
		}
		return msg
	}
}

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
		if m.mode == modeSettingsEdit {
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
