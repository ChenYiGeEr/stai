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

// cmdChat implements "stai chat [-model <name>] [repo]": an interactive
// Bubble Tea inline TUI grounded in the target git repository.
func cmdChat(args []string) {
	fs := flag.NewFlagSet("chat", flag.ExitOnError)
	modelFlag := fs.String("model", "", "override model for this chat session")
	fs.Parse(args)

	if fs.NArg() > 1 {
		fmt.Fprintln(os.Stderr, i18n.T("usage_chat"))
		exitFunc(2)
		return
	}
	repoDir, err := resolveRepoDir(fs.Arg(0))
	fatal(err)

	snap, err := git.CollectRepoSnapshot(repoDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stai: "+i18n.T("chat_not_git_repo")+"\n", repoDir)
		exitFunc(2)
		return
	}
	if !chatIsTTYFn() {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("chat_no_tty"))
		exitFunc(2)
		return
	}

	cfg := loadConfigForDir(snap.Root)
	state := config.LoadChatState()
	activeModel := config.ResolveChatModel(cfg, *modelFlag, os.Getenv("STAI_MODEL"), state.LastModel)

	m := newChatModel(cfg, snap, activeModel)
	p := tea.NewProgram(m)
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
	modeSettings
	modeSettingsEdit
	modeRunningGit
)

type streamChunkMsg struct {
	reqID uint64
	delta string
}
type streamDoneMsg struct {
	reqID uint64
	full  string
	err   error
}
type gitExecDoneMsg struct {
	reqID      uint64
	cmdDisplay string
	output     string
	exitCode   int
	err        error
	snap       git.RepoSnapshot
}
type interactiveGitDoneMsg struct {
	cmdDisplay string
	err        error
	snap       git.RepoSnapshot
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
	client        *ai.Client
	history       []ai.ChatTurn
	inputHistory  []string
	histCursor    int
	suggestedCmds []string

	mode      chatMode
	width     int
	ta        textarea.Model
	spin      spinner.Model
	streamBuf *strings.Builder
	streamCh  chan tea.Msg
	cancelReq context.CancelFunc
	reqID     uint64

	// Danger confirmation state
	pendingGitArgs []string
	pendingGitDisp string
	pendingReason  string

	// Model picker state
	modelList   []string
	modelCursor int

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
			Foreground(lipgloss.Color("86"))
	styleStatusModel = lipgloss.NewStyle().
				Foreground(lipgloss.Color("212")).
				Bold(true)
	styleMuted = lipgloss.NewStyle().
			Foreground(lipgloss.Color("244"))
	styleInputBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("63")).
			Padding(0, 1)
	styleDangerBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("196")).
			Foreground(lipgloss.Color("203")).
			Padding(0, 1)
	stylePanelBox = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("81")).
			Padding(0, 1)
	styleUserLabel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("75"))
	styleAILabel   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42"))
	styleGitLabel  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	styleErrText   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	styleSelected  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("62"))
)

func newChatAIClient(cfg config.Config, activeModel string) *ai.Client {
	client := newAIClient(cfg)
	if activeModel != "" {
		client.SetModel(activeModel)
	}
	if cfg.Chat.Temperature != nil {
		client.Temperature = *cfg.Chat.Temperature
	}
	return client
}

func newChatModel(cfg config.Config, snap git.RepoSnapshot, activeModel string) chatModel {
	ta := textarea.New()
	ta.Placeholder = i18n.T("chat_placeholder")
	ta.Focus()
	ta.Prompt = "┃ "
	ta.CharLimit = 8000
	ta.SetWidth(76)
	ta.SetHeight(2)
	ta.ShowLineNumbers = false
	ta.KeyMap.InsertNewline.SetKeys("alt+enter", "ctrl+j")

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("205"))

	ti := textinput.New()
	ti.CharLimit = 512
	ti.Width = 56

	return chatModel{
		cfg:          cfg,
		snap:         snap,
		activeModel:  activeModel,
		client:       newChatAIClient(cfg, activeModel),
		histCursor:   -1,
		mode:         modeInput,
		width:        80,
		ta:           ta,
		spin:         sp,
		streamBuf:    &strings.Builder{},
		settings:     chatSettingItems(),
		settingInput: ti,
	}
}

func (m chatModel) Init() tea.Cmd {
	welcome := styleMuted.Render(i18n.T("chat_welcome", m.snap.Name, m.snap.Badge(), m.activeModel))
	return tea.Batch(textarea.Blink, tea.Println(welcome))
}

