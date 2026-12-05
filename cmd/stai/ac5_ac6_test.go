package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func TestFixture_hook_never_apply_fixes(t *testing.T) {
	pkgDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repo := newHookRepo(t)
	keep := mustReadFile(t, filepath.Join(repo, "keep.txt"))
	staged := mustReadFile(t, filepath.Join(repo, "staged.txt"))
	index := mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index"))
	beforeCalls := applyFixesCalls

	var mode string
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if mode == "ai-error" {
			http.Error(w, "provider down", http.StatusInternalServerError)
			return
		}
		body, err := os.ReadFile(filepath.Join(pkgDir, "testdata", "hook-never-apply-fixes", mode+".txt"))
		if err != nil {
			t.Errorf("reply %s: %v", mode, err)
			http.Error(w, "missing reply", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": string(body)}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)
	t.Setenv("STAI_MODEL", "test-model")
	t.Setenv("STAI_API_KEY", "test")
	t.Setenv("STAI_LANG", "zh-CN")
	t.Setenv("STAI_REVIEW_DETERMINISTIC", "false")
	t.Setenv("STAI_REVIEW_CACHE", "0")
	t.Setenv("STAI_REVIEW_SEED", "0")
	t.Setenv("STAI_REVIEW_VALIDATE_LOCATIONS", "false")

	seq := mustReadFile(t, filepath.Join("testdata", "hook-never-apply-fixes", "sequence.txt"))
	for _, line := range strings.Split(strings.TrimSpace(string(seq)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 5 {
			t.Fatalf("bad sequence line %q", line)
		}
		hook, suggest, strict, reply, wantExit := fields[0], fields[1] == "on", fields[2] == "on", fields[3], atoiField(t, fields[4])
		writeHookConfig(t, repo, suggest, strict)
		mode = reply
		hits = 0
		var code int
		stderr := captureStderr(t, func() {
			withRepo(t, repo, func() {
				switch hook {
				case "pre-commit":
					code = hookPreCommit()
				case "pre-push":
					code = hookPrePush()
				default:
					t.Fatalf("unknown hook %s", hook)
				}
			})
		})
		if code != wantExit {
			t.Fatalf("%s: exit %d, want %d\n%s", line, code, wantExit, stderr)
		}
		if !strict && hits != 0 {
			t.Fatalf("%s: strict off still called the model (%d)", line, hits)
		}
		if strings.Contains(stderr, "apply-fixes") {
			t.Fatalf("%s printed apply-fixes\n%s", line, stderr)
		}
		if strings.Contains(string(mustReadFile(t, filepath.Join(repo, "keep.txt"))), "APPLIED-BY-HOOK") ||
			strings.Contains(string(mustReadFile(t, filepath.Join(repo, "staged.txt"))), "APPLIED-BY-HOOK") {
			t.Fatalf("%s wrote a patch into a reviewed file", line)
		}
		if !bytes.Equal(mustReadFile(t, filepath.Join(repo, "keep.txt")), keep) ||
			!bytes.Equal(mustReadFile(t, filepath.Join(repo, "staged.txt")), staged) ||
			!bytes.Equal(mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index")), index) {
			t.Fatalf("%s changed worktree or index", line)
		}
		if _, err := os.Stat(filepath.Join(gitDirOf(t, repo), "stai-review-fixes.json")); !os.IsNotExist(err) {
			t.Fatalf("%s wrote the review manifest", line)
		}
		if reply == "ai-error" && strict && !strings.Contains(stderr, "as-is") {
			t.Fatalf("%s: AI failure did not pass through\n%s", line, stderr)
		}
		if reply == "high" && strict && hook == "pre-commit" && !strings.Contains(stderr, i18n.T("review_blocked_commit")) {
			t.Fatalf("%s: high finding did not block\n%s", line, stderr)
		}
		if reply == "medium" && strict && strings.Contains(stderr, i18n.T("review_blocked_commit")) {
			t.Fatalf("%s: medium blocked the hook\n%s", line, stderr)
		}
	}
	if applyFixesCalls != beforeCalls {
		t.Fatalf("hooks invoked apply-fixes (%d -> %d)", beforeCalls, applyFixesCalls)
	}
}

func TestFixture_apply_fixes_no_tty(t *testing.T) {
	restoreTTY := stdinIsTTY
	t.Cleanup(func() { stdinIsTTY = restoreTTY })
	opened := false
	restoreTerm := launchMergetoolTerminal
	t.Cleanup(func() { launchMergetoolTerminal = restoreTerm })
	launchMergetoolTerminal = func(context.Context, string, string, string, string) (int, error) {
		opened = true
		return 1, os.ErrClosed
	}
	repo := initApplyRepoFrom(t, "apply-fixes-no-tty/keep.txt")
	installManifest(t, repo, "apply-fixes-no-tty/manifest.json")
	keep := mustReadFile(t, filepath.Join(repo, "keep.txt"))
	index := mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index"))
	keys := mustReadFile(t, filepath.Join("testdata", "apply-fixes-no-tty", "keys.txt"))
	wantExit := atoiField(t, strings.TrimSpace(string(mustReadFile(t, filepath.Join("testdata", "apply-fixes-no-tty", "exit.txt")))))
	t.Setenv("STAI_LANG", "zh-CN")
	var stdout, stderr bytes.Buffer
	code := runApplyFixes([]string{repo}, bytes.NewReader(keys), &stdout, &stderr)
	if code != wantExit {
		t.Fatalf("exit %d, want %d\n%s", code, wantExit, stdout.String())
	}
	if !strings.Contains(stdout.String(), i18n.T("apply_fixes_no_tty")) {
		t.Fatalf("missing no-tty reason\n%s", stdout.String())
	}
	if opened {
		t.Fatal("apply-fixes opened a terminal")
	}
	if !bytes.Equal(mustReadFile(t, filepath.Join(repo, "keep.txt")), keep) ||
		!bytes.Equal(mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index")), index) ||
		strings.Contains(string(mustReadFile(t, filepath.Join(repo, "keep.txt"))), "APPLIED-NOT-TTY") {
		t.Fatal("no-tty apply-fixes changed the repo")
	}
	stdout.Reset()
	code = runApplyFixes([]string{"--dry-run", repo}, bytes.NewReader(keys), &stdout, &stderr)
	if code != 1 || opened || !bytes.Equal(mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index")), index) {
		t.Fatalf("dry-run without a TTY wrote or continued: %d opened=%v\n%s", code, opened, stdout.String())
	}
}

func TestFixture_apply_fixes_missing_manifest(t *testing.T) {
	restoreTTY := stdinIsTTY
	t.Cleanup(func() { stdinIsTTY = restoreTTY })
	stdinIsTTY = func(io.Reader) bool { return true }
	wantExit := atoiField(t, strings.TrimSpace(string(mustReadFile(t, filepath.Join("testdata", "apply-fixes-missing-manifest", "exit.txt")))))
	t.Setenv("STAI_LANG", "zh-CN")

	t.Run("missing", func(t *testing.T) {
		repo := initApplyRepoFrom(t, "apply-fixes-missing-manifest/keep.txt")
		assertApplyFixesRejected(t, repo, nil, wantExit, i18n.T("apply_fixes_manifest_missing", ".git/stai-review-fixes.json"))
	})
	t.Run("empty", func(t *testing.T) {
		repo := initApplyRepoFrom(t, "apply-fixes-missing-manifest/keep.txt")
		installManifest(t, repo, "apply-fixes-missing-manifest/empty.json")
		assertApplyFixesRejected(t, repo, []byte("a\n"), wantExit, i18n.T("apply_fixes_none"))
	})
	t.Run("not-a-diff", func(t *testing.T) {
		repo := initApplyRepoFrom(t, "apply-fixes-missing-manifest/keep.txt")
		installManifest(t, repo, "apply-fixes-missing-manifest/sentence.json")
		assertApplyFixesRejected(t, repo, []byte("a\n"), wantExit, i18n.T("apply_fixes_none"))
	})
}

func TestFixture_review_json_compat(t *testing.T) {
	repo := newReviewRepo(t, true)
	body, _ := runReviewCmd(t, repo, []string{"-format", "json", repo}, readReply(t, "review-json-compat/reply.txt"))
	if !strings.Contains(body, `"patch"`) {
		t.Fatalf("json did not add patch\n%s", body)
	}
	var old oldReviewJSON
	if err := json.Unmarshal([]byte(body), &old); err != nil {
		t.Fatalf("old parser failed: %v\n%s", err, body)
	}
	if !old.Complete || old.Error != "" || len(old.Findings) != 2 {
		t.Fatalf("old view = %+v", old)
	}
	var sawFix, sawPlain bool
	for _, f := range old.Findings {
		if f.Severity == "" || f.Location == "" || f.Message == "" || f.SuggestedFix == "" {
			t.Fatalf("old field missing: %+v", f)
		}
		if f.SuggestedFix == "ADOPT-ME" {
			sawFix = true
		}
		if f.SuggestedFix == "ONLY-ONE-LINE" {
			sawPlain = true
		}
	}
	if !sawFix || !sawPlain {
		t.Fatalf("suggestions not parsed by the old struct: %+v", old.Findings)
	}
}

func TestFixture_mcp_tools_no_write(t *testing.T) {
	repo := newReviewRepo(t, true)
	t.Setenv("STAI_LANG", "zh-CN")
	t.Setenv("STAI_MODEL", "test-model")
	t.Setenv("STAI_API_KEY", "test")
	t.Setenv("STAI_REVIEW_DETERMINISTIC", "false")
	t.Setenv("STAI_REVIEW_CACHE", "0")
	t.Setenv("STAI_REVIEW_SEED", "0")
	t.Setenv("STAI_REVIEW_VALIDATE_LOCATIONS", "false")
	reply := readReply(t, "mcp-tools-no-write/reply.txt")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"role":    "assistant",
				"content": reply,
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	var cfgLoaded bool
	var listOut bytes.Buffer
	withRepo(t, repo, func() {
		cfg := loadConfig()
		cfgLoaded = true
		w := bufio.NewWriter(&listOut)
		if err := handleMCPLine(cfg, context.Background(), w, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); err != nil {
			t.Fatal(err)
		}
	})
	if !cfgLoaded {
		t.Fatal("config not loaded")
	}
	var listed struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Annotations struct {
					ReadOnlyHint    bool `json:"readOnlyHint"`
					DestructiveHint bool `json:"destructiveHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listOut.Bytes(), &listed); err != nil {
		t.Fatalf("tools/list: %v\n%s", err, listOut.String())
	}
	wantTools := []string{"review_diff", "generate_commit_message", "generate_pr_description", "explain_file"}
	if len(listed.Result.Tools) != len(wantTools) {
		t.Fatalf("tools = %+v, want %v", listed.Result.Tools, wantTools)
	}
	for i, want := range wantTools {
		tool := listed.Result.Tools[i]
		if tool.Name != want {
			t.Fatalf("tools[%d] = %q, want %q", i, tool.Name, want)
		}
		if !tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint {
			t.Fatalf("tool %q annotations = %+v, want readOnlyHint=true destructiveHint=false", tool.Name, tool.Annotations)
		}
	}
	forbidden := strings.Split(strings.TrimSpace(string(mustReadFile(t, filepath.Join("testdata", "mcp-tools-no-write", "forbidden.txt")))), "\n")
	for _, tool := range listed.Result.Tools {
		blob := tool.Name + "\n" + tool.Description
		for _, bad := range forbidden {
			if strings.Contains(blob, bad) {
				t.Fatalf("tool list exposes %q in %s", bad, tool.Name)
			}
		}
	}

	keep := mustReadFile(t, filepath.Join(repo, "keep.txt"))
	index := mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index"))
	var callOut bytes.Buffer
	withRepo(t, repo, func() {
		cfg := loadConfig()
		w := bufio.NewWriter(&callOut)
		req := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"review_diff","arguments":{"repo_dir":"` + repo + `"}}}`
		if err := handleMCPLine(cfg, context.Background(), w, req); err != nil {
			t.Fatal(err)
		}
	})
	if !bytes.Equal(mustReadFile(t, filepath.Join(repo, "keep.txt")), keep) ||
		!bytes.Equal(mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index")), index) {
		t.Fatal("review_diff wrote the worktree or index")
	}
	if _, err := os.Stat(filepath.Join(gitDirOf(t, repo), "stai-review-fixes.json")); !os.IsNotExist(err) {
		t.Fatal("review_diff wrote the fix manifest")
	}
	var call struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(callOut.Bytes(), &call); err != nil {
		t.Fatalf("tools/call: %v\n%s", err, callOut.String())
	}
	if call.Result.IsError || len(call.Result.Content) != 1 {
		t.Fatalf("review_diff result = %+v", call.Result)
	}
	var old oldReviewJSON
	if err := json.Unmarshal([]byte(call.Result.Content[0].Text), &old); err != nil {
		t.Fatalf("old parser failed on review_diff: %v\n%s", err, call.Result.Content[0].Text)
	}
	if !old.Complete || len(old.Findings) == 0 || old.Findings[0].Severity == "" || old.Findings[0].Message == "" {
		t.Fatalf("review_diff old fields = %+v", old)
	}
}

type oldReviewJSON struct {
	Complete bool   `json:"complete"`
	Error    string `json:"error,omitempty"`
	Findings []struct {
		Severity     string `json:"severity"`
		Location     string `json:"location"`
		Message      string `json:"message"`
		SuggestedFix string `json:"suggested_fix"`
	} `json:"findings"`
}

func newHookRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	neutralGitEnv(t)
	git := gitIn(t, repo)
	git("init", "-q", "-b", "main")
	git("config", "user.email", "stai-test@example.com")
	git("config", "user.name", "stai-test")
	git("config", "core.autocrlf", "false")
	git("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("alpha\nbefore\nomega\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "keep.txt")
	git("commit", "-q", "-m", "init")
	git("checkout", "-q", "-b", "topic")
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), mustReadFile(t, filepath.Join("testdata", "hook-never-apply-fixes", "keep.txt")), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "keep.txt")
	git("commit", "-q", "-m", "topic")
	if err := os.WriteFile(filepath.Join(repo, "staged.txt"), mustReadFile(t, filepath.Join("testdata", "hook-never-apply-fixes", "staged.txt")), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "staged.txt")
	return repo
}

