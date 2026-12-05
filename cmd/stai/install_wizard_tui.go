package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/color"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// wizardUseTUIFn controls whether runInstallWizard launches the Bubble Tea TUI
// or falls back to the line-based prompt wizard (e.g. non-stdout-TTY / tests).
var wizardUseTUIFn = func() bool {
	return isTerminal(os.Stdin.Fd()) && isTerminal(os.Stdout.Fd())
}

type wizardStep int

const (
	wizStepLang wizardStep = iota
	wizStepProvider
	wizStepModelLoading
	wizStepModelSelect
	wizStepModelManual
	wizStepActions
	wizStepSummary
)

type wizardModelsLoadedMsg struct {
	reqID  uint64
	models []string
	err    error
}

type wizardModel struct {
	skipActions bool
	cfg         config.Config

	step  wizardStep
	width int

	// Step 1: language
	langCursor int // 0 = zh-CN, 1 = en

	// Step 2: provider
	baseURLInput  textinput.Model
	apiKeyInput   textinput.Model
	providerFocus int // 0 = baseURL, 1 = apiKey
	defaultURL    string
	defaultModel  string

	// Step 3: model
	spin             spinner.Model
	listModelsFn     func(ctx context.Context, cfg config.Config) ([]string, error)
	cancelFetch      context.CancelFunc
	reqID            uint64
	models           []string
	modelCursor      int
	modelFetchErr    string
	modelManualInput textinput.Model

	// Step 4: SourceTree actions
	actions       []staiAction
	actionChecked []bool
	actionCursor  int

	// Outcome
	confirmed bool
	cancelled bool
}

var (
	wizBannerStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("86")).
			Padding(0, 2).
			Bold(true)
	wizCardStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("63")).
			Padding(0, 2)
	wizStepBadge = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("86"))
	wizLabelStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("252"))
	wizWarnStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("214"))
	wizConfirmStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("42"))
)

func defaultWizardListModels(ctx context.Context, cfg config.Config) ([]string, error) {
	client := ai.NewClient(cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model, 15*time.Second)
	return client.ListModels(ctx)
}

func newWizardModel(skipActions bool, listFn func(context.Context, config.Config) ([]string, error)) wizardModel {
	cfg := config.Default()
	defaultURL := envDefault(os.Getenv("STAI_BASE_URL"), cfg.Provider.BaseURL)
	defaultModel := envDefault(os.Getenv("STAI_MODEL"), cfg.Provider.Model)

	baseURLIn := textinput.New()
	baseURLIn.Placeholder = defaultURL
	baseURLIn.SetValue(defaultURL)
	baseURLIn.CharLimit = 512
	baseURLIn.Width = 54

	apiKeyIn := textinput.New()
	apiKeyIn.Placeholder = "sk-... (optional)"
	apiKeyIn.EchoMode = textinput.EchoPassword
	apiKeyIn.EchoCharacter = '•'
	apiKeyIn.CharLimit = 512
	apiKeyIn.Width = 54

	modelIn := textinput.New()
	modelIn.Placeholder = defaultModel
	modelIn.SetValue(defaultModel)
	modelIn.CharLimit = 256
	modelIn.Width = 54

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("205"))

	if listFn == nil {
		listFn = defaultWizardListModels
	}

	m := wizardModel{
		skipActions:      skipActions,
		cfg:              cfg,
		step:             wizStepLang,
		width:            80,
		baseURLInput:     baseURLIn,
		apiKeyInput:      apiKeyIn,
		defaultURL:       defaultURL,
		defaultModel:     defaultModel,
		spin:             sp,
		listModelsFn:     listFn,
		modelManualInput: modelIn,
	}
	m.initActions()
	return m
}

func (m *wizardModel) initActions() {
	m.actions = sourceTreeActions(m.cfg.SourceTree)
	m.actionChecked = make([]bool, len(m.actions))
	for i := range m.actionChecked {
		m.actionChecked[i] = true
	}
	m.actionCursor = 0
}

func (m wizardModel) selectedActions() []staiAction {
	if m.skipActions {
		return nil
	}
	var out []staiAction
	for i, a := range m.actions {
		if i < len(m.actionChecked) && m.actionChecked[i] {
			out = append(out, a)
		}
	}
	return out
}

