package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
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
		return m.handleMouse(msg)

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

func (m chatModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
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
