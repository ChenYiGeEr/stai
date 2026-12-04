package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/applyfixes"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func stubClipboard(t *testing.T) *string {
	t.Helper()
	var copied string
	prevWrite := writeClipboardFn
	prevLog := logClipboardFn
	writeClipboardFn = func(msg string) error {
		copied = msg
		return nil
	}
	logClipboardFn = func(string, string) {}
	t.Cleanup(func() {
		writeClipboardFn = prevWrite
		logClipboardFn = prevLog
	})
	return &copied
}

func TestParseWhyTarget(t *testing.T) {
	cases := []struct {
		in      string
		file    string
		start   int
		end     int
		wantErr bool
	}{
		{"main.go:10", "main.go", 10, 10, false},
		{"pkg/foo.go:10,25", "pkg/foo.go", 10, 25, false},
		{"pkg/foo.go:10-25", "pkg/foo.go", 10, 25, false},
		{`C:\repo\main.go:3,8`, `C:\repo\main.go`, 3, 8, false},
		{"main.go", "", 0, 0, true},
		{":10", "", 0, 0, true},
		{"main.go:", "", 0, 0, true},
		{"main.go:0", "", 0, 0, true},
		{"main.go:20,10", "", 0, 0, true},
		{"main.go:abc", "", 0, 0, true},
	}
	for _, tc := range cases {
		f, s, e, err := parseWhyTarget(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseWhyTarget(%q) expected error, got %q %d..%d", tc.in, f, s, e)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseWhyTarget(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if f != tc.file || s != tc.start || e != tc.end {
			t.Errorf("parseWhyTarget(%q) = (%q, %d, %d), want (%q, %d, %d)", tc.in, f, s, e, tc.file, tc.start, tc.end)
		}
	}
}

func TestReviewRevDoesNotWriteManifest(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	writeRepoFile(t, repo, "app.go", "package main\nfunc main() { println(1) }\n")
	gitRunDir(t, repo, "add", "app.go")
	gitRunDir(t, repo, "commit", "-m", "feat: v1")

	writeRepoFile(t, repo, "app.go", "package main\nfunc main() { println(2) }\n")
	gitRunDir(t, repo, "add", "app.go")
	gitRunDir(t, repo, "commit", "-m", "fix: v2")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := `{"findings":[{"severity":"medium","location":"app.go:2","message":"avoid println","suggested_fix":"use fmt.Println","patch":"diff --git a/app.go b/app.go\n--- a/app.go\n+++ b/app.go\n@@ -1,2 +1,2 @@\n package main\n-func main() { println(2) }\n+func main() { println(3) }\n"}]}`
		b, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": resp}}},
		})
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	notes := captureNotes(t)
	out := pipeStdout(t)
	code := runExit(func() {
		cmdReview([]string{"-no-color", "-no-cache", "-rev", "HEAD", repo})
	})
	if code != 0 {
		t.Fatalf("cmdReview -rev exit = %d, stdout:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "avoid println") {
		t.Errorf("expected finding in stdout, got:\n%s", out.String())
	}
	if len(*notes) != 1 {
		t.Errorf("expected 1 notification, got %d", len(*notes))
	}
	// Historical review must NOT write .git/stai-review-fixes.json
	if _, err := os.Stat(filepath.Join(repo, ".git", applyfixes.ManifestName)); !os.IsNotExist(err) {
		t.Errorf("historical review should not write manifest, stat err = %v", err)
	}
}