func (m wizardModel) Init() tea.Cmd {
	return textinput.Blink
}

func (m *wizardModel) cancelPendingFetch() {
	if m.cancelFetch != nil {
		m.cancelFetch()
		m.cancelFetch = nil
	}
	m.reqID++
}

func (m wizardModel) startModelFetch() (wizardModel, tea.Cmd) {
	m.cancelPendingFetch()
	m.step = wizStepModelLoading
	m.modelFetchErr = ""
	m.models = nil
	m.baseURLInput.Blur()
	m.apiKeyInput.Blur()
	m.modelManualInput.Blur()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	m.cancelFetch = cancel
	reqID := m.reqID
	cfgSnap := m.cfg
	listFn := m.listModelsFn

	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		models, err := listFn(ctx, cfgSnap)
		return wizardModelsLoadedMsg{reqID: reqID, models: models, err: err}
	})
}

func (m wizardModel) enterProviderStep() (wizardModel, tea.Cmd) {
	m.cancelPendingFetch()
	m.step = wizStepProvider
	m.providerFocus = 0
	m.apiKeyInput.Blur()
	m.modelManualInput.Blur()
	cmd := m.baseURLInput.Focus()
	return m, cmd
}

func (m wizardModel) enterManualModelStep(hint string) (wizardModel, tea.Cmd) {
	m.cancelPendingFetch()
	m.step = wizStepModelManual
	m.modelFetchErr = hint
	if strings.TrimSpace(m.modelManualInput.Value()) == "" {
		m.modelManualInput.SetValue(m.defaultModel)
	}
	m.modelManualInput.CursorEnd()
	cmd := m.modelManualInput.Focus()
	return m, cmd
}

func (m wizardModel) advanceAfterModel() wizardModel {
	m.modelManualInput.Blur()
	if m.skipActions {
		m.step = wizStepSummary
		return m
	}
	m.step = wizStepActions
	return m
}

