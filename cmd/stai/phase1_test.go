package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
)

func TestMCPReviewDiffLoadsTargetRepoConfig(t *testing.T) {
	home := isolateHome(t)
	_ = home

	// Create two distinct git repos; repoB defines a repo-specific review rule.
	repoA := initRepo(t)
	repoB := initRepo(t)
	writeRepoFile(t, repoB, ".stai.toml", "[review]\nrules = [\"MUST_CHECK_REPO_B_RULE\"]\n")
	writeRepoFile(t, repoB, "main.go", "package main\nfunc main() {}\n")
	gitRunDir(t, repoB, "add", "main.go")

	var mu sync.Mutex
	var gotPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		for _, m := range req.Messages {
			gotPrompt += m.Content + "\n"
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"role":    "assistant",
				"content": "OK",
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	// Start MCP with CWD inside repoA, then call review_diff targeting repoB.
	chdir(t, repoA)
	startupCfg := loadConfig()

	var out bytes.Buffer
	w := bufio.NewWriter(&out)
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"review_diff","arguments":{"repo_dir":` +
		mustJSONString(t, repoB) + `}}}`
	if err := handleMCPLine(startupCfg, context.Background(), w, req); err != nil {
		t.Fatalf("handleMCPLine: %v", err)
	}

	mu.Lock()
	prompt := gotPrompt
	mu.Unlock()
	if !strings.Contains(prompt, "MUST_CHECK_REPO_B_RULE") {
		t.Fatalf("MCP review_diff did not load repo_dir's .stai.toml; prompt was:\n%s", prompt)
	}
}

func TestReviewExcludesDefaultLockfilesAndLoadsTargetRepoConfig(t *testing.T) {
	isolateHome(t)

	repoA := initRepo(t)
	repoB := initRepo(t)
	writeRepoFile(t, repoB, ".stai.toml", "[review]\nrules = [\"TARGET_REPO_RULE_XYZ\"]\n")
	writeRepoFile(t, repoB, "main.go", "package main\nfunc main() {}\n")
	writeRepoFile(t, repoB, "go.sum", "example.com/mod v1.0.0 h1:abc\n")
	gitRunDir(t, repoB, "add", "main.go", "go.sum")

	var mu sync.Mutex
	var gotPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		for _, m := range req.Messages {
			gotPrompt += m.Content + "\n"
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"role":    "assistant",
				"content": "OK",
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	// Run from repoA targeting repoB via positional argument.
	chdir(t, repoA)
	notes := captureNotes(t)
	code := runExit(func() { cmdReview([]string{"-no-color", "-no-cache", repoB}) })
	if code != 0 {
		t.Fatalf("cmdReview exited %d, want 0", code)
	}
	_ = notes

	mu.Lock()
	prompt := gotPrompt
	mu.Unlock()
	if !strings.Contains(prompt, "TARGET_REPO_RULE_XYZ") {
		t.Errorf("cmdReview did not load target repo .stai.toml; prompt:\n%s", prompt)
	}
	if !strings.Contains(prompt, "main.go") {
		t.Errorf("cmdReview diff missing main.go; prompt:\n%s", prompt)
	}
	if strings.Contains(prompt, "go.sum") {
		t.Errorf("cmdReview should have excluded go.sum from diff; prompt:\n%s", prompt)
	}
}

func TestDiffOrFallbackLockfileOnly(t *testing.T) {
	repo := initRepo(t)
	writeRepoFile(t, repo, "go.sum", "example.com/mod v1.0.0 h1:abc\n")
	gitRunDir(t, repo, "add", "go.sum")

	exclude := config.Default().Global.IgnorePatterns
	filtered, err := git.StagedDiffDirExclude(repo, exclude)
	if err != nil {
		t.Fatal(err)
	}
	if len(bytes.TrimSpace(filtered)) != 0 {
		t.Fatalf("expected filtered diff to be empty for go.sum-only commit, got:\n%s", filtered)
	}

	got, err := diffOrFallback(exclude,
		func() ([]byte, error) { return git.StagedDiffDirExclude(repo, exclude) },
		func() ([]byte, error) { return git.StagedDiffDir(repo) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("go.sum")) {
		t.Fatalf("diffOrFallback should fall back to unfiltered diff on lockfile-only commit, got:\n%s", got)
	}

	// Verify ignored-only repo does not error in cmdReview JSON mode and returns empty findings.
	isolateHome(t)
	t.Setenv("STAI_BASE_URL", "http://127.0.0.1:1") // must NOT be called
	chdir(t, repo)
	outFile := filepath.Join(t.TempDir(), "out.json")
	code := runExit(func() { cmdReview([]string{"-format", "json", "-output", outFile, repo}) })
	if code != 0 {
		t.Fatalf("cmdReview on ignored-only diff exited %d, want 0", code)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	var parsed reviewJSONOutput
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal json output: %v\n%s", err, raw)
	}
	if !parsed.Complete || len(parsed.Findings) != 0 {
		t.Fatalf("unexpected ignored-only review output: %+v", parsed)
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMCPReviewDiffBaseRefAndNoCache(t *testing.T) {
	isolateHome(t)

	repo := initRepo(t)
	writeRepoFile(t, repo, "base.go", "package main\nfunc base() {}\n")
	gitRunDir(t, repo, "add", "base.go")
	gitRunDir(t, repo, "commit", "-m", "base")
	gitRunDir(t, repo, "checkout", "-b", "feat")
	writeRepoFile(t, repo, "feat.go", "package main\nfunc feat() {}\n")
	gitRunDir(t, repo, "add", "feat.go")
	gitRunDir(t, repo, "commit", "-m", "feat")

	var mu sync.Mutex
	var calls int
	var lastPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		calls++
		lastPrompt = ""
		for _, m := range req.Messages {
			lastPrompt += m.Content + "\n"
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"role":    "assistant",
				"content": "OK",
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	chdir(t, repo)
	cfg := loadConfig()

	callMCP := func(noCache bool) {
		t.Helper()
		var out bytes.Buffer
		w := bufio.NewWriter(&out)
		noCacheStr := "false"
		if noCache {
			noCacheStr = "true"
		}
		req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"review_diff","arguments":{"repo_dir":` +
			mustJSONString(t, repo) + `,"base_ref":"main","no_cache":` + noCacheStr + `}}}`
		if err := handleMCPLine(cfg, context.Background(), w, req); err != nil {
			t.Fatalf("handleMCPLine: %v", err)
		}
		if strings.Contains(out.String(), `"isError":true`) {
			t.Fatalf("unexpected MCP error: %s", out.String())
		}
	}

	// First call caches the branch review; second call hits cache; third call with no_cache=true hits provider again.
	callMCP(false)
	callMCP(false)
	callMCP(true)

	mu.Lock()
	gotCalls := calls
	gotPrompt := lastPrompt
	mu.Unlock()
	if !strings.Contains(gotPrompt, "feat.go") {
		t.Errorf("branch review via base_ref did not include feat.go:\n%s", gotPrompt)
	}
	if gotCalls != 2 {
		t.Errorf("provider calls = %d, want 2 (1st miss, 2nd cache hit, 3rd no_cache bypass)", gotCalls)
	}

	// Flag-like base_ref must be rejected to prevent git option injection.
	var errOut bytes.Buffer
	w := bufio.NewWriter(&errOut)
	badReq := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"review_diff","arguments":{"repo_dir":` +
		mustJSONString(t, repo) + `,"base_ref":"--output=/tmp/stai-evil"}}}`
	if err := handleMCPLine(cfg, context.Background(), w, badReq); err != nil {
		t.Fatalf("handleMCPLine bad base_ref: %v", err)
	}
	if !strings.Contains(errOut.String(), `"isError":true`) {
		t.Fatalf("expected MCP tool error for flag-like base_ref, got: %s", errOut.String())
	}
}

func TestReviewStatsFlag(t *testing.T) {
	isolateHome(t)
	repo := initRepo(t)
	writeRepoFile(t, repo, "main.go", "package main\nfunc main() {}\n")
	gitRunDir(t, repo, "add", "main.go")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"role":    "assistant",
				"content": "[]",
			}}},
			"usage": map[string]int64{
				"prompt_tokens":     100,
				"completion_tokens": 50,
				"total_tokens":      150,
			},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	chdir(t, repo)
	captureNotes(t)
	stderr := pipeStderr(t)
	code := runExit(func() { cmdReview([]string{"-no-color", "-no-cache", "-stats", repo}) })
	if code != 0 {
		t.Fatalf("cmdReview exited %d, want 0", code)
	}
	gotErr := stderr.String()
	if !strings.Contains(gotErr, "requests=1 tokens=150 (prompt=100, completion=50)") {
		t.Fatalf("stderr missing stats line, got: %q", gotErr)
	}
}