func (m chatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		boxWidth := msg.Width - 6
		if boxWidth < 30 {
			boxWidth = 30
		}
		m.ta.SetWidth(boxWidth)
		m.settingInput.Width = boxWidth - 4
		return m, nil

	case spinner.TickMsg:
		if m.mode == modeStreaming || m.mode == modeLoadingModels || m.mode == modeRunningGit {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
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
		m.ta.Focus()
		if msg.err != nil {
			partial := ""
			if m.streamBuf != nil {
				partial = strings.TrimSpace(m.streamBuf.String())
			}
			m.streamBuf = &strings.Builder{}
			if errors.Is(msg.err, context.Canceled) {
				if partial != "" {
					return m, tea.Println(styleAILabel.Render("stai") + "\n" + partial + "\n" + styleMuted.Render(i18n.T("chat_cancelled")))
				}
				return m, tea.Println(styleMuted.Render(i18n.T("chat_cancelled")))
			}
			return m, tea.Println(styleErrText.Render("stai: " + msg.err.Error()))
		}
		reply := strings.TrimSpace(msg.full)
		if reply == "" && m.streamBuf != nil {
			reply = strings.TrimSpace(m.streamBuf.String())
		}
		m.streamBuf = &strings.Builder{}
		m.appendHistory(ai.ChatTurn{Role: "assistant", Content: reply})
		m.suggestedCmds = ai.ExtractGitCommands(reply)
		block := styleAILabel.Render("stai") + " " + styleMuted.Render("("+m.activeModel+")") + "\n" + reply + "\n"
		return m, tea.Println(block)

	case gitExecDoneMsg:
		if msg.reqID != m.reqID {
			return m, nil
		}
		if m.cancelReq != nil {
			m.cancelReq()
			m.cancelReq = nil
		}
		m.mode = modeInput
		m.ta.Focus()
		if msg.snap.Root != "" {
			m.snap = msg.snap
		}
		var outBlock strings.Builder
		outBlock.WriteString(styleGitLabel.Render("$ "+msg.cmdDisplay) + "\n")
		if trimmed := strings.TrimRight(msg.output, "\n"); trimmed != "" {
			outBlock.WriteString(trimmed + "\n")
		}
		if msg.err != nil {
			outBlock.WriteString(styleErrText.Render("error: "+msg.err.Error()) + "\n")
		} else if msg.exitCode != 0 {
			outBlock.WriteString(styleErrText.Render(fmt.Sprintf("(exit %d)", msg.exitCode)) + "\n")
		}
		// Feed redacted, truncated execution output back into chat history so the model stays in sync.
		ctxMsg := formatBangOutputForLLM(msg.cmdDisplay, msg.output, msg.exitCode, m.cfg.Security.RedactSecrets, m.cfg.Security.AllowPatterns)
		m.appendHistory(ai.ChatTurn{
			Role:    "user",
			Content: ai.WrapChatUserContext("command_output", "User executed a local git command:", ctxMsg),
		})
		return m, tea.Println(outBlock.String())

	case interactiveGitDoneMsg:
		m.mode = modeInput
		m.ta.Focus()
		if msg.snap.Root != "" {
			m.snap = msg.snap
		}
		exitCode := 0
		statusLine := styleGitLabel.Render("$ "+msg.cmdDisplay) + " " + styleMuted.Render("(interactive done)")
		if msg.err != nil {
			exitCode = 1
			var ee *exec.ExitError
			if errors.As(msg.err, &ee) {
				exitCode = ee.ExitCode()
			}
			statusLine = styleGitLabel.Render("$ "+msg.cmdDisplay) + " " + styleErrText.Render(fmt.Sprintf("(exit %d: %v)", exitCode, msg.err))
		}
		m.appendHistory(ai.ChatTurn{
			Role:    "user",
			Content: ai.WrapChatUserContext("command_output", "User executed an interactive git command:", fmt.Sprintf("Command: %s\nExit code: %d", msg.cmdDisplay, exitCode)),
		})
		return m, tea.Println(statusLine)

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
			m.ta.Focus()
			errMsg := msg.err
			if errMsg == nil {
				errMsg = errors.New("empty model list")
			}
			return m, tea.Println(styleErrText.Render(i18n.T("chat_model_fetch_failed", errMsg)))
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
		return m, nil

	case tea.KeyMsg:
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
		if msg.String() == "ctrl+c" || msg.String() == "esc" {
			if m.cancelReq != nil {
				m.cancelReq()
			}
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
			m.ta.Focus()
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
			m.ta.Focus()
			return m, tea.Println(styleMuted.Render(i18n.T("chat_danger_aborted")))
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
			m.ta.Focus()
		case "enter":
			chosen := m.modelList[m.modelCursor]
			m.mode = modeInput
			m.ta.Focus()
			return m.switchModel(chosen)
		}
		return m, nil

	case modeSettings:
		switch msg.String() {
		case "up", "k":
			if m.settingCursor > 0 {
				m.settingCursor--
			}
		case "down", "j":
			if m.settingCursor < len(m.settings)-1 {
				m.settingCursor++
			}
		case "esc", "ctrl+c", "q":
			m.mode = modeInput
			m.settingErr = ""
			m.ta.Focus()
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
			m.settingInput.Focus()
			m.mode = modeSettingsEdit
			return m, textinput.Blink
		}
		return m, nil

	case modeSettingsEdit:
		switch msg.String() {
		case "esc", "ctrl+c":
			m.mode = modeSettings
			m.settingErr = ""
			return m, nil
		case "enter":
			item := m.settings[m.settingCursor]
			return m.saveSetting(item, m.settingInput.Value())
		}
		var cmd tea.Cmd
		m.settingInput, cmd = m.settingInput.Update(msg)
		return m, cmd
	}

	// modeInput
	switch msg.String() {
	case "ctrl+c":
		if strings.TrimSpace(m.ta.Value()) != "" {
			m.ta.Reset()
			m.histCursor = -1
			return m, nil
		}
		return m, tea.Quit
	case "ctrl+d":
		if strings.TrimSpace(m.ta.Value()) == "" {
			return m, tea.Quit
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
			return m, nil
		}
	case "enter":
		raw := strings.TrimSpace(m.ta.Value())
		m.ta.Reset()
		m.histCursor = -1
		m.notice = ""
		if raw == "" {
			return m, nil
		}
		m.inputHistory = append(m.inputHistory, raw)
		return m.dispatchInput(raw)
	}

	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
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
		return m, tea.Println(styleErrText.Render("stai: " + err.Error()))
	}
	disp := formatGitArgv(gitArgs)
	if reason := dangerousGitReason(gitArgs); reason != "" {
		m.pendingGitArgs = gitArgs
		m.pendingGitDisp = disp
		m.pendingReason = reason
		m.mode = modeConfirmDanger
		m.ta.Blur()
		return m, nil
	}
	return m.executeGitArgs(gitArgs, disp)
}

