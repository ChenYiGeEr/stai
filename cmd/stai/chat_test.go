package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
)

func TestCmdChatRejectsNonGitRepoAndNonTTY(t *testing.T) {
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	// 1. Non-git directory -> exits 2 with clear message
	nonRepo := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(nonRepo))
	stderr := pipeStderr(t)
	code := runExit(func() { cmdChat([]string{nonRepo}) })
	if code != 2 {
		t.Fatalf("non-repo exit = %d, want 2 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "git") {
		t.Errorf("expected git repo error in stderr, got %q", stderr.String())
	}

	// 2. Valid git repo but non-TTY -> exits 2
	repo := initRepo(t)
	prevTTY := chatIsTTYFn
	chatIsTTYFn = func() bool { return false }
	t.Cleanup(func() { chatIsTTYFn = prevTTY })

	stderr2 := pipeStderr(t)
	code = runExit(func() { cmdChat([]string{repo}) })
	if code != 2 {
		t.Fatalf("non-TTY exit = %d, want 2 (stderr: %s)", code, stderr2.String())
	}
	if !strings.Contains(stderr2.String(), "TTY") {
		t.Errorf("expected TTY error in stderr, got %q", stderr2.String())
	}
}

func TestParseBangGitCommand(t *testing.T) {
	args, err := parseBangGitCommand(`!git commit -m "fix: a & b; c"`)
	if err != nil {
		t.Fatalf("valid quoted commit failed: %v", err)
	}
	if len(args) != 3 || args[0] != "commit" || args[1] != "-m" || args[2] != "fix: a & b; c" {
		t.Fatalf("args = %#v", args)
	}

	args2, err := parseBangGitCommand(`!git log -n 5 '--format=%h %s'`)
	if err != nil || len(args2) != 4 || args2[3] != "--format=%h %s" {
		t.Fatalf("single-quoted args = %#v, err = %v", args2, err)
	}
	// Regression test: Chinese character "删" (U+5220 = E5 88 A0) must not split on 0xA0.
	args3, err := parseBangGitCommand(`!git commit -m 删除旧配置`)
	if err != nil || len(args3) != 3 || args3[2] != "删除旧配置" {
		t.Fatalf("UTF-8 unquoted args = %#v, err = %v", args3, err)
	}

	for _, bad := range []string{
		"!",
		"!ls -la",
		"!git",
		"!git status; rm -rf /",
		"!git status && echo hi",
		"!git log | head",
		"!git commit -m $(whoami)",
		`!git commit -m "unclosed`,
	} {
		if got, err := parseBangGitCommand(bad); err == nil {
			t.Errorf("parseBangGitCommand(%q) expected error, got %#v", bad, got)
		}
	}
}

func TestDangerousAndInteractiveGitDetection(t *testing.T) {
	for _, cmd := range [][]string{
		{"reset", "--hard", "HEAD~1"},
		{"push", "-f", "origin", "main"},
		{"push", "--force-with-lease"},
		{"clean", "-fd"},
		{"branch", "-D", "old"},
		{"checkout", "--", "main.go"},
		{"checkout", "-f", "main"},
		{"switch", "--discard-changes", "main"},
		{"restore", "main.go"},
		{"rebase", "main"},
		{"-c", "core.pager=sh", "log"},
		{"-calias.pwn=!id", "pwn"},
		{"--config-env=core.sshCommand=X", "fetch"},
		{"-C", "/tmp/other", "status"},
		{"--git-dir=/tmp/evil", "status"},
		{"--work-tree=/tmp/evil", "status"},
	} {
		if dangerousGitReason(cmd) == "" {
			t.Errorf("expected %v to be flagged dangerous", cmd)
		}
	}
	for _, safe := range [][]string{
		{"status"},
		{"--no-pager", "log", "-n", "10"},
		{"log", "-n", "10"},
		{"commit", "-m", "feat: hi"},
		{"restore", "--staged", "main.go"},
		{"revert", "abc1234"},
	} {
		if r := dangerousGitReason(safe); r != "" {
			t.Errorf("expected %v to be safe, got danger %q", safe, r)
		}
	}

	if !isInteractiveGitCommand([]string{"commit"}) {
		t.Error("bare `git commit` should be interactive")
	}
	if isInteractiveGitCommand([]string{"commit", "-m", "msg"}) {
		t.Error("`git commit -m` should not be interactive")
	}
	if !isInteractiveGitCommand([]string{"commit", "-m", "msg", "-e"}) {
		t.Error("`git commit -m -e` should be interactive")
	}
	if !isInteractiveGitCommand([]string{"commit", "-m", "msg", "--edit"}) {
		t.Error("`git commit -m --edit` should be interactive")
	}
	if !isInteractiveGitCommand([]string{"rebase", "-i", "HEAD~3"}) {
		t.Error("`git rebase -i` should be interactive")
	}
	if !isInteractiveGitCommand([]string{"add", "-p"}) {
		t.Error("`git add -p` should be interactive")
	}
}

