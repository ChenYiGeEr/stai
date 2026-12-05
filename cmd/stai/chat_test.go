package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	} {
		if dangerousGitReason(cmd) == "" {
			t.Errorf("expected %v to be flagged dangerous", cmd)
		}
	}
	for _, safe := range [][]string{
		{"status"},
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
	m := newChatModel(cfg, snap, "model-default")

	// 1. /model switches activeModel and persists to chat-state.json
	next, _ := m.dispatchInput("/model model-A")
	m = next.(chatModel)
	if m.activeModel != "model-A" {
		t.Fatalf("activeModel = %q, want model-A", m.activeModel)
	}
	if st := config.LoadChatState(); st.LastModel != "model-A" {
		t.Fatalf("persisted LastModel = %q, want model-A", st.LastModel)
	}
	// Status bar View must show current model
	if !strings.Contains(m.View(), "model-A") {
		t.Errorf("View missing active model:\n%s", m.View())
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
	m := newChatModel(cfg, snap, "demo-model")
	m.mode = modeStreaming
	m.reqID = 1
	m.streamCh = make(chan tea.Msg, 4)

	// Bubble Tea copies chatModel by value across Update calls; writing two
	// consecutive streaming chunks must not panic with strings.Builder copy check.
	next, _ := m.Update(streamChunkMsg{reqID: 1, delta: "Try "})
	m = next.(chatModel)
	next, _ = m.Update(streamChunkMsg{reqID: 1, delta: "`git revert HEAD`"})
	m = next.(chatModel)
	if !strings.Contains(m.View(), "Try `git revert HEAD`") {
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