func writeHookConfig(t *testing.T, repo string, suggest, strict bool) {
	t.Helper()
	b := func(v bool) string {
		if v {
			return "true"
		}
		return "false"
	}
	logPath := filepath.Join(t.TempDir(), "hook.log")
	toml := "auto_apply = true\n\n[review]\nstrict = " + b(strict) + "\nsuggest_fixes = " + b(suggest) + "\nvalidate_locations = false\ndeterministic = false\ncache = false\nseed = false\n\n[pre_push]\nbase_ref = \"main\"\nstrict = " + b(strict) + "\n\n[log]\npath = \"" + logPath + "\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".stai.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initApplyRepoFrom(t *testing.T, rel string) string {
	t.Helper()
	repo := t.TempDir()
	neutralGitEnv(t)
	git := gitIn(t, repo)
	git("init", "-q", "-b", "main")
	git("config", "user.email", "stai-test@example.com")
	git("config", "user.name", "stai-test")
	git("config", "core.autocrlf", "false")
	body := mustReadFile(t, filepath.Join("testdata", rel))
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "keep.txt")
	git("commit", "-q", "-m", "init")
	return repo
}

func installManifest(t *testing.T, repo, rel string) {
	t.Helper()
	body := mustReadFile(t, filepath.Join("testdata", rel))
	if err := os.WriteFile(filepath.Join(gitDirOf(t, repo), "stai-review-fixes.json"), body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertApplyFixesRejected(t *testing.T, repo string, keys []byte, want int, reason string) {
	t.Helper()
	keep := mustReadFile(t, filepath.Join(repo, "keep.txt"))
	index := mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index"))
	var stdout, stderr bytes.Buffer
	code := runApplyFixes([]string{repo}, bytes.NewReader(keys), &stdout, &stderr)
	if code != want || !strings.Contains(stdout.String(), reason) {
		t.Fatalf("exit %d want %d\nstdout %s", code, want, stdout.String())
	}
	if !bytes.Equal(mustReadFile(t, filepath.Join(repo, "keep.txt")), keep) ||
		!bytes.Equal(mustReadFile(t, filepath.Join(gitDirOf(t, repo), "index")), index) {
		t.Fatal("rejected apply-fixes changed the repo")
	}
}

func atoiField(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func neutralGitEnv(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func gitIn(t *testing.T, repo string) func(...string) {
	return func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %s", args, out)
		}
	}
}

func gitDirOf(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func withRepo(t *testing.T, repo string, fn func()) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	fn()
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	fn()
	_ = w.Close()
	os.Stderr = old
	return <-done
}