func TestExplainCommitAndGuards(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	writeRepoFile(t, repo, "main.go", "package main\nfunc main() {}\n")
	gitRunDir(t, repo, "add", "main.go")
	gitRunDir(t, repo, "commit", "-m", "feat: add main")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"这次提交初始化了 main 入口。"}}]}`)
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	copied := stubClipboard(t)
	notes := captureNotes(t)
	out := pipeStdout(t)
	code := runExit(func() {
		cmdExplain([]string{"-commit=HEAD", "-repo=" + repo})
	})
	if code != 0 {
		t.Fatalf("cmdExplain -commit exit = %d, out=%s", code, out.String())
	}
	if !strings.Contains(*copied, "初始化了 main 入口") {
		t.Errorf("clipboard = %q", *copied)
	}
	if len(*notes) != 1 || (*notes)[0].Subtitle != i18n.T("notify_explain_commit") {
		t.Errorf("unexpected notes: %+v", *notes)
	}

	// Multiple commits passed via SourceTree $SHA expansion must exit 2
	stderr := pipeStderr(t)
	code = runExit(func() {
		cmdExplain([]string{"-commit=HEAD", "HEAD~1", "-repo=" + repo})
	})
	if code != 2 {
		t.Fatalf("multi-commit exit = %d, want 2 (stderr: %s)", code, stderr.String())
	}
}

func TestWhyCommand(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	writeRepoFile(t, repo, "calc.go", "package main\n\nfunc add(a, b int) int {\n\treturn a + b\n}\n")
	gitRunDir(t, repo, "add", "calc.go")
	gitRunDir(t, repo, "commit", "-m", "feat: add calc")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"这段 add 函数最初在 feat: add calc 中引入。"}}]}`)
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	copied := stubClipboard(t)
	notes := captureNotes(t)
	out := pipeStdout(t)
	code := runExit(func() {
		cmdWhy([]string{"-repo", repo, "-limit", "5", "calc.go:3,5"})
	})
	if code != 0 {
		t.Fatalf("cmdWhy exit = %d, out=%s", code, out.String())
	}
	if !strings.Contains(*copied, "feat: add calc") {
		t.Errorf("clipboard = %q", *copied)
	}
	if len(*notes) != 1 || (*notes)[0].Subtitle != i18n.T("notify_why") {
		t.Errorf("unexpected notes: %+v", *notes)
	}

	// Reject path outside repo
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr := pipeStderr(t)
	code = runExit(func() {
		cmdWhy([]string{"-repo", repo, outside + ":1"})
	})
	if code != 1 {
		t.Fatalf("outside file exit = %d, want 1 (stderr: %s)", code, stderr.String())
	}
}

func TestSquashMsgCommand(t *testing.T) {
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)

	writeRepoFile(t, repo, "base.go", "package main\n")
	gitRunDir(t, repo, "add", "base.go")
	gitRunDir(t, repo, "commit", "-m", "chore: init")

	gitRunDir(t, repo, "checkout", "-b", "feat-squash")
	writeRepoFile(t, repo, "a.go", "package main\nfunc a() {}\n")
	gitRunDir(t, repo, "add", "a.go")
	gitRunDir(t, repo, "commit", "-m", "wip 1")

	writeRepoFile(t, repo, "b.go", "package main\nfunc b() {}\n")
	gitRunDir(t, repo, "add", "b.go")
	gitRunDir(t, repo, "commit", "-m", "wip 2")

	var gotUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if msgs, ok := req["messages"].([]any); ok && len(msgs) > 1 {
			if m, ok := msgs[1].(map[string]any); ok {
				gotUser, _ = m["content"].(string)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"feat: 添加 a 与 b 功能"}}]}`)
	}))
	defer srv.Close()
	t.Setenv("STAI_BASE_URL", srv.URL)

	copied := stubClipboard(t)
	notes := captureNotes(t)
	out := pipeStdout(t)
	code := runExit(func() {
		cmdSquashMsg([]string{"-base", "main", repo})
	})
	if code != 0 {
		t.Fatalf("cmdSquashMsg exit = %d, out=%s", code, out.String())
	}
	if *copied != "feat: 添加 a 与 b 功能" {
		t.Errorf("clipboard = %q", *copied)
	}
	if !strings.Contains(gotUser, "wip 1") || !strings.Contains(gotUser, "wip 2") {
		t.Errorf("expected branch commit log in prompt, got:\n%s", gotUser)
	}
	if len(*notes) != 1 || (*notes)[0].Subtitle != i18n.T("notify_squash_msg") {
		t.Errorf("unexpected notes: %+v", *notes)
	}
}