func TestChatModelSlashAliasesModelPersistenceAndSettings(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	writeRepoFile(t, repo, "a.go", "package main\n")
	gitRunDir(t, repo, "add", "a.go")
	gitRunDir(t, repo, "commit", "-m", "feat: init")

	snap, err := git.CollectRepoSnapshot(repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadConfigForDir(repo)
	m := newChatModel(cfg, snap, "model-default", "off")

	// 1. /model switches activeModel and persists to chat-state.json
	next, _ := m.dispatchInput("/model model-A")
	m = next.(chatModel)
	if m.activeModel != "model-A" {
		t.Fatalf("activeModel = %q, want model-A", m.activeModel)
	}
	if st := config.LoadChatState(); st.LastModel != "model-A" {
		t.Fatalf("persisted LastModel = %q, want model-A", st.LastModel)
	}
	// Full-screen View must show banner, active model, and repo
	v := m.View()
	if !strings.Contains(v, "model-A") || !strings.Contains(v, "Stai CLI") {
		t.Errorf("View missing active model or banner:\n%s", v)
	}

	// 1.5 /effort switches reasoning effort, persists without clobbering LastModel
	next, _ = m.dispatchInput("/effort high")
	m = next.(chatModel)
	if m.activeEffort != "high" {
		t.Fatalf("activeEffort = %q, want high", m.activeEffort)
	}
	if st := config.LoadChatState(); st.LastModel != "model-A" || st.LastEffort != "high" {
		t.Fatalf("chat state clobbered: %+v", st)
	}
	// /think (no arg) opens effort picker and selects next item
	next, _ = m.dispatchInput("/think")
	m = next.(chatModel)
	if m.mode != modeEffortPicker {
		t.Fatalf("mode = %v, want modeEffortPicker", m.mode)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = next.(chatModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(chatModel)
	if m.mode != modeInput || m.activeEffort != "medium" {
		t.Fatalf("after effort picker: mode=%v effort=%q", m.mode, m.activeEffort)
	}
	// /effort reset clears LastEffort while preserving LastModel
	next, _ = m.dispatchInput("/effort reset")
	m = next.(chatModel)
	if st := config.LoadChatState(); st.LastModel != "model-A" || st.LastEffort != "" {
		t.Fatalf("after effort reset state = %+v", st)
	}

	// 2. /model reset clears chat-state.json and falls back to config model
	next, _ = m.dispatchInput("/model reset")
	m = next.(chatModel)
	if st := config.LoadChatState(); st.LastModel != "" {
		t.Fatalf("after reset LastModel = %q, want empty", st.LastModel)
	}

	// 3. /run, /exec, /execute aliases pre-fill textarea
	m.suggestedCmds = []string{"git revert abc1234", "git status"}
	for _, alias := range []string{"/run", "/exec", "/execute"} {
		m.ta.Reset()
		next, _ = m.dispatchInput(alias)
		m = next.(chatModel)
		if m.ta.Value() != "!git status" {
			t.Errorf("%s prefill = %q, want !git status", alias, m.ta.Value())
		}
	}
	next, _ = m.dispatchInput("/execute 1")
	m = next.(chatModel)
	if m.ta.Value() != "!git revert abc1234" {
		t.Errorf("/execute 1 prefill = %q", m.ta.Value())
	}

	// 4. /exit, /quit, /q all emit tea.Quit
	for _, alias := range []string{"/exit", "/quit", "/q"} {
		_, cmd := m.dispatchInput(alias)
		if cmd == nil {
			t.Fatalf("%s returned nil cmd", alias)
		}
		if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
			t.Errorf("%s did not return tea.QuitMsg", alias)
		}
	}

	// 5. Dangerous !git command enters modeConfirmDanger and `n` aborts
	next, _ = m.dispatchInput("!git reset --hard HEAD~1")
	m = next.(chatModel)
	if m.mode != modeConfirmDanger {
		t.Fatalf("mode = %v, want modeConfirmDanger", m.mode)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = next.(chatModel)
	if m.mode != modeInput {
		t.Fatalf("after abort mode = %v, want modeInput", m.mode)
	}

	// 6. /settings opens settings panel and toggles a bool setting, persisting to config.toml
	next, _ = m.dispatchInput("/settings")
	m = next.(chatModel)
	if m.mode != modeSettings {
		t.Fatalf("mode = %v, want modeSettings", m.mode)
	}
	// Move to review.strict and toggle
	for i, it := range m.settings {
		if it.Section == "review" && it.Key == "strict" {
			m.settingCursor = i
			break
		}
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(chatModel)
	if !m.cfg.Review.Strict {
		t.Errorf("expected review.strict toggled to true in live config")
	}
	cfgBytes, err := os.ReadFile(filepath.Join(home, ".config", "stai", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfgBytes), "strict = true") {
		t.Errorf("config.toml not updated:\n%s", string(cfgBytes))
	}
}

func TestChatModelStreamingMultiChunkDoesNotPanic(t *testing.T) {
	cfg := config.Default()
	snap := git.RepoSnapshot{Root: t.TempDir(), Name: "demo", Branch: "main"}
	m := newChatModel(cfg, snap, "demo-model", "medium")
	m.mode = modeStreaming
	m.reqID = 1
	m.streamCh = make(chan tea.Msg, 4)

	// Bubble Tea copies chatModel by value across Update calls; writing two
	// consecutive streaming chunks must not panic with strings.Builder copy check.
	next, _ := m.Update(streamChunkMsg{reqID: 1, delta: "Try "})
	m = next.(chatModel)
	next, _ = m.Update(streamChunkMsg{reqID: 1, delta: "`git revert HEAD`"})
	m = next.(chatModel)
	if !strings.Contains(m.View(), "git revert HEAD") {
		t.Errorf("streaming View missing accumulated chunks:\n%s", m.View())
	}

	next, _ = m.Update(streamDoneMsg{reqID: 1, full: ""})
	m = next.(chatModel)
	if m.mode != modeInput {
		t.Fatalf("after streamDoneMsg mode = %v, want modeInput", m.mode)
	}
	if len(m.history) != 1 || m.history[0].Content != "Try `git revert HEAD`" {
		t.Fatalf("unexpected history = %#v", m.history)
	}
	if len(m.suggestedCmds) != 1 || m.suggestedCmds[0] != "git revert HEAD" {
		t.Fatalf("unexpected suggestedCmds = %#v", m.suggestedCmds)
	}
}

func TestFormatSettingTOMLEdgeCases(t *testing.T) {
	floatItem := chatSettingItem{Section: "chat", Key: "temperature", Kind: settingFloat}
	lit, _, err := formatSettingTOML(floatItem, "1")
	if err != nil || lit != "1.0" {
		t.Fatalf("float 1 -> (%q, %v), want 1.0", lit, err)
	}
	if _, _, err := formatSettingTOML(floatItem, "NaN"); err == nil {
		t.Error("expected NaN to fail")
	}
	strItem := chatSettingItem{Section: "provider", Key: "model", Kind: settingString}
	if _, _, err := formatSettingTOML(strItem, string([]byte{0xff, 0xfe})); err == nil {
		t.Error("expected invalid UTF-8 to fail")
	}
}

func TestChatRenderBannerBubblesMarkdownAndUTF8Path(t *testing.T) {
	snap := git.RepoSnapshot{
		Root:   "/Users/dev/桌面/我的项目/stai-demo",
		Name:   "stai-demo",
		Branch: "main",
	}
	// Banner renders cleanly in both wide and narrow widths
	wide := renderChatBanner(snap, "gpt-5.4", "high", 100)
	if !strings.Contains(wide, "Stai CLI") || !strings.Contains(wide, "gpt-5.4") || !strings.Contains(wide, "high") {
		t.Errorf("wide banner missing metadata:\n%s", wide)
	}
	narrow := renderChatBanner(snap, "gpt-5.4", "off", 50)
	if !strings.Contains(narrow, "default") {
		t.Errorf("narrow banner missing default effort:\n%s", narrow)
	}

	// UTF-8 path left truncation never produces invalid UTF-8
	trunc := truncatePathLeft("~/桌面/很长的中文仓库目录名称/子模块", 18)
	if !strings.HasPrefix(trunc, "…") || visibleLen(trunc) > 18 {
		t.Errorf("unexpected truncatePathLeft = %q (cols=%d)", trunc, visibleLen(trunc))
	}

	// Markdown renderer handles headings, bullets, inline code, and unclosed fences
	md := renderMarkdown("## Steps\n- Run `git status`\n```bash\ngit revert HEAD", 60)
	if !strings.Contains(md, "Steps") || !strings.Contains(md, "git status") || !strings.Contains(md, "git revert HEAD") {
		t.Errorf("renderMarkdown missing expected content:\n%s", md)
	}

	// Feed renders user right-aligned, assistant left-aligned with numbered commands, and right-aligned git block with metadata
	ts := time.Date(2026, 12, 5, 11, 56, 45, 0, time.Local)
	feed := renderChatFeed(snap, "gpt-5.4", "medium", []chatEntry{
		{Kind: entryUser, Text: "如何回滚?", Timestamp: ts},
		{Kind: entryAssistant, Text: "使用 `git revert HEAD`", Model: "gpt-5.4", Effort: "medium", Timestamp: ts.Add(3 * time.Second), Duration: 2300 * time.Millisecond, Tokens: 340, SuggestedCmds: []string{"git status", "git revert HEAD"}},
		{Kind: entryGit, CmdDisplay: "git status", Text: "On branch main", ExitCode: 0, Timestamp: ts.Add(5 * time.Second), Duration: 42 * time.Millisecond},
		{Kind: entryGit, CmdDisplay: "git push", Text: "rejected", ExitCode: 1, Timestamp: ts.Add(7 * time.Second), Duration: 18 * time.Millisecond},
	}, false, "", time.Time{}, "", 100)
	if !strings.HasPrefix(feed, "\n") {
		t.Errorf("expected leading blank line above STAI banner")
	}
	for _, want := range []string{"如何回滚?", "11:56:45", "[1] ", "!git status", "[2] ", "!git revert HEAD", "11:56:48", "2.3s", "340 tok", "⚡ git", "✓", "✖ exit 1", "$ git status", "11:56:50", "42ms"} {
		if !strings.Contains(feed, want) {
			t.Errorf("renderChatFeed missing %q:\n%s", want, feed)
		}
	}

	// Full-screen View height must match WindowSizeMsg height exactly.
	m := newChatModel(config.Default(), snap, "gpt-5.4", "medium")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(chatModel)
	if got := strings.Count(m.View(), "\n") + 1; got != 30 {
		t.Errorf("full-screen View line count = %d, want 30", got)
	}
}

func TestSlashPopupFrequencySortingAndModelTwoStep(t *testing.T) {
	home := isolateHome(t)
	writeGlobalConfig(t, home)
	repo := initRepo(t)
	snap, err := git.CollectRepoSnapshot(repo)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadConfigForDir(repo)
	m := newChatModel(cfg, snap, "model-A", "off")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = next.(chatModel)

	// 1. Typing "/" opens slash popup showing `/model <name> <reasoning>` and keeps exact full-screen height
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m = next.(chatModel)
	if len(m.slashMatches) != len(chatSlashCatalog) {
		t.Fatalf("slashMatches = %d, want %d", len(m.slashMatches), len(chatSlashCatalog))
	}
	v := m.View()
	if !strings.Contains(v, "/model <name> <reasoning>") {
		t.Errorf("slash popup missing `/model <name> <reasoning>`:\n%s", v)
	}
	if got := strings.Count(v, "\n") + 1; got != 30 {
		t.Errorf("View height with slash popup = %d, want 30", got)
	}

	// 2. Typing alias prefix "/qu" matches "/exit" via alias "quit"
	for _, r := range "qu" {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(chatModel)
	}
	if len(m.slashMatches) == 0 || m.slashMatches[0].Spec.Name != "/exit" || m.slashMatches[0].MatchedAlias != "quit" {
		t.Fatalf("unexpected alias match = %+v", m.slashMatches)
	}

	// 3. Esc dismisses popup
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(chatModel)
	if len(m.slashMatches) != 0 {
		t.Fatalf("expected Esc to close slash popup, got %d matches", len(m.slashMatches))
	}

	// 4. Selecting /show (RequiresArg) with Enter pre-fills "/show " instead of executing
	m.ta.SetValue("/sh")
	m.updateSlashPopup()
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(chatModel)
	if m.ta.Value() != "/show " {
		t.Fatalf("Enter on /show prefill = %q, want \"/show \"", m.ta.Value())
	}

	// 5. Running /changes (alias of /diff) twice elevates /diff to #1 in frequency sort & persists
	m.ta.Reset()
	next, _ = m.dispatchInput("/changes")
	m = next.(chatModel)
	next, _ = m.dispatchInput("/diff")
	m = next.(chatModel)
	if st := config.LoadChatState(); st.CommandCounts["/diff"] != 2 {
		t.Fatalf("persisted /diff count = %d, want 2", st.CommandCounts["/diff"])
	}
	matches := filterSlashCommands("/", m.cmdCounts)
	if len(matches) == 0 || matches[0].Spec.Name != "/diff" {
		t.Fatalf("expected /diff ranked first by frequency, got %+v", matches[0])
	}

	// 6. `/model gpt-5.4 high` sets both model and effort atomically
	next, _ = m.dispatchInput("/model gpt-5.4 high")
	m = next.(chatModel)
	if m.activeModel != "gpt-5.4" || m.activeEffort != "high" {
		t.Fatalf("2-arg /model got model=%q effort=%q", m.activeModel, m.activeEffort)
	}

	// 7. Interactive model picker chains straight into effort picker
	m.modelList = []string{"model-X", "model-Y"}
	m.modelCursor = 1
	m.mode = modeModelPicker
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(chatModel)
	if m.mode != modeEffortPicker || !m.effortFromModelPicker || m.activeModel != "model-Y" {
		t.Fatalf("after model pick: mode=%v fromModel=%v model=%q", m.mode, m.effortFromModelPicker, m.activeModel)
	}
	m.effortCursor = 1 // "low"
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(chatModel)
	if m.mode != modeInput || m.activeModel != "model-Y" || m.activeEffort != "low" {
		t.Fatalf("after 2-step effort pick: mode=%v model=%q effort=%q", m.mode, m.activeModel, m.activeEffort)
	}

	// 8. Typing "/run " opens numbered command picker; Down + Enter pre-fills second command
	m.suggestedCmds = []string{"git status", "git revert abc1234"}
	m.ta.SetValue("/run ")
	m.updateSlashPopup()
	if len(m.runMatches) != 2 || m.runMatches[0].Index != 1 || m.runMatches[1].Index != 2 {
		t.Fatalf("unexpected runMatches = %+v", m.runMatches)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(chatModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(chatModel)
	if m.ta.Value() != "!git revert abc1234" || len(m.runMatches) != 0 {
		t.Fatalf("after /run picker enter: ta=%q runMatches=%d", m.ta.Value(), len(m.runMatches))
	}

	// 9. /copy copies latest AI reply, nth suggested command, and git output
	var copied []string
	prevClip := chatWriteClipboardFn
	chatWriteClipboardFn = func(s string) error {
		copied = append(copied, s)
		return nil
	}
	t.Cleanup(func() { chatWriteClipboardFn = prevClip })

	m.entries = append(m.entries,
		chatEntry{Kind: entryAssistant, Text: "Use `git revert abc1234`"},
		chatEntry{Kind: entryGit, CmdDisplay: "git status", Text: "clean tree"},
	)
	next, _ = m.dispatchInput("/copy")
	m = next.(chatModel)
	next, _ = m.dispatchInput("/copy 2")
	m = next.(chatModel)
	next, _ = m.dispatchInput("/cp git")
	m = next.(chatModel)
	if len(copied) != 3 || copied[0] != "Use `git revert abc1234`" || copied[1] != "git revert abc1234" || copied[2] != "clean tree" {
		t.Fatalf("unexpected clipboard writes = %#v", copied)
	}

	// 10. Viewport mouse left-drag highlights & auto-copies plain text on release
	m.rawFeedContent = "line0\n\x1b[36mhello 中文 world\x1b[0m   \nline2"
	m.vp.YOffset = 0
	m.applyViewportContent()
	next, _ = m.Update(tea.MouseMsg{X: 0, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = next.(chatModel)
	next, _ = m.Update(tea.MouseMsg{X: 9, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion})
	m = next.(chatModel)
	if !strings.Contains(m.vp.View(), "\x1b[7m") {
		t.Errorf("expected reverse-video highlight while dragging")
	}
	next, _ = m.Update(tea.MouseMsg{X: 9, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	m = next.(chatModel)
	if len(copied) != 4 || copied[3] != "hello 中文" {
		t.Fatalf("drag auto-copy got %#v, want last = \"hello 中文\"", copied)
	}
	// Next keypress clears selection highlight
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = next.(chatModel)
	if m.sel.active {
		t.Error("expected keypress to clear active selection")
	}

	// 11. /settings panel shows localized descriptions for every item
	next, _ = m.dispatchInput("/settings")
	m = next.(chatModel)
	for _, it := range m.settings {
		if it.DescKey == "" {
			t.Errorf("setting %s.%s missing DescKey", it.Section, it.Key)
		}
	}
	if !strings.Contains(m.View(), "ℹ global.lang") {
		t.Errorf("/settings View missing focused item description:\n%s", m.View())
	}
}

func TestDispatchCLIDefaultChatRichHelpAndUnknown(t *testing.T) {
	home := isolateHome(t)
	writeGlobalConfig(t, home)
	repo := initRepo(t)

	// 1. --help prints rich 3D banner + [default] badge to stdout
	out := pipeStdout(t)
	if code := runExit(func() { dispatchCLI([]string{"--help"}) }); code != 0 {
		t.Fatalf("--help exit = %d", code)
	}
	helpOut := out.String()
	for _, want := range []string{"Stai CLI", "[default]", "stai gen", "stai review -rev HEAD", "config.toml"} {
		if !strings.Contains(helpOut, want) {
			t.Errorf("--help missing %q:\n%s", want, helpOut)
		}
	}

	// 2. -v prints version
	outV := pipeStdout(t)
	if code := runExit(func() { dispatchCLI([]string{"-v"}) }); code != 0 {
		t.Fatalf("-v exit = %d", code)
	}
	if strings.TrimSpace(outV.String()) != version {
		t.Errorf("-v = %q, want %q", strings.TrimSpace(outV.String()), version)
	}

	// 3. Unknown command exits 2 with concise error + --help hint (without full help dump)
	stderr := pipeStderr(t)
	if code := runExit(func() { dispatchCLI([]string{"rview"}) }); code != 2 {
		t.Fatalf("unknown cmd exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "rview") || !strings.Contains(stderr.String(), "--help") {
		t.Errorf("unexpected unknown cmd stderr: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "stai review -rev HEAD") {
		t.Errorf("unknown command should not dump full --help:\n%s", stderr.String())
	}

	// 4. Bare `stai` (no args) and `stai <repo>` both dispatch to cmdChat
	prevTTY := chatIsTTYFn
	chatIsTTYFn = func() bool { return false }
	t.Cleanup(func() { chatIsTTYFn = prevTTY })

	stderrChat := pipeStderr(t)
	if code := runExit(func() { dispatchCLI([]string{repo}) }); code != 2 {
		t.Fatalf("dir shorthand exit = %d, want 2", code)
	}
	if !strings.Contains(stderrChat.String(), "TTY") || !strings.Contains(stderrChat.String(), "--help") {
		t.Errorf("expected TTY + --help hint, got %q", stderrChat.String())
	}
}

func TestChatSelectionMultiLineReverseAndANSIReset(t *testing.T) {
	content := strings.Join([]string{
		"alpha \x1b[32mgreen\x1b[0m tail   ",
		"中文字段 beta   ",
		"third line end",
	}, "\n")

	// Multi-line forward selection across ANSI reset and wide CJK glyphs
	sel := textSelection{active: true, startRow: 0, startCol: 6, endRow: 2, endCol: 9}
	got := extractSelectionText(content, sel)
	want := "green tail\n中文字段 beta\nthird line"
	if got != want {
		t.Fatalf("forward multiline extract =\n%q\nwant:\n%q", got, want)
	}

	// Reverse direction (bottom-right to top-left) must yield identical text
	rev := textSelection{active: true, startRow: 2, startCol: 9, endRow: 0, endCol: 6}
	if gotRev := extractSelectionText(content, rev); gotRev != want {
		t.Fatalf("reverse multiline extract = %q, want %q", gotRev, want)
	}

	// Embedded SGR reset (\x1b[0m) inside selected span must re-assert \x1b[7m
	hl := applySelectionHighlight(content, sel)
	if !strings.Contains(hl, "\x1b[0m\x1b[7m") {
		t.Errorf("expected embedded reset to re-assert reverse highlight:\n%q", hl)
	}
	// Empty single-cell click returns empty text and unchanged content
	empty := textSelection{active: true, startRow: 1, startCol: 2, endRow: 1, endCol: 2}
	if !empty.isEmpty() || extractSelectionText(content, empty) != "" {
		t.Errorf("single-cell selection should be empty")
	}
}

func TestChatModelAsyncMessagesCancel400AndEntryCache(t *testing.T) {
	cfg := config.Default()
	repo := initRepo(t)
	snap, err := git.CollectRepoSnapshot(repo)
	if err != nil {
		t.Fatal(err)
	}
	m := newChatModel(cfg, snap, "gpt-5.4", "high")

	// 1. Stale gitExecDoneMsg ignored; matching reqID records entry and history
	m.reqID = 5
	m.mode = modeRunningGit
	next, _ := m.Update(gitExecDoneMsg{reqID: 99, cmdDisplay: "git status", output: "stale"})
	m = next.(chatModel)
	if m.mode != modeRunningGit || len(m.entries) != 0 {
		t.Fatalf("stale gitExecDoneMsg should be ignored")
	}
	next, _ = m.Update(gitExecDoneMsg{
		reqID: 5, cmdDisplay: "git status", output: "On branch main\n",
		exitCode: 0, snap: snap, finishedAt: time.Now(), elapsed: 20 * time.Millisecond,
	})
	m = next.(chatModel)
	if m.mode != modeInput || len(m.entries) != 1 || m.entries[0].Kind != entryGit {
		t.Fatalf("gitExecDoneMsg state = mode:%v entries:%d", m.mode, len(m.entries))
	}
	// Per-entry render cache must be populated after refreshViewport
	if m.entries[0].renderedCache == "" || m.entries[0].renderedWidth != m.width {
		t.Errorf("expected entry render cache to be populated")
	}

	// 2. interactiveGitDoneMsg records interactive git entry
	m.mode = modeRunningGit
	next, _ = m.Update(interactiveGitDoneMsg{
		cmdDisplay: "git commit", err: errors.New("aborted"), snap: snap,
		finishedAt: time.Now(), elapsed: time.Second,
	})
	m = next.(chatModel)
	if m.mode != modeInput || len(m.entries) != 2 || !m.entries[1].Interactive || m.entries[1].ExitCode != 1 {
		t.Fatalf("interactiveGitDoneMsg unexpected entry: %+v", m.entries[1])
	}

	// 3. modelsLoadedMsg failure logs error and returns to modeInput; success opens picker
	m.reqID = 7
	m.mode = modeLoadingModels
	next, _ = m.Update(modelsLoadedMsg{reqID: 7, err: errors.New("timeout")})
	m = next.(chatModel)
	if m.mode != modeInput || m.entries[len(m.entries)-1].Kind != entryError {
		t.Fatalf("modelsLoadedMsg error unexpected state: mode=%v", m.mode)
	}
	m.reqID = 8
	m.mode = modeLoadingModels
	next, _ = m.Update(modelsLoadedMsg{reqID: 8, models: []string{"a", "gpt-5.4", "b"}})
	m = next.(chatModel)
	if m.mode != modeModelPicker || m.modelCursor != 1 {
		t.Fatalf("modelsLoadedMsg success mode=%v cursor=%d", m.mode, m.modelCursor)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(chatModel)

	// 4. streamDoneMsg canceled with partial output preserves partial assistant reply
	m.reqID = 9
	m.mode = modeStreaming
	m.streamBuf = &strings.Builder{}
	m.streamBuf.WriteString("partial answer")
	next, _ = m.Update(streamDoneMsg{reqID: 9, err: context.Canceled, finishedAt: time.Now(), elapsed: time.Second})
	m = next.(chatModel)
	last := m.entries[len(m.entries)-1]
	if last.Kind != entryAssistant || !last.Cancelled || last.Text != "partial answer" {
		t.Fatalf("canceled partial entry = %+v", last)
	}

	// 5. streamDoneMsg HTTP 400 while activeEffort != off appends /effort off hint
	m.reqID = 10
	m.mode = modeStreaming
	next, _ = m.Update(streamDoneMsg{reqID: 10, err: errors.New("provider returned 400 Bad Request")})
	m = next.(chatModel)
	errEntry := m.entries[len(m.entries)-1]
	if errEntry.Kind != entryError || !strings.Contains(errEntry.Text, "/effort off") {
		t.Fatalf("expected /effort off hint on 400 error, got %q", errEntry.Text)
	}

	// 6. Scroll keys PgUp/Ctrl+U, Ctrl+F, Alt+Up/Down, Ctrl+G keep exact full-screen height
	next, _ = m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	m = next.(chatModel)
	for _, k := range []tea.KeyMsg{
		{Type: tea.KeyCtrlU},
		{Type: tea.KeyCtrlF},
		{Type: tea.KeyUp, Alt: true},
		{Type: tea.KeyDown, Alt: true},
		{Type: tea.KeyCtrlG},
	} {
		next, _ = m.Update(k)
		m = next.(chatModel)
		if lines := strings.Count(m.View(), "\n") + 1; lines != 24 {
			t.Errorf("after key %v View lines = %d, want 24", k, lines)
		}
	}
}
