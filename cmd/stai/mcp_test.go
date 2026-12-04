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
)

type mcpToolCallResp struct {
	Result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func runMCPToolCall(t *testing.T, repo, name string, args map[string]any) mcpToolCallResp {
	t.Helper()
	var out bytes.Buffer
	withRepo(t, repo, func() {
		cfg := loadConfig()
		w := bufio.NewWriter(&out)
		reqObj := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      name,
				"arguments": args,
			},
		}
		raw, err := json.Marshal(reqObj)
		if err != nil {
			t.Fatal(err)
		}
		if err := handleMCPLine(cfg, context.Background(), w, string(raw)); err != nil {
			t.Fatal(err)
		}
	})
	var resp mcpToolCallResp
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal mcp response: %v\nraw: %s", err, out.String())
	}
	return resp
}

func TestMCPReadOnlyTools(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	// Commit base + PR template on main
	if err := os.MkdirAll(filepath.Join(repo, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, ".github/pull_request_template.md", "## Motivation\n\n## Testing\n")
	writeRepoFile(t, repo, "app.go", "package main\nfunc main() {}\n")
	gitRunDir(t, repo, "add", ".")
	gitRunDir(t, repo, "commit", "-m", "chore: init")

	// Branch commit for generate_pr_description
	gitRunDir(t, repo, "checkout", "-b", "feat-mcp")
	writeRepoFile(t, repo, "app.go", "package main\nfunc main() { println(\"hi\") }\n")
	gitRunDir(t, repo, "add", "app.go")
	gitRunDir(t, repo, "commit", "-m", "feat: print greeting")

	// Staged change with a synthetic secret to verify redaction before LLM call
	fakeTok := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	writeRepoFile(t, repo, "secret_demo.go", "package main\nconst tok = \""+fakeTok+"\"\n")
	gitRunDir(t, repo, "add", "secret_demo.go")

	var (
		mu           sync.Mutex
		lastPrompt   string
		replyContent string
	)
	setReply := func(s string) {
		mu.Lock()
		replyContent = s
		mu.Unlock()
	}
	getPrompt := func() string {
		mu.Lock()
		defer mu.Unlock()
		return lastPrompt
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var sb strings.Builder
		for _, m := range req.Messages {
			sb.WriteString(m.Content)
			sb.WriteByte('\n')
		}
		mu.Lock()
		lastPrompt = sb.String()
		reply := replyContent
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"role":    "assistant",
				"content": reply,
			}}},
		})
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)
	t.Setenv("STAI_LANG", "en")

	t.Run("generate_commit_message_redacts_secrets", func(t *testing.T) {
		want := "feat(demo): add token config placeholder"
		setReply(want)
		resp := runMCPToolCall(t, repo, "generate_commit_message", map[string]any{"repo_dir": repo})
		if resp.Result.IsError {
			t.Fatalf("unexpected error: %+v", resp.Result)
		}
		prompt := getPrompt()
		if strings.Contains(prompt, fakeTok) {
			t.Errorf("raw secret leaked to LLM prompt")
		}
		if !strings.Contains(prompt, "<REDACTED:GITHUB_TOKEN>") {
			t.Errorf("expected redacted placeholder in prompt, got:\n%s", prompt)
		}
		var body struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &body); err != nil {
			t.Fatal(err)
		}
		if body.Message != want {
			t.Errorf("message = %q, want %q", body.Message, want)
		}
	})

	t.Run("generate_pr_description_uses_template_and_guards_base_ref", func(t *testing.T) {
		setReply("feat(app): print greeting\n\n## Motivation\nGreet users.\n\n## Testing\n- Ran go test")
		resp := runMCPToolCall(t, repo, "generate_pr_description", map[string]any{
			"repo_dir": repo,
			"base_ref": "main",
		})
		if resp.Result.IsError {
			t.Fatalf("unexpected error: %+v", resp.Result)
		}
		if !strings.Contains(getPrompt(), "## Motivation") {
			t.Errorf("PR template not sent to LLM:\n%s", getPrompt())
		}
		var body struct {
			Title        string `json:"title"`
			Body         string `json:"body"`
			TemplatePath string `json:"template_path"`
		}
		if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &body); err != nil {
			t.Fatal(err)
		}
		if body.Title != "feat(app): print greeting" || body.TemplatePath != ".github/pull_request_template.md" {
			t.Errorf("unexpected PR payload: %+v", body)
		}

		bad := runMCPToolCall(t, repo, "generate_pr_description", map[string]any{
			"repo_dir": repo,
			"base_ref": "--output=/tmp/evil",
		})
		if !bad.Result.IsError {
			t.Errorf("expected flag-like base_ref to fail, got %+v", bad.Result)
		}
	})

	t.Run("explain_file_reads_in_repo_and_blocks_traversal", func(t *testing.T) {
		want := "app.go prints a greeting."
		setReply(want)
		resp := runMCPToolCall(t, repo, "explain_file", map[string]any{
			"repo_dir": repo,
			"file":     "app.go",
		})
		if resp.Result.IsError {
			t.Fatalf("unexpected error: %+v", resp.Result)
		}
		var body struct {
			File        string `json:"file"`
			Explanation string `json:"explanation"`
		}
		if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &body); err != nil {
			t.Fatal(err)
		}
		if body.File != "app.go" || body.Explanation != want {
			t.Errorf("unexpected explain_file payload: %+v", body)
		}

		// Binary / non-UTF-8 file must be rejected
		if err := os.WriteFile(filepath.Join(repo, "bin.dat"), []byte{0xff, 0xfe, 0x00, 0x01, 0xff}, 0o644); err != nil {
			t.Fatal(err)
		}
		badBin := runMCPToolCall(t, repo, "explain_file", map[string]any{
			"repo_dir": repo,
			"file":     "bin.dat",
		})
		if !badBin.Result.IsError {
			t.Errorf("expected binary file to be rejected, got %+v", badBin.Result)
		}

		// Path traversal & symlink escape must be rejected
		outside := filepath.Join(t.TempDir(), "outside.txt")
		if err := os.WriteFile(outside, []byte("secret\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		badAbs := runMCPToolCall(t, repo, "explain_file", map[string]any{
			"repo_dir": repo,
			"file":     outside,
		})
		if !badAbs.Result.IsError {
			t.Errorf("expected outside file to be rejected, got %+v", badAbs.Result)
		}
		linkPath := filepath.Join(repo, "escape_link.txt")
		if err := os.Symlink(outside, linkPath); err == nil {
			badLink := runMCPToolCall(t, repo, "explain_file", map[string]any{
				"repo_dir": repo,
				"file":     "escape_link.txt",
			})
			if !badLink.Result.IsError {
				t.Errorf("expected symlink escape to be rejected, got %+v", badLink.Result)
			}
		}
	})
}
