package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHookReviewOmitsTools(t *testing.T) {
	isolateHome(t)
	repo := newHookRepo(t)
	writeHookConfig(t, repo, true, true)

	var sawTools atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Tools) > 0 {
			sawTools.Store(true)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "OK"}}},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("STAI_BASE_URL", srv.URL)
	t.Setenv("STAI_MODEL", "test-model")
	t.Setenv("STAI_REVIEW_DETERMINISTIC", "false")
	t.Setenv("STAI_REVIEW_CACHE", "0")
	t.Setenv("STAI_REVIEW_SEED", "0")

	withRepo(t, repo, func() {
		if code := hookPreCommit(); code != 0 {
			t.Fatalf("pre-commit exit %d", code)
		}
	})
	if sawTools.Load() {
		t.Fatal("pre-commit hook must stay on single-shot review without tools")
	}
}

func TestMCPReviewDiffCustomDiffOmitsTools(t *testing.T) {
	isolateHome(t)
	repo := initRepo(t)
	writeRepoFile(t, repo, "a.go", "package a\n")
	gitRunDir(t, repo, "add", "a.go")

	var sawTools atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Tools) > 0 {
			sawTools.Store(true)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "OK"}}},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("STAI_BASE_URL", srv.URL)

	chdir(t, repo)
	cfg := loadConfig()
	var out bytes.Buffer
	w := bufio.NewWriter(&out)
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"review_diff","arguments":{"diff":"diff --git a/a.go b/a.go\n+package a\n","repo_dir":` + mustJSONString(t, repo) + `}}}`
	if err := handleMCPLine(cfg, context.Background(), w, req); err != nil {
		t.Fatal(err)
	}
	if sawTools.Load() {
		t.Fatal("MCP custom diff must not enable review tools")
	}
}

func TestMCPReviewDiffRepoDirSendsTools(t *testing.T) {
	isolateHome(t)
	repo := initRepo(t)
	writeRepoFile(t, repo, "a.go", "package a\n")
	gitRunDir(t, repo, "add", "a.go")

	var sawTools atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Tools) > 0 {
			sawTools.Store(true)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "OK"}}},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("STAI_BASE_URL", srv.URL)

	chdir(t, repo)
	cfg := loadConfig()
	var out bytes.Buffer
	w := bufio.NewWriter(&out)
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"review_diff","arguments":{"repo_dir":` + mustJSONString(t, repo) + `}}}`
	if err := handleMCPLine(cfg, context.Background(), w, req); err != nil {
		t.Fatal(err)
	}
	if !sawTools.Load() {
		t.Fatal("MCP review_diff fetching staged diff should enable review tools by default")
	}
}
