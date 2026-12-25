package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func initReviewRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=stai", "GIT_AUTHOR_EMAIL=test@example.test",
			"GIT_COMMITTER_NAME=stai", "GIT_COMMITTER_EMAIL=test@example.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.test")
	run("config", "user.name", "stai")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\nfunc Hello() string { return \"staged\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go")
	run("commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\nfunc Hello() string { return \"staged-change\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\nfunc Hello() string { return \"worktree-only\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGenerateReviewAgentOffOmitsTools(t *testing.T) {
	var sawTools atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		if len(req.Tools) > 0 {
			sawTools.Store(true)
		}
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: []byte("diff --git a/app.go b/app.go\n+line"), Retries: 0, Agent: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sawTools.Load() {
		t.Fatal("agent=false request must not carry tools")
	}
}

func TestGenerateReviewAgentReadsIndexAndUsesTools(t *testing.T) {
	dir := initReviewRepo(t)
	var calls atomic.Int32
	var sawIndex atomic.Bool
	var sawWorktree atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		n := calls.Add(1)
		if n == 1 {
			if len(req.Tools) != 4 {
				t.Errorf("tools = %d, want 4", len(req.Tools))
			}
			json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role":    "assistant",
					"content": "",
					"tool_calls": []any{map[string]any{
						"id":   "call_1",
						"type": "function",
						"function": map[string]any{
							"name":      "file_read",
							"arguments": `{"path":"app.go"}`,
						},
					}},
				}}},
			})
			return
		}
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "staged-change") {
				sawIndex.Store(true)
			}
			if strings.Contains(m.Content, "worktree-only") {
				sawWorktree.Store(true)
			}
		}
		json.NewEncoder(w).Encode(reply("[low] app.go:2 - check return value"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          []byte("diff --git a/app.go b/app.go\n--- a/app.go\n+++ b/app.go\n@@ -1,2 +1,2 @@\n package app\n-func Hello() string { return \"staged\" }\n+func Hello() string { return \"staged-change\" }\n"),
		Retries:       0,
		Agent:         true,
		MaxToolRounds: 16,
		RepoRoot:      dir,
		SnapshotKind:  "index",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawIndex.Load() {
		t.Fatal("agent file_read did not return index content")
	}
	if sawWorktree.Load() {
		t.Fatal("staged review leaked unstaged worktree content")
	}
	if len(findings) != 1 || findings[0].Severity != "low" {
		t.Fatalf("findings = %+v", findings)
	}
}

func TestGenerateReviewAgentFallbackWhenToolsRejected(t *testing.T) {
	dir := initReviewRepo(t)
	var calls atomic.Int32
	var logs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		n := calls.Add(1)
		if len(req.Tools) > 0 {
			http.Error(w, `{"error":{"message":"tools are not supported"}}`, http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(reply("OK"))
		_ = n
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.Logf = func(format string, args ...any) {
		logs = append(logs, format)
	}
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:         []byte("diff --git a/app.go b/app.go\n+line"),
		Agent:        true,
		RepoRoot:     dir,
		SnapshotKind: "index",
		Logf: func(format string, args ...any) {
			logs = append(logs, format)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "falling back to single-shot") {
		t.Fatalf("missing fallback log: %v", logs)
	}
	if calls.Load() < 2 {
		t.Fatalf("expected tools request plus single-shot fallback, calls=%d", calls.Load())
	}
}

func TestReviewToolsSemanticsAndSafety(t *testing.T) {
	dir := initReviewRepo(t)
	rt := reviewToolRuntime{
		tree:   ReviewParams{RepoRoot: dir, SnapshotKind: "index"}.reviewTree(),
		diff:   []byte("diff --git a/app.go b/app.go\n--- a/app.go\n+++ b/app.go\n@@ -1 +1 @@\n-old\n+new\n"),
		redact: true,
	}
	got := rt.execute("file_read", json.RawMessage(`{"path":"app.go","start_line":1,"end_line":1}`))
	if !strings.Contains(got, "package app") {
		t.Fatalf("file_read = %q", got)
	}
	got = rt.execute("file_read_diff", json.RawMessage(`{"path":"app.go"}`))
	if !strings.Contains(got, "diff --git a/app.go") {
		t.Fatalf("file_read_diff = %q", got)
	}
	got = rt.execute("file_read_diff", json.RawMessage(`{"path":"missing.go"}`))
	if !strings.Contains(got, "not in the current review diff") {
		t.Fatalf("missing diff path = %q", got)
	}
	got = rt.execute("file_find", json.RawMessage(`{"pattern":"*.go"}`))
	if !strings.Contains(got, "app.go") {
		t.Fatalf("file_find = %q", got)
	}
	for i := 0; i < 51; i++ {
		name := filepath.Join(dir, "f"+strconv.Itoa(i)+".txt")
		if err := os.WriteFile(name, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	add := exec.Command("git", "-C", dir, "add", ".")
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	got = rt.execute("file_find", json.RawMessage(`{"pattern":"*.txt"}`))
	if !strings.Contains(got, "truncated") {
		t.Fatalf("file_find should cap at 50: %q", got)
	}
	got = rt.execute("code_search", json.RawMessage(`{"query":"Hello"}`))
	if !strings.Contains(got, "app.go") {
		t.Fatalf("code_search = %q", got)
	}
	got = rt.execute("code_search", json.RawMessage(`{"query":""}`))
	if !strings.Contains(got, "error:") {
		t.Fatalf("empty query = %q", got)
	}
	got = rt.execute("file_read", json.RawMessage(`{"path":"../app.go"}`))
	if !strings.Contains(got, "error:") {
		t.Fatalf("escape path = %q", got)
	}

	secret := "ghp_abcdefghijklmnopqrstuvwxyz1234"
	prepared := prepareToolResult("token "+secret, true, nil)
	if strings.Contains(prepared, secret) {
		t.Fatal("secret leaked into tool result")
	}
	long := strings.Repeat("a", reviewToolResultMax+50)
	prepared = prepareToolResult(long, false, nil)
	if !strings.Contains(prepared, "truncated") {
		t.Fatal("expected 32 KiB truncation note")
	}
}

func TestMakeReviewCacheKeyIncludesAgent(t *testing.T) {
	off := MakeReviewCacheKey([]byte("d"), "m", "http://x", 0, nil, false, false, "en", true, true, 10, 0, false, nil, false)
	on := MakeReviewCacheKeyAgent([]byte("d"), "m", "http://x", 0, nil, false, false, "en", true, true, 10, 0, false, nil, false, true, 16, "index", "")
	if off == on {
		t.Fatal("agent flag must change the cache key")
	}
}

func TestGenerateReviewAgentMaxRoundsStillFinishes(t *testing.T) {
	dir := initReviewRepo(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		n := calls.Add(1)
		if len(req.Tools) > 0 && n < 4 {
			json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{map[string]any{
						"id":   "call_n",
						"type": "function",
						"function": map[string]any{
							"name":      "file_find",
							"arguments": `{"pattern":"*.go"}`,
						},
					}},
				}}},
			})
			return
		}
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          []byte("diff --git a/app.go b/app.go\n+line"),
		Agent:         true,
		MaxToolRounds: 1,
		RepoRoot:      dir,
		SnapshotKind:  "index",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v", findings)
	}
}

func TestReviewTreeHEADDoesNotReadWorktree(t *testing.T) {
	dir := initReviewRepo(t)
	rt := reviewToolRuntime{tree: ReviewParams{RepoRoot: dir, SnapshotKind: "head"}.reviewTree()}
	got := rt.execute("file_read", json.RawMessage(`{"path":"app.go"}`))
	if strings.Contains(got, "worktree-only") || strings.Contains(got, "staged-change") {
		t.Fatalf("HEAD snapshot leaked later content: %q", got)
	}
	if !strings.Contains(got, `return "staged"`) {
		t.Fatalf("HEAD read = %q", got)
	}
}