func (m wizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		w := msg.Width - 14
		if w < 24 {
			w = 24
		}
		if w > 72 {
			w = 72
		}
		m.baseURLInput.Width = w
		m.apiKeyInput.Width = w
		m.modelManualInput.Width = w
		return m, nil

	case spinner.TickMsg:
		if m.step == wizStepModelLoading {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
		return m, nil

	case wizardModelsLoadedMsg:
		if m.step != wizStepModelLoading || msg.reqID != m.reqID {
			return m, nil
		}
		if m.cancelFetch != nil {
			m.cancelFetch()
			m.cancelFetch = nil
		}
		if msg.err != nil || len(msg.models) == 0 {
			if msg.err != nil {
				logf("wizard model list failed: %v", msg.err)
				return m.enterManualModelStep(i18n.T("wizard_model_manual"))
			}
			return m.enterManualModelStep(i18n.T("wizard_model_list_empty"))
		}
		m.models = msg.models
		m.modelCursor = 0
		for i, name := range m.models {
			if name == m.defaultModel || name == m.cfg.Provider.Model {
				m.modelCursor = i
				break
			}
		}
		m.step = wizStepModelSelect
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			m.cancelPendingFetch()
			m.cancelled = true
			return m, tea.Quit
		}
		return m.handleKey(msg)
	}

	// Forward non-key messages (e.g. cursor blink) to active textinput.
	switch m.step {
	case wizStepProvider:
		var cmd tea.Cmd
		if m.providerFocus == 0 {
			m.baseURLInput, cmd = m.baseURLInput.Update(msg)
		} else {
			m.apiKeyInput, cmd = m.apiKeyInput.Update(msg)
		}
		return m, cmd
	case wizStepModelManual:
		var cmd tea.Cmd
		m.modelManualInput, cmd = m.modelManualInput.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m wizardModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch m.step {
	case wizStepLang:
		switch key {
		case "up", "k":
			if m.langCursor > 0 {
				m.langCursor--
			}
		case "down", "j":
			if m.langCursor < 1 {
				m.langCursor++
			}
		case "q", "esc":
			m.cancelled = true
			return m, tea.Quit
		case "enter":
			if m.langCursor == 1 {
				m.cfg.Global.Lang = "en"
			} else {
				m.cfg.Global.Lang = "zh-CN"
			}
			i18n.SetLang(m.cfg.Global.Lang)
			ai.SetLang(m.cfg.Global.Lang)
			// Refresh SourceTree action captions for the chosen language,
			// preserving existing check states when navigating back.
			prevChecked := m.actionChecked
			m.actions = sourceTreeActions(m.cfg.SourceTree)
			if len(prevChecked) == len(m.actions) {
				m.actionChecked = prevChecked
			} else {
				m.initActions()
			}
			return m.enterProviderStep()
		}
		return m, nil

	case wizStepProvider:
		switch key {
		case "esc":
			m.baseURLInput.Blur()
			m.apiKeyInput.Blur()
			m.step = wizStepLang
			return m, nil
		case "tab", "shift+tab", "up", "down":
			if m.providerFocus == 0 {
				m.providerFocus = 1
				m.baseURLInput.Blur()
				cmd := m.apiKeyInput.Focus()
				return m, cmd
			}
			m.providerFocus = 0
			m.apiKeyInput.Blur()
			cmd := m.baseURLInput.Focus()
			return m, cmd
		case "enter":
			if m.providerFocus == 0 {
				m.providerFocus = 1
				m.baseURLInput.Blur()
				cmd := m.apiKeyInput.Focus()
				return m, cmd
			}
			urlVal := strings.TrimSpace(m.baseURLInput.Value())
			if urlVal == "" {
				urlVal = m.defaultURL
			}
			m.cfg.Provider.BaseURL = urlVal
			keyVal := strings.TrimSpace(m.apiKeyInput.Value())
			if keyVal == "" {
				keyVal = os.Getenv("STAI_API_KEY")
			}
			m.cfg.Provider.APIKey = keyVal
			return m.startModelFetch()
		}
		var cmd tea.Cmd
		if m.providerFocus == 0 {
			m.baseURLInput, cmd = m.baseURLInput.Update(msg)
		} else {
			m.apiKeyInput, cmd = m.apiKeyInput.Update(msg)
		}
		return m, cmd

	case wizStepModelLoading:
		switch key {
		case "esc":
			return m.enterProviderStep()
		case "m":
			return m.enterManualModelStep("")
		}
		return m, nil

	case wizStepModelSelect:
		switch key {
		case "up", "k":
			if m.modelCursor > 0 {
				m.modelCursor--
			}
		case "down", "j":
			if m.modelCursor < len(m.models)-1 {
				m.modelCursor++
			}
		case "m":
			return m.enterManualModelStep("")
		case "esc":
			return m.enterProviderStep()
		case "enter":
			if len(m.models) == 0 {
				return m.enterManualModelStep(i18n.T("wizard_model_list_empty"))
			}
			m.cfg.Provider.Model = m.models[m.modelCursor]
			return m.advanceAfterModel(), nil
		}
		return m, nil

	case wizStepModelManual:
		switch key {
		case "esc":
			m.modelManualInput.Blur()
			if len(m.models) > 0 {
				m.step = wizStepModelSelect
				return m, nil
			}
			return m.enterProviderStep()
		case "enter":
			val := strings.TrimSpace(m.modelManualInput.Value())
			if val == "" {
				val = m.defaultModel
			}
			m.cfg.Provider.Model = val
			return m.advanceAfterModel(), nil
		}
		var cmd tea.Cmd
		m.modelManualInput, cmd = m.modelManualInput.Update(msg)
		return m, cmd

	case wizStepActions:
		switch key {
		case "up", "k":
			if m.actionCursor > 0 {
				m.actionCursor--
			}
		case "down", "j":
			if m.actionCursor < len(m.actions)-1 {
				m.actionCursor++
			}
		case " ":
			if m.actionCursor >= 0 && m.actionCursor < len(m.actionChecked) {
				m.actionChecked[m.actionCursor] = !m.actionChecked[m.actionCursor]
			}
		case "a":
			allSelected := true
			for _, c := range m.actionChecked {
				if !c {
					allSelected = false
					break
				}
			}
			for i := range m.actionChecked {
				m.actionChecked[i] = !allSelected
			}
		case "esc":
			if len(m.models) > 0 {
				m.step = wizStepModelSelect
				return m, nil
			}
			return m.enterManualModelStep(m.modelFetchErr)
		case "enter":
			m.step = wizStepSummary
			return m, nil
		}
		return m, nil

	case wizStepSummary:
		switch strings.ToLower(key) {
		case "enter", "y":
			m.confirmed = true
			return m, tea.Quit
		case "n", "q":
			m.cancelled = true
			return m, tea.Quit
		case "esc":
			if m.skipActions {
				if len(m.models) > 0 {
					m.step = wizStepModelSelect
					return m, nil
				}
				return m.enterManualModelStep(m.modelFetchErr)
			}
			m.step = wizStepActions
			return m, nil
		}
		return m, nil
	}
	return m, nil
}