func (m chatModel) executeGitArgs(gitArgs []string, disp string) (tea.Model, tea.Cmd) {
	root := m.snap.Root
	if isInteractiveGitCommand(gitArgs) {
		m.mode = modeRunningGit
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = root
		return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
			snap, _ := git.CollectRepoSnapshot(root)
			return interactiveGitDoneMsg{cmdDisplay: disp, err: err, snap: snap}
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	m.reqID++
	reqID := m.reqID
	m.cancelReq = cancel
	m.mode = modeRunningGit
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		out, code, err := runGitCaptured(ctx, root, gitArgs)
		snap, _ := git.CollectRepoSnapshot(root)
		return gitExecDoneMsg{reqID: reqID, cmdDisplay: disp, output: out, exitCode: code, err: err, snap: snap}
	})
}

func (m chatModel) handleSlashCommand(raw string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(raw)
	cmd := strings.ToLower(fields[0])
	arg := ""
	if len(fields) > 1 {
		arg = strings.TrimSpace(raw[len(fields[0]):])
	}

	switch cmd {
	case "/exit", "/quit", "/q":
		return m, tea.Quit

	case "/help", "/?":
		return m, tea.Println(styleMuted.Render(i18n.T("chat_help_text")))

	case "/clear", "/reset":
		m.history = nil
		m.suggestedCmds = nil
		return m, tea.Println(styleMuted.Render(i18n.T("chat_cleared")))

	case "/refresh", "/reload":
		if snap, err := git.CollectRepoSnapshot(m.snap.Root); err == nil {
			m.snap = snap
			return m, tea.Println(styleMuted.Render(i18n.T("chat_refreshed", m.snap.Badge())))
		} else {
			return m, tea.Println(styleErrText.Render("stai: " + err.Error()))
		}

	case "/diff", "/changes":
		diff, err := diffOrFallback(m.cfg.Global.IgnorePatterns,
			func() ([]byte, error) {
				return git.WorkingTreeDiffDirExclude(m.snap.Root, m.cfg.Global.IgnorePatterns)
			},
			func() ([]byte, error) { return git.WorkingTreeDiffDir(m.snap.Root) },
		)
		if err != nil {
			return m, tea.Println(styleErrText.Render("stai: " + err.Error()))
		}
		if len(bytes.TrimSpace(diff)) == 0 {
			return m, tea.Println(styleMuted.Render(i18n.T("chat_diff_empty")))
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
		return m, tea.Println(styleMuted.Render(i18n.T("chat_diff_injected", len(text))))

	case "/show":
		rev := strings.TrimSpace(arg)
		if rev == "" {
			return m, tea.Println(styleMuted.Render(i18n.T("chat_show_usage")))
		}
		if strings.HasPrefix(rev, "-") {
			return m, tea.Println(styleErrText.Render("stai: invalid revision: must not start with '-'"))
		}
		out, err := git.ShowCommitDir(m.snap.Root, rev, m.cfg.Global.IgnorePatterns)
		if err != nil {
			return m, tea.Println(styleErrText.Render("stai: " + err.Error()))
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
		return m, tea.Println(styleMuted.Render(i18n.T("chat_show_injected", rev, len(text))))

	case "/run", "/exec", "/execute":
		if len(m.suggestedCmds) == 0 {
			return m, tea.Println(styleMuted.Render(i18n.T("chat_no_suggested_cmd")))
		}
		idx := len(m.suggestedCmds) - 1
		if arg != "" {
			n, err := strconv.Atoi(arg)
			if err != nil || n < 1 || n > len(m.suggestedCmds) {
				return m, tea.Println(styleErrText.Render(fmt.Sprintf("stai: invalid command index %q (1..%d)", arg, len(m.suggestedCmds))))
			}
			idx = n - 1
		}
		m.ta.SetValue("!" + m.suggestedCmds[idx])
		m.ta.CursorEnd()
		m.notice = i18n.T("chat_run_prefilled")
		return m, nil

	case "/model":
		if strings.EqualFold(arg, "reset") {
			_ = config.SaveChatState(config.ChatState{LastModel: ""})
			m.activeModel = config.ResolveChatModel(m.cfg, "", os.Getenv("STAI_MODEL"), "")
			m.client = newChatAIClient(m.cfg, m.activeModel)
			return m, tea.Println(styleMuted.Render(i18n.T("chat_model_reset", m.activeModel)))
		}
		if arg != "" {
			return m.switchModel(arg)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		m.reqID++
		reqID := m.reqID
		m.cancelReq = cancel
		m.mode = modeLoadingModels
		client := m.client
		return m, tea.Batch(m.spin.Tick, func() tea.Msg {
			defer cancel()
			models, err := client.ListModels(ctx)
			return modelsLoadedMsg{reqID: reqID, models: models, err: err}
		})

	case "/settings", "/config":
		m.mode = modeSettings
		m.settingErr = ""
		m.ta.Blur()
		return m, nil

	default:
		return m, tea.Println(styleErrText.Render(i18n.T("chat_unknown_slash", cmd)))
	}
}

func (m chatModel) switchModel(modelName string) (tea.Model, tea.Cmd) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return m, nil
	}
	m.activeModel = modelName
	m.client = newChatAIClient(m.cfg, m.activeModel)
	if err := config.SaveChatState(config.ChatState{LastModel: modelName}); err != nil {
		logf("chat state save failed: %v", err)
	}
	return m, tea.Println(styleMuted.Render(i18n.T("chat_model_switched", modelName)))
}

func (m chatModel) saveSetting(item chatSettingItem, rawVal string) (tea.Model, tea.Cmd) {
	tomlLit, disp, err := formatSettingTOML(item, rawVal)
	if err != nil {
		m.settingErr = err.Error()
		return m, nil
	}
	if err := config.UpdateGlobalKey(item.Section, item.Key, tomlLit); err != nil {
		m.settingErr = err.Error()
		return m, nil
	}
	if reloaded, lerr := config.LoadForDir(m.snap.Root); lerr == nil {
		m.cfg = reloaded
		setLangFromConfig(m.cfg)
		m.ta.Placeholder = i18n.T("chat_placeholder")
		// Keep activeModel unless the user changed provider.model/chat.model and no chat-state override exists.
		m.client = newChatAIClient(m.cfg, m.activeModel)
	}
	m.settingErr = ""
	m.mode = modeSettings
	return m, tea.Println(styleMuted.Render(i18n.T("chat_settings_saved", item.Section, item.Key, disp)))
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
	m.appendHistory(ai.ChatTurn{Role: "user", Content: userText})
	m.mode = modeStreaming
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

	go func() {
		full, err := client.ChatConversation(ctx, sysPrompt, histSnap, func(delta string) {
			select {
			case ch <- streamChunkMsg{reqID: reqID, delta: delta}:
			case <-ctx.Done():
			}
		})
		ch <- streamDoneMsg{reqID: reqID, full: full, err: err}
	}()

	userEcho := styleUserLabel.Render("you") + " " + userText
	return m, tea.Batch(tea.Println(userEcho), m.spin.Tick, waitForStreamMsg(ch))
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

func (m chatModel) View() string {
	var b strings.Builder

	// Top status line above the active footer
	header := fmt.Sprintf("%s %s · %s %s · %s",
		styleStatusBar.Render("stai chat"),
		styleMuted.Render(fmt.Sprintf("%s (%s)", m.snap.Name, m.snap.Badge())),
		styleMuted.Render("model:"),
		styleStatusModel.Render(m.activeModel),
		styleMuted.Render("/model · /settings · /help"),
	)
	b.WriteString(header)
	b.WriteByte('\n')

	switch m.mode {
	case modeStreaming:
		if m.streamBuf != nil && m.streamBuf.Len() > 0 {
			b.WriteString(styleAILabel.Render("stai") + "\n")
			b.WriteString(m.streamBuf.String())
			b.WriteByte('\n')
		}
		b.WriteString(m.spin.View() + " " + styleMuted.Render(i18n.T("chat_thinking")+" (Ctrl+C cancel)"))
		b.WriteByte('\n')

	case modeLoadingModels:
		b.WriteString(m.spin.View() + " " + styleMuted.Render(i18n.T("chat_loading_models")))
		b.WriteByte('\n')

	case modeRunningGit:
		b.WriteString(m.spin.View() + " " + styleMuted.Render("git..."))
		b.WriteByte('\n')

	case modeConfirmDanger:
		warnText := i18n.T("chat_danger_prompt", m.pendingGitDisp, m.pendingReason)
		b.WriteString(styleDangerBox.Render("⚠ " + warnText))
		b.WriteByte('\n')

	case modeModelPicker:
		var lines []string
		lines = append(lines, styleStatusBar.Render(i18n.T("chat_model_picker_title")))
		start, end := visibleWindow(m.modelCursor, len(m.modelList), 10)
		for i := start; i < end; i++ {
			name := m.modelList[i]
			mark := "  "
			if name == m.activeModel {
				mark = "● "
			}
			row := mark + name
			if i == m.modelCursor {
				lines = append(lines, styleSelected.Render("> "+row))
			} else {
				lines = append(lines, "  "+row)
			}
		}
		b.WriteString(stylePanelBox.Render(strings.Join(lines, "\n")))
		b.WriteByte('\n')

	case modeSettings, modeSettingsEdit:
		var lines []string
		lines = append(lines, styleStatusBar.Render(i18n.T("chat_settings_title")))
		start, end := visibleWindow(m.settingCursor, len(m.settings), 10)
		for i := start; i < end; i++ {
			it := m.settings[i]
			row := fmt.Sprintf("%-26s = %s", it.Section+"."+it.Key, displaySettingValue(it, m.cfg))
			if i == m.settingCursor {
				lines = append(lines, styleSelected.Render("> "+row))
			} else {
				lines = append(lines, "  "+row)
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
		b.WriteString(stylePanelBox.Render(strings.Join(lines, "\n")))
		b.WriteByte('\n')

	default:
		b.WriteString(styleInputBox.Render(m.ta.View()))
		b.WriteByte('\n')
		if m.notice != "" {
			b.WriteString(styleMuted.Render(m.notice))
			b.WriteByte('\n')
		} else if len(m.suggestedCmds) > 0 {
			last := m.suggestedCmds[len(m.suggestedCmds)-1]
			b.WriteString(styleMuted.Render(i18n.T("chat_suggested_hint", last)))
			b.WriteByte('\n')
		}
	}

	return b.String()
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
