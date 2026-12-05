package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func TestCmdPRWithTemplateAndEmpty(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	// Base commit with PR template and repo config pointing base_ref = "main"
	if err := os.MkdirAll(filepath.Join(repo, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, ".github/pull_request_template.md", "## Background\n\n## Changes\n")
	writeRepoFile(t, repo, ".stai.toml", "[pre_push]\nbase_ref = \"main\"\n")
	writeRepoFile(t, repo, "main.go", "package main\nfunc main() {}\n")
	gitRunDir(t, repo, "add", ".")
	gitRunDir(t, repo, "commit", "-m", "chore: init")

	// Empty ahead case: stays on main, prints ahead_none and exits 0 without calling model
	stderr := pipeStderr(t)
	t.Setenv("STAI_BASE_URL", "http://127.0.0.1:1")
	if code := runExit(func() { cmdPR([]string{repo}) }); code != 0 {
		t.Fatalf("cmdPR empty ahead exit = %d", code)
	}
	if !strings.Contains(stderr.String(), "main") {
		t.Errorf("expected base_ref in empty-ahead stderr, got %q", stderr.String())
	}

	// Feature branch with one commit
	gitRunDir(t, repo, "checkout", "-b", "feat-pr")
	writeRepoFile(t, repo, "main.go", "package main\nfunc main() { println(\"ok\") }\n")
	gitRunDir(t, repo, "add", "main.go")
	gitRunDir(t, repo, "commit", "-m", "feat: print ok")

	var (
		mu         sync.Mutex
		seenPrompt string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		if len(req.Messages) > 1 {
			seenPrompt = req.Messages[1].Content
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"role":    "assistant",
				"content": "feat(main): 打印启动状态\n\n## Background\n打印启动提示。\n\n## Changes\n- 更新 main.go",
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	copied := stubClipboard(t)
	notes := captureNotes(t)
	out := pipeStdout(t)
	if code := runExit(func() { cmdPR([]string{repo}) }); code != 0 {
		t.Fatalf("cmdPR exit = %d, out=%s", code, out.String())
	}
	mu.Lock()
	prompt := seenPrompt
	mu.Unlock()
	if !strings.Contains(prompt, "## Background") {
		t.Errorf("PR template not included in prompt:\n%s", prompt)
	}
	if !strings.Contains(*copied, "feat(main): 打印启动状态") || !strings.Contains(*copied, "## Background") {
		t.Errorf("clipboard = %q", *copied)
	}
	if len(*notes) != 1 || (*notes)[0].Subtitle != "feat(main): 打印启动状态" {
		t.Errorf("unexpected notes: %+v", *notes)
	}
}

func TestCmdSplitAndChangelog(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	writeRepoFile(t, repo, "a.go", "package main\n")
	gitRunDir(t, repo, "add", "a.go")
	gitRunDir(t, repo, "commit", "-m", "chore: init")
	gitRunDir(t, repo, "tag", "v0.1.0")

	writeRepoFile(t, repo, "b.go", "package main\nfunc b() {}\n")
	gitRunDir(t, repo, "add", "b.go")
	gitRunDir(t, repo, "commit", "-m", "feat: add b")

	// Empty staged diff -> cmdSplit exits 1
	stderr := pipeStderr(t)
	if code := runExit(func() { cmdSplit([]string{"-repo", repo}) }); code != 1 {
		t.Fatalf("cmdSplit empty staged exit = %d, want 1 (stderr: %s)", code, stderr.String())
	}

	// Stage a change for cmdSplit
	writeRepoFile(t, repo, "c.go", "package main\nfunc c() {}\n")
	gitRunDir(t, repo, "add", "c.go")

	var (
		mu      sync.Mutex
		prompts []string
		reply   string
	)
	setReply := func(s string) {
		mu.Lock()
		reply = s
		mu.Unlock()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		if len(req.Messages) > 1 {
			prompts = append(prompts, req.Messages[1].Content)
		}
		resp := reply
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"role":    "assistant",
				"content": resp,
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	copied := stubClipboard(t)
	notes := captureNotes(t)

	// cmdSplit happy path
	setReply("1. feat: add c\n- c.go")
	_ = pipeStdout(t)
	if code := runExit(func() { cmdSplit([]string{"-repo", repo}) }); code != 0 {
		t.Fatalf("cmdSplit exit = %d", code)
	}
	if !strings.Contains(*copied, "feat: add c") {
		t.Errorf("split clipboard = %q", *copied)
	}

	// cmdChangelog in English checks bilingual prompt header
	t.Setenv("STAI_LANG", "en")
	setReply("## Features\n- add b")
	_ = pipeStdout(t)
	if code := runExit(func() { cmdChangelog([]string{"-repo", repo}) }); code != 0 {
		t.Fatalf("cmdChangelog exit = %d", code)
	}
	if !strings.Contains(*copied, "add b") {
		t.Errorf("changelog clipboard = %q", *copied)
	}
	mu.Lock()
	lastPrompt := prompts[len(prompts)-1]
	mu.Unlock()
	if !strings.Contains(lastPrompt, "Range: v0.1.0..HEAD") {
		t.Errorf("expected English changelog header, got:\n%s", lastPrompt)
	}
	if len(*notes) != 2 {
		t.Errorf("expected 2 notifications, got %d", len(*notes))
	}
}

func TestCmdUninstallPreservesUserHooks(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	logFile := filepath.Join(t.TempDir(), "stai.log")
	if err := os.WriteFile(logFile, []byte("log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(home, ".config", "stai")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("[log]\npath = \""+filepath.ToSlash(logFile)+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	chdir(t, repo)

	hooksDir := filepath.Join(repo, ".git", "hooks")
	staiHook := filepath.Join(hooksDir, "pre-commit")
	userHook := filepath.Join(hooksDir, "pre-push")
	if err := os.WriteFile(staiHook, []byte("#!/bin/sh\n# "+staiHookMarker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userHook, []byte("#!/bin/sh\n# custom user hook\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	out := pipeStdout(t)
	if code := runExit(func() { cmdUninstall([]string{"-no-sourcetree"}) }); code != 0 {
		t.Fatalf("cmdUninstall exit = %d, out=%s", code, out.String())
	}
	if _, err := os.Stat(staiHook); !os.IsNotExist(err) {
		t.Errorf("stai-owned pre-commit hook should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(userHook); err != nil {
		t.Errorf("user-owned pre-push hook should be preserved: %v", err)
	}
	if _, err := os.Stat(logFile); !os.IsNotExist(err) {
		t.Errorf("log file should be removed on uninstall, stat err = %v", err)
	}
}

func TestRunInstallWizardFlows(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"id": "model-alpha"}, {"id": "model-beta"}},
		})
	}))
	defer srv.Close()

	t.Run("complete_wizard_writes_0600_config", func(t *testing.T) {
		home := isolateHome(t)
		_ = pipeStdout(t)
		// 1) lang=2 (en), 2) base_url=srv.URL, 3) api_key="", 4) model=2 (model-beta),
		// 5) actions="1,2", 6) confirm=y
		withWizardInput(t, "2\n"+srv.URL+"\n\n2\n1,2\ny\n")
		cfg, actions, err := runInstallWizard(false)
		if err != nil {
			t.Fatalf("runInstallWizard: %v", err)
		}
		if cfg.Global.Lang != "en" || cfg.Provider.Model != "model-beta" || len(actions) != 2 {
			t.Fatalf("unexpected wizard output: lang=%q model=%q actions=%d", cfg.Global.Lang, cfg.Provider.Model, len(actions))
		}
		info, err := os.Stat(filepath.Join(home, ".config", "stai", "config.toml"))
		if err != nil {
			t.Fatalf("config file not written: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("config perm = %o, want 0600", perm)
		}
	})

	t.Run("cancel_wizard_leaves_no_file", func(t *testing.T) {
		home := isolateHome(t)
		_ = pipeStdout(t)
		withWizardInput(t, "1\n"+srv.URL+"\n\n1\nn\n")
		_, _, err := runInstallWizard(true)
		if !errors.Is(err, errWizardCancelled) {
			t.Fatalf("err = %v, want errWizardCancelled", err)
		}
		if _, statErr := os.Stat(filepath.Join(home, ".config", "stai", "config.toml")); !os.IsNotExist(statErr) {
			t.Errorf("cancelled wizard should not write config file")
		}
	})
}

func TestReadRepoTextFileLimits(t *testing.T) {
	repo := initRepo(t)
	writeRepoFile(t, repo, "ok.txt", "hello\n")
	rel, data, err := readRepoTextFile("ok.txt", repo, 100)
	if err != nil || rel != "ok.txt" || string(data) != "hello\n" {
		t.Fatalf("readRepoTextFile ok = (%q, %q, %v)", rel, string(data), err)
	}

	writeRepoFile(t, repo, "big.txt", strings.Repeat("a", 200))
	if _, _, err := readRepoTextFile("big.txt", repo, 100); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("expected size limit error, got %v", err)
	}

	if err := os.WriteFile(filepath.Join(repo, "bin.dat"), []byte{0xff, 0xfe, 0x00, 0x01}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readRepoTextFile("bin.dat", repo, 100); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Errorf("expected UTF-8 error, got %v", err)
	}
	_ = config.Default()
	_ = i18n.Current()
}