func (m wizardModel) stepMeta() (cur, total int, label string) {
	total = 5
	if m.skipActions {
		total = 4
	}
	switch m.step {
	case wizStepLang:
		return 1, total, i18n.T("wizard_step_lang")
	case wizStepProvider:
		return 2, total, i18n.T("wizard_step_provider")
	case wizStepModelLoading, wizStepModelSelect, wizStepModelManual:
		return 3, total, i18n.T("wizard_step_model")
	case wizStepActions:
		return 4, total, i18n.T("wizard_step_actions")
	default:
		return total, total, i18n.T("wizard_step_summary")
	}
}

func (m wizardModel) View() string {
	var b strings.Builder

	banner := wizBannerStyle.Render(i18n.T("wizard_header_title") + "  ·  " + i18n.T("wizard_header_subtitle"))
	b.WriteString(banner + "\n")

	cur, total, stepLabel := m.stepMeta()
	b.WriteString(fmt.Sprintf("%s %s\n\n", wizStepBadge.Render(fmt.Sprintf("[%d/%d]", cur, total)), wizLabelStyle.Render(stepLabel)))

	var body strings.Builder
	var hint string

	switch m.step {
	case wizStepLang:
		body.WriteString(wizLabelStyle.Render(i18n.T("wizard_choose_lang")) + "\n\n")
		opts := []string{i18n.T("wizard_lang_zh"), i18n.T("wizard_lang_en")}
		for i, opt := range opts {
			if i == m.langCursor {
				body.WriteString(styleSelected.Render(" > "+opt+" ") + "\n")
			} else {
				body.WriteString("   " + opt + "\n")
			}
		}
		hint = i18n.T("wizard_tui_nav_hint")

	case wizStepProvider:
		urlTitle := i18n.T("wizard_base_url")
		keyTitle := i18n.T("wizard_api_key")
		if m.providerFocus == 0 {
			urlTitle = wizStepBadge.Render("▸ " + urlTitle)
			keyTitle = styleMuted.Render("  " + keyTitle)
		} else {
			urlTitle = styleMuted.Render("  " + urlTitle)
			keyTitle = wizStepBadge.Render("▸ " + keyTitle)
		}
		body.WriteString(urlTitle + "\n")
		body.WriteString("  " + m.baseURLInput.View() + "\n\n")
		body.WriteString(keyTitle + "\n")
		body.WriteString("  " + m.apiKeyInput.View() + "\n")
		hint = i18n.T("wizard_tui_provider_hint")

	case wizStepModelLoading:
		body.WriteString(m.spin.View() + " " + i18n.T("wizard_model_loading") + "\n")
		hint = i18n.T("wizard_tui_loading_hint")

	case wizStepModelSelect:
		body.WriteString(wizLabelStyle.Render(i18n.T("wizard_model_prompt")) + "\n\n")
		start, end := visibleWindow(m.modelCursor, len(m.models), 10)
		for i := start; i < end; i++ {
			row := m.models[i]
			if i == m.modelCursor {
				body.WriteString(styleSelected.Render(" > "+row+" ") + "\n")
			} else {
				body.WriteString("   " + row + "\n")
			}
		}
		if len(m.models) > 10 {
			body.WriteString("\n" + styleMuted.Render(fmt.Sprintf("(%d/%d)", m.modelCursor+1, len(m.models))) + "\n")
		}
		hint = i18n.T("wizard_tui_model_hint")

	case wizStepModelManual:
		if m.modelFetchErr != "" {
			body.WriteString(wizWarnStyle.Render(m.modelFetchErr) + "\n\n")
		}
		body.WriteString(wizLabelStyle.Render(i18n.T("wizard_step_model")) + "\n")
		body.WriteString("  " + m.modelManualInput.View() + "\n")
		hint = i18n.T("wizard_tui_nav_hint")

	case wizStepActions:
		selCount := len(m.selectedActions())
		body.WriteString(fmt.Sprintf("%s  %s\n\n",
			wizLabelStyle.Render(i18n.T("wizard_step_actions")),
			styleMuted.Render(fmt.Sprintf("(%d/%d)", selCount, len(m.actions)))))
		start, end := visibleWindow(m.actionCursor, len(m.actions), 11)
		for i := start; i < end; i++ {
			box := "[ ]"
			if m.actionChecked[i] {
				box = "[x]"
			}
			line := fmt.Sprintf("%s %s", box, m.actions[i].Caption)
			if i == m.actionCursor {
				body.WriteString(styleSelected.Render(" > "+line+" ") + "\n")
			} else {
				body.WriteString("   " + line + "\n")
			}
		}
		hint = i18n.T("wizard_tui_actions_hint")

	case wizStepSummary:
		body.WriteString(wizConfirmStyle.Render(i18n.T("wizard_summary_title")) + "\n\n")
		body.WriteString(fmt.Sprintf("  %-14s %s\n", wizLabelStyle.Render(i18n.T("wizard_summary_lang")+":"), m.cfg.Global.Lang))
		body.WriteString(fmt.Sprintf("  %-14s %s\n", wizLabelStyle.Render(i18n.T("wizard_summary_base_url")+":"), m.cfg.Provider.BaseURL))
		body.WriteString(fmt.Sprintf("  %-14s %s\n", wizLabelStyle.Render(i18n.T("wizard_summary_api_key")+":"), maskKey(m.cfg.Provider.APIKey)))
		body.WriteString(fmt.Sprintf("  %-14s %s\n", wizLabelStyle.Render(i18n.T("wizard_summary_model")+":"), m.cfg.Provider.Model))
		if !m.skipActions {
			acts := m.selectedActions()
			var actionText string
			switch {
			case len(acts) == 0:
				actionText = i18n.T("wizard_actions_none")
			case len(acts) == len(m.actions):
				actionText = i18n.T("wizard_actions_all")
			default:
				actionText = fmt.Sprintf(i18n.T("wizard_actions_done"), len(acts))
			}
			body.WriteString(fmt.Sprintf("  %-14s %s\n", wizLabelStyle.Render(i18n.T("wizard_summary_actions")+":"), actionText))
		}
		if p := config.GlobalPath(); p != "" {
			body.WriteString(fmt.Sprintf("  %-14s %s\n", wizLabelStyle.Render(i18n.T("wizard_summary_path")+":"), styleMuted.Render(p)))
		}
		hint = i18n.T("wizard_tui_summary_hint")
	}

	b.WriteString(wizCardStyle.Render(strings.TrimRight(body.String(), "\n")) + "\n")
	b.WriteString(styleMuted.Render(hint) + "\n")
	return b.String()
}

// runInstallWizardTUI runs the interactive Bubble Tea configuration wizard.
func runInstallWizardTUI(skipActions bool) (config.Config, []staiAction, error) {
	initial := newWizardModel(skipActions, nil)
	prog := tea.NewProgram(initial)
	finalModel, err := prog.Run()
	if err != nil {
		return config.Config{}, nil, fmt.Errorf("wizard TUI: %w", err)
	}
	res, ok := finalModel.(wizardModel)
	if !ok || res.cancelled || !res.confirmed {
		fmt.Println(color.Yellow(i18n.T("wizard_cancelled")))
		return config.Config{}, nil, errWizardCancelled
	}
	if err := config.WriteGlobal(res.cfg, res.cfg.Global.Lang); err != nil {
		return config.Config{}, nil, fmt.Errorf("writing config: %w", err)
	}
	fmt.Printf(color.Green(i18n.T("wizard_config_written"))+"\n", config.GlobalPath())
	return res.cfg, res.selectedActions(), nil
}
