package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChenYiGeEr/stai/internal/config"
)

// testCommit returns the default commit rules.
func testCommit() config.Commit {
	return config.Default().Commit
}

// setLang switches the package output language for the duration of one
// test (or subtest), restoring the previous language on cleanup.
func setLang(t *testing.T, l string) {
	t.Helper()
	prev := currentLang()
	SetLang(l)
	t.Cleanup(func() { SetLang(prev) })
}

func reply(content string) chatResponse {
	return chatResponse{
		Choices: []struct {
			Message chatMessage `json:"message"`
		}{{Message: chatMessage{Role: "assistant", Content: content}}},
	}
}

func TestChatRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad request: %v", err)
		}
		if req.Model != "test-model" {
			t.Errorf("unexpected model: %s", req.Model)
		}
		if req.Temperature != 0 {
			t.Errorf("temperature should be 0, got %v", req.Temperature)
		}
		json.NewEncoder(w).Encode(reply("feat: hello"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	got, err := c.Chat(context.Background(), "sys", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got != "feat: hello" {
		t.Errorf("got %q", got)
	}
}

func TestChatSendsIdentityHeaders(t *testing.T) {
	var ua, session string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		session = r.Header.Get("x-opencode-session")
		json.NewEncoder(w).Encode(reply("fix: x"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	if _, err := c.Chat(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ua, "stai/") {
		t.Errorf("User-Agent = %q, want stai/...", ua)
	}
	if len(session) != 32 {
		t.Errorf("x-opencode-session = %q, want a 32-char run id", session)
	}
}

func TestChatErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model not found", http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	if _, err := c.Chat(context.Background(), "", ""); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Errorf("expected 404 error, got %v", err)
	}
}

func TestGenerateCommitCleansFences(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(reply("```\nfeat(core): 支持中文提交信息\n\n- 第一条\n```"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	msg, err := c.GenerateCommit(context.Background(), testCommit(), []byte("diff --git a/x b/x"))
	if err != nil {
		t.Fatal(err)
	}
	want := "feat(core): 支持中文提交信息\n\n- 第一条"
	if msg != want {
		t.Errorf("got %q, want %q", msg, want)
	}
}

func TestGenerateCommitTruncates(t *testing.T) {
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		seen = req.Messages[1].Content
		json.NewEncoder(w).Encode(reply("fix: x"))
	}))
	defer srv.Close()

	setLang(t, "en")
	cfg := testCommit()
	cfg.MaxDiffChars = 100
	c := NewClient(srv.URL, "", "test-model", time.Minute)
	if _, err := c.GenerateCommit(context.Background(), cfg, []byte(strings.Repeat("x", 1000))); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen, "truncated") {
		t.Errorf("model was not told the diff was truncated")
	}
	if strings.Contains(seen, strings.Repeat("x", 200)) {
		t.Errorf("diff not actually truncated: full 1000-char diff reached the model")
	}
}

func TestTruncateUTF8KeepsRunesWhole(t *testing.T) {
	s := "中文diff" // each Han rune is 3 bytes
	for n := 0; n <= len(s); n++ {
		got := truncateUTF8(s, n)
		if !strings.HasPrefix(s, got) {
			t.Fatalf("n=%d: %q is not a prefix", n, got)
		}
		if len(got) > n {
			t.Fatalf("n=%d: result %d bytes exceeds limit", n, len(got))
		}
	}
	if got := truncateUTF8(s, 4); got != "中" {
		t.Errorf("truncateUTF8(_, 4) = %q, want %q", got, "中")
	}
}

func TestValidateCommit(t *testing.T) {
	cases := []struct {
		name, msg, lang, wantReason string
	}{
		{"valid zh", "feat(core): 添加令牌登录", "zh-CN", ""},
		{"valid zh with body", "fix(cache): 修正超时\n\n- 调整连接池参数", "zh-CN", ""},
		{"valid en", "fix: repair pool timeout", "en", ""},
		{"no conventional format", "更新了登录逻辑", "zh-CN", "格式"},
		{"english when zh required", "feat: add login support", "zh-CN", "中文"},
		{"capitalized type", "Feat: 添加登录", "zh-CN", "格式"},
		{"type not in list", "stai: 添加登录", "zh-CN", "允许列表"},
		{"type typo", "feet: 添加登录", "zh-CN", "允许列表"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setLang(t, tc.lang)
			reason := validateCommit(tc.msg, testCommit())
			if tc.wantReason == "" && reason != "" {
				t.Errorf("unexpected rejection: %s", reason)
			}
			if tc.wantReason != "" && !strings.Contains(reason, tc.wantReason) {
				t.Errorf("reason %q should mention %q", reason, tc.wantReason)
			}
		})
	}
}

func TestGenerateCommitRetriesOnInvalid(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		content := "This diff adds a new configuration feature" // invalid: prose, no conventional format
		if calls == 2 {
			content = "fix(cache): 修正连接池超时"
		}
		json.NewEncoder(w).Encode(reply(content))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	msg, err := c.GenerateCommit(context.Background(), testCommit(), []byte("diff --git a/x b/x\n+line"))
	if err != nil {
		t.Fatal(err)
	}
	if msg != "fix(cache): 修正连接池超时" {
		t.Errorf("expected retry result, got %q", msg)
	}
	if calls != 2 {
		t.Errorf("expected 2 provider calls, got %d", calls)
	}
}

func TestRetryDoesNotResendDiff(t *testing.T) {
	var second chatRequest
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		if calls == 2 {
			second = req
		}
		content := "bad output"
		if calls == 2 {
			content = "fix: ok"
		}
		json.NewEncoder(w).Encode(reply(content))
	}))
	defer srv.Close()

	setLang(t, "en")
	c := NewClient(srv.URL, "", "test-model", time.Minute)
	if _, err := c.GenerateCommit(context.Background(), testCommit(), []byte("diff --git a/x b/x\n+UNIQUE_DIFF_MARKER")); err != nil {
		t.Fatal(err)
	}
	if len(second.Messages) != 4 {
		t.Fatalf("retry should continue the conversation (4 messages), got %d", len(second.Messages))
	}
	for i, m := range second.Messages {
		if i != 1 && strings.Contains(m.Content, "UNIQUE_DIFF_MARKER") {
			t.Errorf("message %d re-sends the diff on retry", i)
		}
	}
	if second.Messages[2].Role != "assistant" || second.Messages[3].Role != "user" {
		t.Errorf("unexpected roles: %s, %s", second.Messages[2].Role, second.Messages[3].Role)
	}
}

func TestGenerateCommitRejectsUnknownTypeAfterRetry(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(reply("stai: 添加登录"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	msg, err := c.GenerateCommit(context.Background(), testCommit(), []byte("diff --git a/x b/x\n+line"))
	if err == nil {
		t.Fatalf("expected error for a still-invalid type, got message %q", msg)
	}
	if !strings.Contains(err.Error(), "允许列表") {
		t.Errorf("error should explain the rule, got %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 1 retry (2 calls), got %d", calls)
	}
}

func TestGenerateCommitNoRetryWhenValid(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(reply("chore: 初始化"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	if _, err := c.GenerateCommit(context.Background(), testCommit(), []byte("diff --git a/x b/x\n+line")); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("valid first reply must not be retried, got %d calls", calls)
	}
}

func TestParseReview(t *testing.T) {
	findings, bad := parseReview(`[high] internal/ai/ai.go:102 - err 被覆盖,读取错误会丢失
[low] cmd/stai/main.go:40 - 超时常量重复定义

OK 以外的内容不应出现这里也不会解析`)
	if len(findings) != 2 || len(bad) != 1 {
		t.Fatalf("findings=%d bad=%d, want 2/1", len(findings), len(bad))
	}
	if findings[0].Severity != "high" || findings[0].Location != "internal/ai/ai.go:102" {
		t.Errorf("first finding mis-parsed: %+v", findings[0])
	}
	if findings[1].Severity != "low" || findings[1].Location != "cmd/stai/main.go:40" {
		t.Errorf("second finding mis-parsed: %+v", findings[1])
	}
	if !HasHigh(findings) {
		t.Errorf("HasHigh must be true with a high finding")
	}
}

func TestParseReviewOK(t *testing.T) {
	for _, s := range []string{"OK", "ok", "OK\n", "无问题"} {
		findings, bad := parseReview(s)
		if len(findings) != 0 || len(bad) != 0 {
			t.Errorf("parseReview(%q) = %d findings, %d bad; want none", s, len(findings), len(bad))
		}
	}
}

func TestGenerateReview(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(reply("[medium] cmd/stai/main.go:88 - 错误未检查"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: []byte("diff --git a/x b/x\n+line"), Retries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Severity != "medium" {
		t.Fatalf("findings = %+v", findings)
	}
	if HasHigh(findings) {
		t.Errorf("HasHigh must be false without a high finding")
	}
}

func TestGenerateReviewRetriesThenAdvises(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		content := "我看这个 diff 没什么问题,挺好的" // unparseable prose
		if calls == 2 {
			content = "[high] a/b.go:1 - 空指针解引用"
		}
		json.NewEncoder(w).Encode(reply(content))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: []byte("diff --git a/x b/x\n+line"), Retries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("expected 1 retry (2 calls), got %d", calls)
	}
	if !HasHigh(findings) {
		t.Errorf("high finding lost after retry: %+v", findings)
	}
}

func TestGenerateReviewUnparsedBecomesAdvisory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(reply("这段代码整体不错,但错误处理可以更细致一些"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: []byte("diff --git a/x b/x\n+line"), Retries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Severity != "" || findings[0].Message == "" {
		t.Fatalf("unparsed reply must become one advisory finding, got %+v", findings)
	}
	if HasHigh(findings) {
		t.Errorf("an unparsed line must never count as high severity")
	}
}

func TestGroupDiff(t *testing.T) {
	// Three files, two changed lines each (added+deleted pairs).
	diff := []byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n+one\n+two\n" +
		"diff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1,2 @@\n-old\n+new\n" +
		"diff --git a/c.txt b/c.txt\n--- a/c.txt\n+++ b/c.txt\n@@ -1 +1,2 @@\n+x\n+y\n")

	if g := groupDiff(diff, 0); len(g) != 1 {
		t.Errorf("maxLines=0: got %d groups, want 1", len(g))
	}
	if g := groupDiff(diff, 2); len(g) != 3 {
		t.Errorf("maxLines=2: got %d groups, want 3 (one file each)", len(g))
	}
	if g := groupDiff(diff, 4); len(g) != 2 {
		t.Errorf("maxLines=4: got %d groups, want 2", len(g))
	}
	if g := groupDiff(diff, 1000); len(g) != 1 {
		t.Errorf("maxLines=1000: got %d groups, want 1", len(g))
	}
	// File headers must not count as changed lines.
	if g := groupDiff(diff, 3); len(g) != 3 {
		t.Errorf("maxLines=3: got %d groups, want 3 (headers excluded)", len(g))
	}
}

func TestGroupDiffKeepsOversizedFileWhole(t *testing.T) {
	var big strings.Builder
	big.WriteString("diff --git a/big.go b/big.go\n--- a/big.go\n+++ b/big.go\n")
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&big, "+line%d\n", i)
	}
	groups := groupDiff([]byte(big.String()), 10)
	if len(groups) != 1 {
		t.Fatalf("single oversized file: got %d groups, want 1 (file stays whole)", len(groups))
	}
	if !bytes.Equal(groups[0], []byte(big.String())) {
		t.Errorf("single oversized file must not be truncated by grouping")
	}
}

func TestSplitDiffFilesHeadersKept(t *testing.T) {
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n+x\ndiff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n+y\n"
	chunks := splitDiffFiles([]byte(diff))
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks, want 2", len(chunks))
	}
	for i, want := range []string{"a.go", "b.go"} {
		if !strings.HasPrefix(string(chunks[i]), "diff --git a/"+want) {
			t.Errorf("chunk %d does not start with its %s header: %q", i, want, chunks[i][:20])
		}
	}
}

func TestReviewPromptAssembly(t *testing.T) {
	p := reviewPrompt([]string{"规则一"}, true, false)
	if !strings.Contains(p, "Go 专项关注点") || !strings.Contains(p, "规则一") {
		t.Errorf("rules and Go checklist missing from prompt:\n%s", p)
	}
	if !strings.Contains(p, "精确优先于召回") {
		t.Errorf("precision-over-recall principle missing from base prompt")
	}
	if strings.Contains(p, "建议修改") {
		t.Errorf("prompt must not mention fixes when suggestFixes=false")
	}
	p = reviewPrompt(nil, false, true)
	if !strings.Contains(p, "建议修改") {
		t.Errorf("fix instruction missing when suggestFixes=true:\n%s", p)
	}
	p = reviewPrompt(nil, false, false)
	if strings.Contains(p, "Go 专项关注点") || strings.Contains(p, "项目附加规则") {
		t.Errorf("prompt must stay bare without Go files or rules:\n%s", p)
	}
}

func TestGenerateReviewGrouped(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		content := "[low] a/a.go:1 - a 的小问题"
		if calls == 2 {
			content = "[high] b/b.go:2 - b 的高危问题"
		}
		json.NewEncoder(w).Encode(reply(content))
	}))
	defer srv.Close()

	diff := []byte("diff --git a/a/a.go b/a/a.go\n--- a/a/a.go\n+++ b/a/a.go\n@@ -1 +1,2 @@\n+x\n+y\n" +
		"diff --git a/b/b.go b/b/b.go\n--- a/b/b.go\n+++ b/b/b.go\n@@ -1 +1,2 @@\n+z\n+w\n")
	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: diff, GroupMaxLines: 2, Retries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("expected 2 group calls, got %d", calls)
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %+v", findings)
	}
	if findings[0].Severity != "high" || findings[1].Severity != "low" {
		t.Errorf("findings must be sorted high first: %+v", findings)
	}
}

func TestHasGoFiles(t *testing.T) {
	if !hasGoFiles([]byte("diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n+x")) {
		t.Errorf(".go chunk not detected")
	}
	if hasGoFiles([]byte("diff --git a/x.py b/x.py\n--- a/x.py\n+++ b/x.py\n+x")) {
		t.Errorf("non-Go chunk misdetected")
	}
}

func TestGenerateReviewParallel(t *testing.T) {
	// Three groups, concurrency 2: groups must overlap, merge and stay sorted.
	var inFlight, peak int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&inFlight, 1)
		if cur := atomic.LoadInt64(&inFlight); cur > atomic.LoadInt64(&peak) {
			atomic.StoreInt64(&peak, cur)
		}
		time.Sleep(30 * time.Millisecond)
		json.NewEncoder(w).Encode(reply("[medium] x/x.go:1 - 小问题"))
		atomic.AddInt64(&inFlight, -1)
	}))
	defer srv.Close()

	diff := []byte("diff --git a/a/a.go b/a/a.go\n--- a/a/a.go\n+++ b/a/a.go\n@@ -1 +1,2 @@\n+x\n+y\n" +
		"diff --git a/b/b.go b/b/b.go\n--- a/b/b.go\n+++ b/b.go\n@@ -1 +1,2 @@\n+z\n+w\n" +
		"diff --git a/c/c.go b/c/c.go\n--- a/c/c.go\n+++ b/c/c.go\n@@ -1 +1,2 @@\n+v\n+u\n")
	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: diff, GroupMaxLines: 2, Concurrency: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 3 {
		t.Fatalf("findings = %+v", findings)
	}
	if peak != 2 {
		t.Errorf("peak in-flight = %d, want 2 (concurrency limit)", peak)
	}
}

func TestGenerateReviewParallelFastFail(t *testing.T) {
	// The group containing a/a.go fails; the other two must already be
	// in flight by then (the failing handler waits for their signal), so
	// cancellation has to abort them — deterministically.
	var aborted int64
	slowStarted := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("a/a.go")) {
			<-slowStarted
			<-slowStarted
			http.Error(w, "boom", 500)
			return
		}
		slowStarted <- struct{}{}
		<-r.Context().Done() // simulate a slow provider until the client aborts
		atomic.AddInt64(&aborted, 1)
	}))
	defer srv.Close()

	diff := []byte("diff --git a/a/a.go b/a/a.go\n--- a/a/a.go\n+++ b/a/a.go\n@@ -1 +1,2 @@\n+x\n+y\n" +
		"diff --git a/b/b.go b/b/b.go\n--- a/b/b.go\n+++ b/b.go\n@@ -1 +1,2 @@\n+z\n+w\n" +
		"diff --git a/c/c.go b/c/c.go\n--- a/c/c.go\n+++ b/c/c.go\n@@ -1 +1,2 @@\n+v\n+u\n")
	c := NewClient(srv.URL, "", "test-model", time.Minute)
	started := time.Now()
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: diff, GroupMaxLines: 2, Concurrency: 3,
	})
	if err == nil {
		t.Fatal("expected error from the failing group")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error = %v, want the provider 500 (not a context error)", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("fast-fail took %s, want < 5s (in-flight groups must abort)", elapsed)
	}
	// Server handlers observe the client abort asynchronously; poll.
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt64(&aborted) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("in-flight requests observed no cancellation (aborted=%d)", atomic.LoadInt64(&aborted))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestChatSendsConfiguredTemperature(t *testing.T) {
	var got float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(400)
			return
		}
		got = req.Temperature
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"OK"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.Temperature = 0.7
	if _, err := c.Chat(context.Background(), "system", "user"); err != nil {
		t.Fatal(err)
	}
	if got != 0.7 {
		t.Errorf("temperature = %v, want 0.7", got)
	}
}

func TestGeneratePRAndStashMsg(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		content := ""
		if len(req.Messages) > 0 {
			content = req.Messages[len(req.Messages)-1].Content
		}
		reply := "OK"
		if strings.Contains(content, "PR 标题(第一行)与描述") {
			reply = "feat: 修复登录问题\n\n## 摘要\n\n修复了 token 校验失败的 bug。\n\n## 主要改动\n\n- 增加过期检查\n- 修正错误提示"
		} else if strings.Contains(content, "stash message") {
			reply = "修复 token 校验"
		}
		w.Write([]byte(fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":%q}}]}`, reply)))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	cfg := config.Commit{Types: []string{"feat"}}

	title, desc, err := c.GeneratePR(context.Background(), cfg, []byte("diff --git a/login.go"))
	if err != nil {
		t.Fatalf("GeneratePR: %v", err)
	}
	if title != "feat: 修复登录问题" {
		t.Errorf("GeneratePR title = %q", title)
	}
	if !strings.Contains(desc, "修复了 token 校验失败") || !strings.Contains(desc, "## 主要改动") {
		t.Errorf("GeneratePR body = %q", desc)
	}

	msg, err := c.GenerateStashMsg(context.Background(), cfg, []byte("diff --git a/login.go"))
	if err != nil {
		t.Fatalf("GenerateStashMsg: %v", err)
	}
	if msg != "修复 token 校验" {
		t.Errorf("GenerateStashMsg output = %q", msg)
	}
}

func TestGeneratePRTitle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"feat(auth): 修复 token 校验失败"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	cfg := config.Commit{Types: []string{"feat", "fix"}}
	title, err := c.GeneratePRTitle(context.Background(), cfg, []byte("diff --git a/login.go"))
	if err != nil {
		t.Fatalf("GeneratePRTitle: %v", err)
	}
	if title != "feat(auth): 修复 token 校验失败" {
		t.Errorf("GeneratePRTitle output = %q", title)
	}
}

func TestGenerateExplanation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"该文件是登录模块入口,负责 token 校验。"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	cfg := config.Commit{}
	out, err := c.GenerateExplanation(context.Background(), cfg, "login.go", []byte("package login"))
	if err != nil {
		t.Fatalf("GenerateExplanation: %v", err)
	}
	if !strings.Contains(out, "登录模块入口") {
		t.Errorf("GenerateExplanation output = %q", out)
	}
}

func TestGenerateSplitSuggestion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"- commit 1: 修改认证\n  - login.go\n- commit 2: 更新测试\n  - login_test.go"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	cfg := config.Commit{Types: []string{"feat"}}
	out, err := c.GenerateSplitSuggestion(context.Background(), cfg, []byte("diff --git a/login.go\ndiff --git a/login_test.go"))
	if err != nil {
		t.Fatalf("GenerateSplitSuggestion: %v", err)
	}
	if !strings.Contains(out, "login.go") || !strings.Contains(out, "login_test.go") {
		t.Errorf("GenerateSplitSuggestion output = %q", out)
	}
}

func TestGenerateChangelog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"## Bug Fixes\n- 修复 token 校验失败"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	cfg := config.Commit{}
	out, err := c.GenerateChangelog(context.Background(), cfg, "abc123 fix token\ndef456 add test")
	if err != nil {
		t.Fatalf("GenerateChangelog: %v", err)
	}
	if !strings.Contains(out, "修复 token 校验失败") {
		t.Errorf("GenerateChangelog output = %q", out)
	}
}

func TestParseReviewAcceptsUpperCase(t *testing.T) {
	findings, bad := parseReview("[HIGH] a/a.go:1 - 空指针\n[MEDIUM] b/b.go:2 - 错误未处理\n[LOW] c/c.go:3 - 命名不佳")
	if len(bad) != 0 {
		t.Fatalf("unexpected bad lines: %v", bad)
	}
	if len(findings) != 3 {
		t.Fatalf("findings = %+v", findings)
	}
	if findings[0].Severity != "high" || findings[1].Severity != "medium" || findings[2].Severity != "low" {
		t.Errorf("severity not normalized to lowercase: %+v", findings)
	}
	if !HasHigh(findings) {
		t.Error("HasHigh must detect uppercase-parsed high finding")
	}
}

func TestParseReviewExtractsFix(t *testing.T) {
	findings, bad := parseReview("[HIGH] a/a.go:1 - 空指针\n> 建议修改: 添加 if p != nil 判断\n[MEDIUM] b/b.go:2 - 错误未处理")
	if len(bad) != 0 || len(findings) != 2 {
		t.Fatalf("findings=%+v bad=%v", findings, bad)
	}
	if findings[0].SuggestedFix != "添加 if p != nil 判断" {
		t.Errorf("fix not extracted: %q", findings[0].SuggestedFix)
	}
	if findings[1].SuggestedFix != "" {
		t.Errorf("unexpected fix on second finding: %q", findings[1].SuggestedFix)
	}
	// A fix line separated from its finding by a malformed or blank line must
	// NOT attach (it would bind to the wrong finding).
	findings, bad = parseReview("[HIGH] a/a.go:1 - 空指针\nmalformed\n> 建议修改: 添加判断")
	if len(findings) != 1 || len(bad) != 2 {
		t.Fatalf("expected 1 finding + 2 bad lines: findings=%+v bad=%v", findings, bad)
	}
	if findings[0].SuggestedFix != "" {
		t.Errorf("fix should not attach across a malformed line: %q", findings[0].SuggestedFix)
	}
	// Same rule for a blank line in between.
	findings, _ = parseReview("[HIGH] a/a.go:1 - 空指针\n\n> 建议修改: 添加判断")
	if findings[0].SuggestedFix != "" {
		t.Errorf("fix should not attach across a blank line: %q", findings[0].SuggestedFix)
	}
	// Two consecutive fix lines: only the first attaches; the second is bad.
	findings, bad = parseReview("[HIGH] a/a.go:1 - 空指针\n> 建议修改: 方案A\n> 建议修改: 方案B")
	if findings[0].SuggestedFix != "方案A" || len(bad) != 1 {
		t.Errorf("second fix line should be bad: findings=%+v bad=%v", findings, bad)
	}
	// A standalone fix line with no preceding finding is unparsable.
	findings, bad = parseReview("> 建议修改: 孤立建议")
	if len(findings) != 0 || len(bad) != 1 {
		t.Fatalf("orphan fix should be bad: findings=%+v bad=%v", findings, bad)
	}
}

func TestParseReviewAttachesUnifiedDiff(t *testing.T) {
	raw := "" +
		"[LOW] keep.txt:1 - only an idea\n" +
		"> 建议修改: 想一下命名\n" +
		"[MEDIUM] keep.txt:2 - real bug\n" +
		"> 建议修改: 改成 after\n" +
		"diff --git a/keep.txt b/keep.txt\n" +
		"--- a/keep.txt\n" +
		"+++ b/keep.txt\n" +
		"@@ -1,3 +1,3 @@\n" +
		" alpha\n" +
		"-before\n" +
		"+after\n" +
		" omega\n"
	findings, bad := parseReviewMode(raw, true)
	if len(bad) != 0 || len(findings) != 2 {
		t.Fatalf("findings=%+v bad=%v", findings, bad)
	}
	if findings[0].SuggestedFix != "想一下命名" || findings[0].Patch != "" {
		t.Fatalf("one-line finding was treated as adoptable: %+v", findings[0])
	}
	if findings[1].SuggestedFix != "改成 after" || !strings.Contains(findings[1].Patch, "\n+after\n") {
		t.Fatalf("adoptable finding = %+v", findings[1])
	}
	if !strings.Contains(findings[1].Patch, "\n alpha\n") {
		t.Fatalf("context space was lost: %q", findings[1].Patch)
	}
	// A block that is not a unified diff stays a one-line suggestion.
	plain, bad := parseReviewMode("[LOW] a.go:1 - x\n> 建议修改: idea\n--- not a diff\n", true)
	if len(plain) != 1 || plain[0].Patch != "" || plain[0].SuggestedFix != "idea" || len(bad) != 0 {
		t.Fatalf("invalid diff should not fail the parse: findings=%+v bad=%v", plain, bad)
	}
	off, _ := parseReviewMode(raw, false)
	if off[0].Patch != "" || off[1].Patch != "" {
		t.Fatal("suggest_fixes off must not collect a patch")
	}
}

func TestChatPassesTemperature(t *testing.T) {
	var got float64 = -1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		got = req.Temperature
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.Temperature = 1 // e.g. a model that rejects anything but 1
	if _, err := c.Chat(context.Background(), "s", "u"); err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Errorf("request temperature = %v, want 1", got)
	}
}

func TestGenerateReviewRetryAccumulates(t *testing.T) {
	// Round 1: one valid finding + one unparsable line. Round 2: the model
	// answers the feedback with ONLY the corrected line (partial re-emit) —
	// round-1 findings must survive.
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		content := "[high] a/a.go:1 - 空指针解引用\n这段是模型啰嗦的散文,不是 finding"
		if calls == 2 {
			content = "[medium] b/b.go:2 - 错误未检查"
		}
		json.NewEncoder(w).Encode(reply(content))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: []byte("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n+a"), Retries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 {
		t.Fatalf("retry must keep round-1 findings, got %+v", findings)
	}
	if !HasHigh(findings) {
		t.Errorf("high finding from round 1 lost: %+v", findings)
	}
}

func TestGenerateReviewRetryDedupsFullReemit(t *testing.T) {
	// Round 2 re-emits everything including the round-1 finding — it must
	// not appear twice.
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		content := "[high] a/a.go:1 - 空指针解引用\n散文不是 finding"
		if calls == 2 {
			content = "[high] a/a.go:1 - 空指针解引用\n[low] c/c.go:3 - 命名不佳"
		}
		json.NewEncoder(w).Encode(reply(content))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: []byte("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n+a"), Retries: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 2 {
		t.Fatalf("full re-emit must dedup, got %+v", findings)
	}
}

func TestSortFindingsAdvisoryLast(t *testing.T) {
	findings := []Finding{
		{Severity: "", Message: "advisory"},
		{Severity: "low"},
		{Severity: "high"},
	}
	sortFindings(findings)
	want := []string{"high", "low", ""}
	for i, w := range want {
		if findings[i].Severity != w {
			t.Fatalf("order = %q, want %q first", findings[i].Severity, w)
		}
	}
}

func TestDiffStats(t *testing.T) {
	diff := `diff --git a/x b/x
index 111..222 100644
--- a/x
+++ b/x
@@ -1,3 +1,4 @@
 keep
+add1
+add2
-del1
diff --git a/y b/y
--- a/y
+++ b/y
@@ -1 +1 @@
-old
+new
`
	files, lines := diffStats([]byte(diff))
	if files != 2 {
		t.Errorf("files = %d, want 2", files)
	}
	if lines != 5 { // add1 add2 del1 old new; ---/+++ excluded
		t.Errorf("changed lines = %d, want 5", lines)
	}
}

func TestDiffStatsCountsDashPrefixedContent(t *testing.T) {
	diff := `diff --git a/x b/x
--- a/x
+++ b/x
@@ -1,2 +1,1 @@
--- old separator
-// removed comment
+kept
`
	files, lines := diffStats([]byte(diff))
	if files != 1 {
		t.Errorf("files = %d, want 1", files)
	}
	if lines != 3 { // "-- old separator", "-// removed comment", "+kept"
		t.Errorf("changed lines = %d, want 3", lines)
	}
}

func TestParseReviewAcceptsEnglishFixPrefix(t *testing.T) {
	findings, bad := parseReview("[HIGH] a/a.go:1 - nil pointer dereference\n> Suggested fix: add a nil check before use\n[MEDIUM] b/b.go:2 - unchecked error")
	if len(bad) != 0 {
		t.Errorf("bad lines: %v", bad)
	}
	if len(findings) != 2 {
		t.Fatalf("got %d findings, want 2", len(findings))
	}
	if findings[0].SuggestedFix != "add a nil check before use" {
		t.Errorf("SuggestedFix = %q", findings[0].SuggestedFix)
	}
}

func TestParseReviewAcceptsEnglishNoIssues(t *testing.T) {
	findings, bad := parseReview("No issues found.")
	if findings != nil || bad != nil {
		t.Errorf("expected empty result, got findings=%v bad=%v", findings, bad)
	}
}

func TestReviewPromptAssemblyEnglish(t *testing.T) {
	setLang(t, "en")
	p := reviewPrompt([]string{"rule one"}, true, true)
	for _, want := range []string{"Go-specific focus", "rule one", "Suggested fix", "unified diff", "Precision beats recall"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q:\n%s", want, p)
		}
	}
}

func TestBuildCommitSystemPromptEnglish(t *testing.T) {
	setLang(t, "en")
	p := buildCommitSystemPrompt(testCommit())
	if !strings.Contains(p, "output language must be English") {
		t.Errorf("English prompt missing language rule:\n%.200s", p)
	}
}

func TestSplitPRReply(t *testing.T) {
	cfg := config.Commit{Types: []string{"feat", "fix"}}
	cases := []struct {
		name, msg, wantTitle, wantReasonPart string
	}{
		{"valid zh", "feat(auth): 添加登录\n\n## 摘要\n\n背景说明。", "feat(auth): 添加登录", ""},
		{"valid en", "fix: correct timeout\n\n## Summary\n\ncontext.", "fix: correct timeout", ""},
		{"title only no body", "feat: 只有标题", "", "空一行"},
		{"bad title format", "添加登录功能\n\n## 摘要\n\nx", "", "格式"},
		{"type not allowed", "wip: x\n\n## 摘要\n\ny", "", "允许列表"},
		{"body missing sections", "feat: 修复问题\n\n没有任何小节", "", "小节"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "valid en" {
				setLang(t, "en")
			}
			title, body, reason := splitPRReply(tc.msg, cfg)
			if title != tc.wantTitle {
				t.Errorf("title = %q, want %q", title, tc.wantTitle)
			}
			if tc.wantReasonPart == "" {
				if reason != "" {
					t.Errorf("unexpected reason: %q", reason)
				}
				if body == "" {
					t.Errorf("body should be non-empty for valid replies")
				}
			} else if !strings.Contains(reason, tc.wantReasonPart) {
				t.Errorf("reason = %q, want it to contain %q", reason, tc.wantReasonPart)
			}
		})
	}
}

func TestGeneratePRRetriesOnNonconforming(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"# 旧格式描述\n\n## 摘要\n\n没有标题行"}}]}`))
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"feat: 新的登录修复\n\n## 摘要\n\n修复 token 校验"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	cfg := config.Commit{Types: []string{"feat"}, Retries: 1}
	title, body, err := c.GeneratePR(context.Background(), cfg, []byte("diff --git a/login.go"))
	if err != nil {
		t.Fatalf("GeneratePR: %v", err)
	}
	if title != "feat: 新的登录修复" {
		t.Errorf("title = %q", title)
	}
	if !strings.Contains(body, "## 摘要") {
		t.Errorf("body = %q", body)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("model called %d times, want 2 (initial + retry)", got)
	}
}

func TestGenerateReviewCacheHitSkipsProvider(t *testing.T) {
	setLang(t, "en")
	dir := t.TempDir()
	// Initialize a real git repo
	if _, err := exec.Command("git", "-C", dir, "init").Output(); err != nil {
		t.Fatalf("git init: %v", err)
	}
	cachePath := filepath.Join(dir, "cache.jsonl")

	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	// Pre-populate cache using the same effective provider URL/model/temperature.
	findings := []Finding{{Severity: "high", Location: "a.go:1", Message: "cached"}}
	entries := []reviewCacheEntry{{
		Key:       MakeReviewCacheKey([]byte("diff"), "test-model", srv.URL, 0, nil, true, false, "en", true, true, 100, 0, false, nil, false),
		Findings:  findings,
		Timestamp: time.Now(),
	}}
	if err := SaveReviewCache(cachePath, entries, dir); err != nil {
		t.Fatalf("save cache: %v", err)
	}

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.Temperature = 0
	got, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          []byte("diff"),
		GroupMaxLines: 100,
		Concurrency:   1,
		SuggestFixes:  true,
		Strict:        false,
		Deterministic: true,
		Seed:          true,
		Cache:         true,
		CachePath:     cachePath,
		RepoRoot:      dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Errorf("provider called %d times, expected cache hit", calls)
	}
	if len(got) != 1 || got[0].Message != "cached" {
		t.Errorf("unexpected findings: %+v", got)
	}
}

func TestGenerateReviewCacheHitCleansStaleSession(t *testing.T) {
	setLang(t, "en")
	dir := t.TempDir()
	// Initialize a real git repo
	if _, err := exec.Command("git", "-C", dir, "init").Output(); err != nil {
		t.Fatalf("git init: %v", err)
	}
	cachePath := filepath.Join(dir, "cache.jsonl")
	sessionPath := filepath.Join(dir, "sessions.jsonl")

	// Pre-populate both a cache hit and a stale session for the same key.
	key := MakeReviewCacheKey([]byte("diff"), "test-model", "http://x", 0, nil, false, false, "en", true, true, 100, 0, false, nil, false)
	findings := []Finding{{Severity: "high", Location: "a.go:1", Message: "cached"}}
	if err := SaveReviewCache(cachePath, []reviewCacheEntry{{Key: key, Findings: findings, Timestamp: time.Now()}}, dir); err != nil {
		t.Fatalf("save cache: %v", err)
	}
	if err := UpsertReviewSession(sessionPath, reviewSession{ID: key, Timestamp: time.Now(), CompletedGroups: []int{1}, TotalGroups: 2, Findings: findings}, dir); err != nil {
		t.Fatalf("save session: %v", err)
	}

	c := NewClient("http://x", "", "test-model", time.Minute)
	c.Temperature = 0
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          []byte("diff"),
		GroupMaxLines: 100,
		Concurrency:   1,
		Deterministic: true,
		Seed:          true,
		Cache:         true,
		CachePath:     cachePath,
		SessionPath:   sessionPath,
		RepoRoot:      dir,
	})
	if err != nil {
		t.Fatal(err)
	}

	entries, err := LoadReviewSessions(sessionPath, dir)
	if err != nil {
		t.Fatalf("load sessions: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected stale session to be deleted, got %d entries", len(entries))
	}
}

func TestGenerateReviewSendsSeedPerGroup(t *testing.T) {
	setLang(t, "en")
	var seeds []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		if req.Seed != nil {
			seeds = append(seeds, *req.Seed)
		}
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.Temperature = 0
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          []byte("diff --git a/f1 b/f1\n@@ -1 +1 @@\n-a\n+b\ndiff --git a/f2 b/f2\n@@ -1 +1 @@\n-c\n+d\n"),
		GroupMaxLines: 1,
		Concurrency:   1,
		SuggestFixes:  true,
		Strict:        false,
		Deterministic: true,
		Seed:          true,
		Cache:         false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seeds) != 2 {
		t.Fatalf("expected 2 seeded calls, got %d", len(seeds))
	}
	if seeds[0] == 0 || seeds[1] == 0 {
		t.Errorf("seeds should be non-zero: %v", seeds)
	}
	if seeds[0] == seeds[1] {
		t.Errorf("per-group seeds should differ: %v", seeds)
	}
}

func TestGenerateReviewNoSeedWhenDisabled(t *testing.T) {
	setLang(t, "en")
	var hasSeed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		hasSeed = req.Seed != nil
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          []byte("diff --git a/x b/x\n@@ -1 +1 @@\n-a\n+b"),
		GroupMaxLines: 100,
		Concurrency:   1,
		SuggestFixes:  false,
		Deterministic: false,
		Seed:          true,
		Cache:         false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasSeed {
		t.Errorf("seed sent even though deterministic=false")
	}
}

func TestGenerateReviewReturnsPartialFindingsOnGroupFailure(t *testing.T) {
	setLang(t, "en")
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("b/b.go")) {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(reply("[HIGH] a.go:1 - bug in a"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	diff := []byte("diff --git a/a/a.go b/a/a.go\n@@ -1 +1 @@\n-a\n+b\ndiff --git a/b/b.go b/b/b.go\n@@ -1 +1 @@\n-c\n+d\n")
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: diff, GroupMaxLines: 1, Concurrency: 1,
	})
	if err == nil {
		t.Fatal("expected error from failing group")
	}
	if len(findings) != 1 || findings[0].Message != "bug in a" {
		t.Errorf("expected partial finding 'bug in a', got %+v", findings)
	}
}

func TestGenerateReviewParallelReturnsPartialFindings(t *testing.T) {
	setLang(t, "en")
	okCh := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("b/b.go")) {
			// Block until both success handlers have replied, so their
			// findings are always collected regardless of scheduling
			// order (no time.Sleep — deterministic under CI load).
			<-okCh
			<-okCh
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(reply("[HIGH] a.go:1 - bug"))
		okCh <- struct{}{}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	diff := []byte("diff --git a/a/a.go b/a/a.go\n@@ -1 +1 @@\n-a\n+b\ndiff --git a/b/b.go b/b/b.go\n@@ -1 +1 @@\n-c\n+d\ndiff --git a/c/c.go b/c/c.go\n@@ -1 +1 @@\n-e\n+f\n")
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff: diff, GroupMaxLines: 1, Concurrency: 3,
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if len(findings) < 1 {
		t.Errorf("expected at least one partial finding, got %d", len(findings))
	}
}

func TestParseDiffRanges(t *testing.T) {
	diff := []byte(`diff --git a/src/a.go b/src/a.go
index 1234..5678 100644
--- a/src/a.go
+++ b/src/a.go
@@ -10,5 +10,6 @@ func main() {
 context
-old
+new
+extra
@@ -30,4 +31,2 @@ func other() {
 removed
 context
diff --git a/README.md b/README.md
--- /dev/null
+++ b/README.md
@@ -0,0 +1,2 @@
+line1
+line2
diff --git a/gone.txt b/gone.txt
--- a/gone.txt
+++ /dev/null
@@ -1,2 +0,0 @@
-gone1
-gone2
`)
	ranges := parseDiffRanges(diff)

	a := ranges["src/a.go"]
	if len(a) != 2 {
		t.Fatalf("src/a.go ranges: got %v, want 2", a)
	}
	if a[0] != [2]int{10, 15} {
		t.Errorf("src/a.go range 1: got %v, want [10 15]", a[0])
	}
	if a[1] != [2]int{31, 32} {
		t.Errorf("src/a.go range 2: got %v, want [31 32]", a[1])
	}
	if r := ranges["README.md"]; len(r) != 1 || r[0] != [2]int{1, 2} {
		t.Errorf("README.md ranges: got %v, want [[1 2]]", r)
	}
	if _, ok := ranges["gone.txt"]; ok {
		t.Errorf("gone.txt should not have ranges (deleted file)")
	}
}

func TestSplitLocation(t *testing.T) {
	cases := []struct {
		loc  string
		path string
		line int
	}{
		{"src/a.go:42", "src/a.go", 42},
		{"src/a.go", "src/a.go", 0},
		{"src/a.go:abc", "src/a.go:abc", 0}, // malformed line: keep whole string as path (will be dropped by validation)
		{"a/b/c.go:7:8", "a/b/c.go:7", 8},
		{"", "", 0},
	}
	for _, c := range cases {
		p, n := splitLocation(c.loc)
		if p != c.path || n != c.line {
			t.Errorf("splitLocation(%q) = (%q, %d), want (%q, %d)", c.loc, p, n, c.path, c.line)
		}
	}
}

func TestFilterValidLocations(t *testing.T) {
	diff := []byte(`diff --git a/src/a.go b/src/a.go
--- a/src/a.go
+++ b/src/a.go
@@ -10,3 +10,4 @@
 context
-old
+new
+extra
`)
	ranges := parseDiffRanges(diff)
	c := NewClient("http://127.0.0.1:1", "", "test", 0)
	p := ReviewParams{ValidateLocations: true, Logf: func(string, ...any) {}}
	findings := []Finding{
		{Severity: "high", Location: "src/a.go:11", Message: "ok in range"},
		{Severity: "medium", Location: "src/a.go:999", Message: "line out of range"},
		{Severity: "low", Location: "other/file.go:1", Message: "file not in diff"},
		{Severity: "medium", Location: "src/a.go", Message: "file-level ok"},
		{Severity: "medium", Message: "advisory, no location"},
	}
	got := c.filterValidLocations(p, findings, ranges)
	if len(got) != 3 {
		t.Fatalf("kept %d findings, want 3: %v", len(got), got)
	}
	for _, f := range got {
		switch f.Message {
		case "line out of range", "file not in diff":
			t.Errorf("should have been dropped: %v", f)
		}
	}

	// Disabled validation keeps everything.
	p.ValidateLocations = false
	if got := c.filterValidLocations(p, findings, ranges); len(got) != 5 {
		t.Errorf("validation disabled: kept %d findings, want 5", len(got))
	}
}

func TestDiffFilePaths(t *testing.T) {
	chunk := []byte(`diff --git a/src/a.go b/src/a.go
--- a/src/a.go
+++ b/src/a.go
@@ -1,1 +1,1 @@
diff --git a/gone.txt b/gone.txt
--- a/gone.txt
+++ /dev/null
`)
	got := diffFilePaths(chunk)
	if len(got) != 1 || got[0] != "src/a.go" {
		t.Errorf("diffFilePaths = %v, want [src/a.go]", got)
	}
}

func TestGroupRules(t *testing.T) {
	p := ReviewParams{
		Rules: []string{"global"},
		RuleSets: []config.ReviewRule{
			{Include: []string{"*.go"}, Rules: []string{"go rule"}},
			{Include: []string{"*.js"}, Rules: []string{"js rule"}},
		},
	}
	group := []byte("diff --git a/src/a.go b/src/a.go\n+++ b/src/a.go\n")
	got := groupRules(p, group)
	if len(got) != 2 || got[0] != "global" || got[1] != "go rule" {
		t.Errorf("groupRules(go) = %v, want [global go rule]", got)
	}
	jsGroup := []byte("+++ b/web/app.js\n")
	if got := groupRules(p, jsGroup); len(got) != 2 || got[1] != "js rule" {
		t.Errorf("groupRules(js) = %v", got)
	}
	// No rule sets: global rules pass through unchanged.
	p.RuleSets = nil
	if got := groupRules(p, group); len(got) != 1 || got[0] != "global" {
		t.Errorf("groupRules(no sets) = %v", got)
	}
}

func TestRuleSetKeyInSeedAndCache(t *testing.T) {
	sets := []config.ReviewRule{{Include: []string{"*.go"}, Rules: []string{"go rule"}}}
	if ruleSetKey(nil) != "" {
		t.Errorf("ruleSetKey(nil) should be empty")
	}
	if ruleSetKey(sets) == "" {
		t.Errorf("ruleSetKey(sets) should be non-empty")
	}
}

func TestReorderDiffBundlesRelatedFiles(t *testing.T) {
	mk := func(a, b string, body string) string {
		return fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n%s", a, b, a, b, body)
	}
	// Interleaved so original order scatters related files.
	diff := []byte(
		mk("src/util.go", "src/util.go", "@@ -1,1 +1,1 @@\n-a\n+b\n") +
			mk("docs/readme.md", "docs/readme.md", "@@ -1,1 +1,1 @@\n-a\n+b\n") +
			mk("src/messages_en.properties", "src/messages_en.properties", "@@ -1,1 +1,1 @@\n-a\n+b\n") +
			mk("src/util_test.go", "src/util_test.go", "@@ -1,1 +1,1 @@\n-a\n+b\n") +
			mk("src/messages_zh.properties", "src/messages_zh.properties", "@@ -1,1 +1,1 @@\n-a\n+b\n"))
	got := string(reorderDiff(diff, true))
	// util.go and util_test.go must be adjacent; en/zh property files adjacent.
	iUtil := strings.Index(got, "b/src/util.go\n")
	iUtilTest := strings.Index(got, "b/src/util_test.go\n")
	iEn := strings.Index(got, "b/src/messages_en.properties")
	iZh := strings.Index(got, "b/src/messages_zh.properties")
	if iUtil < 0 || iUtilTest < 0 || iEn < 0 || iZh < 0 {
		t.Fatalf("reordered diff lost files: %s", got)
	}
	if abs(iUtil-iUtilTest) > len("diff --git a/src/util.go b/src/util.go\n")+200 {
		t.Errorf("util.go and util_test.go not adjacent")
	}
	if abs(iEn-iZh) > 200 {
		t.Errorf("locale property files not adjacent")
	}
	// Bundle disabled: input returned unchanged.
	if !bytes.Equal(reorderDiff(diff, false), diff) {
		t.Errorf("bundle=false must return the diff unchanged")
	}
}

func TestBundleKey(t *testing.T) {
	cases := []struct {
		paths []string
		want  string
	}{
		{[]string{"src/messages_en.properties"}, "src/\x00messages.properties"},
		{[]string{"src/messages_zh.properties"}, "src/\x00messages.properties"},
		{[]string{"src/util_test.go"}, "src/\x00util.go"},
		{[]string{"src/util.go"}, "src/\x00util.go"},
		{[]string{"term_darwin.go"}, "\x00term.go"},
		{[]string{"term_other.go"}, "\x00term.go"},
	}
	for _, c := range cases {
		if got := bundleKey(c.paths); got != c.want {
			t.Errorf("bundleKey(%v) = %q, want %q", c.paths, got, c.want)
		}
	}
	if got := bundleKey(nil); got != "\x00\x00" {
		t.Errorf("bundleKey(nil) = %q", got)
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func TestChatRetriesOnTransientStatus(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case 2:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			json.NewEncoder(w).Encode(reply("ok"))
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.retryBaseDelay = time.Millisecond
	got, err := c.Chat(context.Background(), "sys", "user")
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if got != "ok" {
		t.Errorf("got %q, want ok", got)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}
}

func TestChatDoesNotRetryOnClientError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.retryBaseDelay = time.Millisecond
	if _, err := c.Chat(context.Background(), "sys", "user"); err == nil {
		t.Fatal("expected error for 400")
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1 (must not retry 400)", calls.Load())
	}
}

func TestChatRetryHonorsContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "10")
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Chat(ctx, "sys", "user")
	if err == nil {
		t.Fatal("expected error on cancelled retry")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("retry did not abort on context cancel (elapsed=%s)", elapsed)
	}
}

func TestGenerateReviewParallelSessionNoLostUpdate(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	sessionPath, err := ReviewSessionPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Resolve relative .git path against dir.
	if !filepath.IsAbs(sessionPath) {
		sessionPath = filepath.Join(dir, sessionPath)
	}

	var diffBuf bytes.Buffer
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&diffBuf, "diff --git a/f%d.go b/f%d.go\n--- a/f%d.go\n+++ b/f%d.go\n@@ -1,1 +1,2 @@\n package p\n+// change %d\n", i, i, i, i, i)
	}

	// Groups 1..5 succeed quickly and concurrently; group 6 waits briefly then fails.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		user := req.Messages[len(req.Messages)-1].Content
		if strings.Contains(user, "f6.go") {
			time.Sleep(60 * time.Millisecond)
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		for i := 1; i <= 5; i++ {
			name := fmt.Sprintf("f%d.go", i)
			if strings.Contains(user, name) {
				json.NewEncoder(w).Encode(reply(fmt.Sprintf("[low] %s:2 - note %d", name, i)))
				return
			}
		}
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.retryBaseDelay = time.Millisecond
	_, err = c.GenerateReview(context.Background(), ReviewParams{
		Diff:          diffBuf.Bytes(),
		GroupMaxLines: 1,
		Concurrency:   4,
		SessionPath:   sessionPath,
		RepoRoot:      dir,
	})
	if err == nil {
		t.Fatal("expected error from failing group 6")
	}

	sessions, lerr := LoadReviewSessions(sessionPath, dir)
	if lerr != nil {
		t.Fatalf("LoadReviewSessions: %v", lerr)
	}
	if len(sessions) != 1 {
		t.Fatalf("expected 1 saved session, got %d", len(sessions))
	}
	if len(sessions[0].CompletedGroups) == 0 {
		t.Fatalf("expected completed groups to be persisted")
	}
	// Every persisted finding count must match the number of completed groups.
	if len(sessions[0].Findings) != len(sessions[0].CompletedGroups) {
		t.Errorf("completed=%v findings=%d (possible lost update)", sessions[0].CompletedGroups, len(sessions[0].Findings))
	}
}

func TestClientLangIsolation(t *testing.T) {
	setLang(t, "zh-CN")

	var enPrompt, zhPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		sys := req.Messages[0].Content
		if strings.Contains(sys, "You are a git commit message generator") {
			enPrompt = sys
			json.NewEncoder(w).Encode(reply("feat(core): add per-client lang"))
			return
		}
		zhPrompt = sys
		json.NewEncoder(w).Encode(reply("feat(core): 支持客户端级语言配置"))
	}))
	defer srv.Close()

	cEN := NewClient(srv.URL, "", "test-model", time.Minute)
	cEN.Lang = "en"
	cZH := NewClient(srv.URL, "", "test-model", time.Minute)
	cZH.Lang = "zh-CN"

	diff := []byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package a\n+var x = 1\n")
	if _, err := cEN.GenerateCommit(context.Background(), testCommit(), diff); err != nil {
		t.Fatalf("cEN.GenerateCommit: %v", err)
	}
	if _, err := cZH.GenerateCommit(context.Background(), testCommit(), diff); err != nil {
		t.Fatalf("cZH.GenerateCommit: %v", err)
	}
	if enPrompt == "" || zhPrompt == "" {
		t.Fatalf("expected both EN and ZH prompts to be sent (en=%v zh=%v)", enPrompt != "", zhPrompt != "")
	}
}

func TestChatTTFTSubMillisecondFirstToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(35 * time.Millisecond)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"!\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	ttft, text, err := c.ChatTTFT(context.Background())
	if err != nil {
		t.Fatalf("ChatTTFT returned unexpected error: %v", err)
	}
	if text != "ok!" {
		t.Errorf("text = %q, want %q", text, "ok!")
	}
	if ttft < 0 || ttft >= 30 {
		t.Errorf("ttft = %dms, expected first-token latency (<30ms, not overwritten by delayed 2nd chunk)", ttft)
	}
}

func TestTruncateUTF8NonPositive(t *testing.T) {
	if got := truncateUTF8("hello", -5); got != "" {
		t.Errorf("truncateUTF8(hello, -5) = %q, want empty", got)
	}
	if got := truncateUTF8("hello", 0); got != "" {
		t.Errorf("truncateUTF8(hello, 0) = %q, want empty", got)
	}
}

func TestParseDiffRangesIgnoresAddedPlusPlusLines(t *testing.T) {
	diff := []byte(`diff --git a/src/calc.go b/src/calc.go
index 1111..2222 100644
--- a/src/calc.go
+++ b/src/calc.go
@@ -1,2 +1,3 @@
 package calc
+++ bogus/file.go
+var x = 1
@@ -10,1 +11,2 @@
+var y = 2
`)
	ranges := parseDiffRanges(diff)
	if _, bogus := ranges["bogus/file.go"]; bogus {
		t.Fatalf("parseDiffRanges mistook added +++ line inside hunk for file header: %v", ranges)
	}
	got := ranges["src/calc.go"]
	if len(got) != 2 || got[0] != [2]int{1, 3} || got[1] != [2]int{11, 12} {
		t.Errorf("src/calc.go ranges = %v, want [[1 3] [11 12]]", got)
	}
}

func TestChatStreamAndGeneratorStreaming(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		if !req.Stream {
			t.Errorf("expected stream=true")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data:{\"choices\":[{\"delta\":{\"content\":\"world\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	c.retryBaseDelay = time.Millisecond
	var deltas []string
	c.OnStreamDelta = func(delta string) {
		deltas = append(deltas, delta)
	}
	got, err := c.GenerateExplanation(context.Background(), testCommit(), "a.go", []byte("package a\n"))
	if err != nil {
		t.Fatalf("GenerateExplanation streaming: %v", err)
	}
	if got != "Hello world" {
		t.Errorf("got %q, want %q", got, "Hello world")
	}
	if len(deltas) != 2 || deltas[0] != "Hello " || deltas[1] != "world" {
		t.Errorf("deltas = %#v, want [\"Hello \", \"world\"]", deltas)
	}
	if attempts.Load() != 2 {
		t.Errorf("attempts = %d, want 2 (1 retry before stream started)", attempts.Load())
	}
}

func TestGenerateReviewOnProgress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(reply("OK"))
	}))
	defer srv.Close()

	var diffBuf bytes.Buffer
	for i := 1; i <= 4; i++ {
		fmt.Fprintf(&diffBuf, "diff --git a/p%d.go b/p%d.go\n--- a/p%d.go\n+++ b/p%d.go\n@@ -1 +1,2 @@\n package p\n+// %d\n", i, i, i, i, i)
	}

	var events [][2]int
	c := NewClient(srv.URL, "", "test-model", time.Minute)
	_, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          diffBuf.Bytes(),
		GroupMaxLines: 1,
		Concurrency:   3,
		OnProgress: func(completed, total int) {
			events = append(events, [2]int{completed, total})
		},
	})
	if err != nil {
		t.Fatalf("GenerateReview: %v", err)
	}
	if len(events) < 2 {
		t.Fatalf("expected multiple progress events, got %v", events)
	}
	for i, ev := range events {
		if ev[1] != 4 {
			t.Errorf("event %d total = %d, want 4", i, ev[1])
		}
		if i > 0 && ev[0] < events[i-1][0] {
			t.Errorf("progress regressed: %v", events)
		}
	}
	if last := events[len(events)-1]; last != [2]int{4, 4} {
		t.Errorf("final progress = %v, want [4 4]", last)
	}
}

func TestSplitLargeFileChunkAndGroupDiffWithLimit(t *testing.T) {
	header := "diff --git a/big.go b/big.go\nindex 1111..2222 100644\n--- a/big.go\n+++ b/big.go\n"
	h1 := "@@ -1,1 +1,2 @@\n package big\n+" + strings.Repeat("a", 80) + "\n"
	h2 := "@@ -20,1 +21,2 @@\n func f2() {}\n+" + strings.Repeat("b", 80) + "\n"
	h3 := "@@ -40,1 +42,2 @@\n func f3() {}\n+" + strings.Repeat("c", 80) + "\n"
	diff := []byte(header + h1 + h2 + h3)

	// maxChars fits header + 1 hunk (~190 bytes), so 3 hunks split into 3 sub-chunks.
	groups := groupDiffWithLimit(diff, 1000, 220)
	if len(groups) != 3 {
		t.Fatalf("got %d groups, want 3", len(groups))
	}
	for i, g := range groups {
		if !bytes.HasPrefix(g, []byte("diff --git a/big.go b/big.go\n")) {
			t.Errorf("group %d missing file header: %q", i, g)
		}
		paths := diffFilePaths(g)
		if len(paths) != 1 || paths[0] != "big.go" {
			t.Errorf("group %d diffFilePaths = %v, want [big.go]", i, paths)
		}
	}
	if !bytes.Contains(groups[0], []byte("aaaa")) ||
		!bytes.Contains(groups[1], []byte("bbbb")) ||
		!bytes.Contains(groups[2], []byte("cccc")) {
		t.Errorf("hunk bodies did not land in expected sub-chunks")
	}
}

func TestDiffLanguagesAndMultiLangChecklist(t *testing.T) {
	diff := []byte(`diff --git a/web/app.tsx b/web/app.tsx
+++ b/web/app.tsx
@@ -1 +1 @@
+export const x = 1
diff --git a/ml/train.py b/ml/train.py
+++ b/ml/train.py
@@ -1 +1 @@
+def run(): pass
diff --git a/core/lib.rs b/core/lib.rs
+++ b/core/lib.rs
@@ -1 +1 @@
+pub fn f() {}
diff --git a/svc/App.kt b/svc/App.kt
+++ b/svc/App.kt
@@ -1 +1 @@
+fun main() {}
`)
	langs := diffLanguages(diff)
	want := []string{"js", "py", "rs", "jvm"}
	if len(langs) != len(want) {
		t.Fatalf("diffLanguages = %v, want %v", langs, want)
	}
	for i := range want {
		if langs[i] != want[i] {
			t.Errorf("langs[%d] = %q, want %q", i, langs[i], want[i])
		}
	}

	promptZH := reviewPromptForLangs(nil, langs, false, false)
	for _, needle := range []string{"JS/TS 专项关注点", "Python 专项关注点", "Rust 专项关注点", "Java/Kotlin 专项关注点"} {
		if !strings.Contains(promptZH, needle) {
			t.Errorf("zh prompt missing %q", needle)
		}
	}
	promptEN := reviewPromptForLangs(nil, langs, false, true)
	for _, needle := range []string{"JS/TS-specific focus", "Python-specific focus", "Rust-specific focus", "Java/Kotlin-specific focus"} {
		if !strings.Contains(promptEN, needle) {
			t.Errorf("en prompt missing %q", needle)
		}
	}
}

func TestParseReviewJSONAndTrailingPatchRescue(t *testing.T) {
	patch := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,1 +1,1 @@\n-old\n+new\n"
	jsonReply := "```json\n" + `[{"severity":"HIGH","location":"a.go:1","message":"bad value","suggested_fix":"use new","patch":` +
		strconv.Quote(patch) + `}]` + "\n```"

	findings, bad := parseReviewMode(jsonReply, true)
	if len(bad) != 0 || len(findings) != 1 {
		t.Fatalf("JSON parse failed: findings=%+v bad=%v", findings, bad)
	}
	if findings[0].Severity != "high" || findings[0].Location != "a.go:1" || findings[0].SuggestedFix != "use new" || findings[0].Patch != patch {
		t.Errorf("unexpected JSON finding: %+v", findings[0])
	}

	// allowPatch=false must strip patch even in JSON replies.
	findingsNoPatch, bad := parseReviewMode(jsonReply, false)
	if len(bad) != 0 || len(findingsNoPatch) != 1 || findingsNoPatch[0].Patch != "" {
		t.Errorf("expected patch stripped when allowPatch=false: %+v bad=%v", findingsNoPatch, bad)
	}

	// Empty JSON array and wrapped object mean OK (no findings, no bad lines).
	for _, empty := range []string{"[]", `{"findings": []}`} {
		if f, b := parseReviewMode(empty, true); len(f) != 0 || len(b) != 0 {
			t.Errorf("empty JSON %s yielded findings=%+v bad=%v", empty, f, b)
		}
	}

	// Trailing diff --git block separated by blank line in text mode must attach
	// to the matching finding without turning diff lines into [?] bad lines.
	textReply := "[HIGH] a.go:1 - bad value\n> 建议修改: use new\n\n" + patch
	tf, tb := parseReviewMode(textReply, true)
	if len(tb) != 0 {
		t.Fatalf("trailing diff leaked into bad lines: %v", tb)
	}
	if len(tf) != 1 || tf[0].Patch != patch {
		t.Fatalf("trailing diff did not attach to finding: %+v", tf)
	}
}

func TestDedupFindingsByLocation(t *testing.T) {
	in := []Finding{
		{Severity: "high", Location: "install.sh:119", Message: "trap leaks"},
		{Severity: "medium", Location: "install.sh:119", Message: "trap leaks (reworded)", SuggestedFix: "use subshell", Patch: "diff --git a/install.sh b/install.sh\n--- a/install.sh\n+++ b/install.sh\n@@ -1 +1 @@\n-a\n+b\n"},
		{Severity: "low", Location: "install.sh:125", Message: "different line"},
	}
	sortFindings(in)
	got := dedupFindingsByLocation(in)
	if len(got) != 2 {
		t.Fatalf("got %d findings, want 2: %+v", len(got), got)
	}
	if got[0].Severity != "high" || got[0].SuggestedFix != "use subshell" || got[0].Patch == "" {
		t.Errorf("dedup did not preserve highest severity + fix/patch: %+v", got[0])
	}
}

func TestGenerateReviewInjectsFileManifestAndTracksUsage(t *testing.T) {
	setLang(t, "en")
	var mu sync.Mutex
	var userPrompts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		userPrompts = append(userPrompts, req.Messages[len(req.Messages)-1].Content)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"role":    "assistant",
				"content": "[]",
			}}},
			"usage": map[string]int64{
				"prompt_tokens":     100,
				"completion_tokens": 25,
				"total_tokens":      125,
			},
		})
	}))
	defer srv.Close()

	diff := []byte("diff --git a/notify.go b/notify.go\n--- a/notify.go\n+++ b/notify.go\n@@ -1 +1,2 @@\n package main\n+// a\n" +
		"diff --git a/notify_other.go b/notify_other.go\n--- a/notify_other.go\n+++ b/notify_other.go\n@@ -1 +1,2 @@\n package main\n+// b\n" +
		"diff --git a/other_pkg/x.go b/other_pkg/x.go\n--- a/other_pkg/x.go\n+++ b/other_pkg/x.go\n@@ -1 +1,2 @@\n package other\n+// c\n")

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:          diff,
		GroupMaxLines: 2,
		Concurrency:   2,
		Bundle:        true,
	})
	if err != nil {
		t.Fatalf("GenerateReview: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings, got %+v", findings)
	}
	if len(userPrompts) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(userPrompts))
	}
	for i, p := range userPrompts {
		if !strings.Contains(p, "notify.go") || !strings.Contains(p, "notify_other.go") || !strings.Contains(p, "other_pkg/x.go") {
			t.Errorf("group %d prompt missing complete file manifest:\n%s", i, p)
		}
	}
	u := c.Usage()
	if u.Requests != 2 || u.PromptTokens != 200 || u.CompletionTokens != 50 || u.TotalTokens != 250 {
		t.Errorf("Usage() = %+v, want {Prompt:200 Completion:50 Total:250 Requests:2}", u)
	}
}

func TestClientRedactsSecretsAndReviewFlagsAddedSecrets(t *testing.T) {
	setLang(t, "en")
	secret := "ghp_" + strings.Repeat("K8m3", 9)

	var seenPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		seenPrompt = req.Messages[len(req.Messages)-1].Content
		json.NewEncoder(w).Encode(reply("[]"))
	}))
	defer srv.Close()

	diff := []byte("diff --git a/auth.go b/auth.go\n--- a/auth.go\n+++ b/auth.go\n@@ -1,1 +1,2 @@\n package auth\n+const tok = \"" + secret + "\"\n")

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	findings, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:              diff,
		ValidateLocations: true,
	})
	if err != nil {
		t.Fatalf("GenerateReview: %v", err)
	}
	if strings.Contains(seenPrompt, secret) {
		t.Fatalf("raw secret leaked in prompt to provider:\n%s", seenPrompt)
	}
	if !strings.Contains(seenPrompt, "<REDACTED:GITHUB_TOKEN>") {
		t.Errorf("expected redacted placeholder in prompt:\n%s", seenPrompt)
	}
	if len(findings) != 1 || findings[0].Severity != "high" || findings[0].Location != "auth.go:2" {
		t.Fatalf("expected deterministic high finding at auth.go:2, got %+v", findings)
	}

	// Allow pattern exempts the token from both redaction and HIGH finding.
	c.RedactAllowPatterns = []string{`^ghp_K8m3`}
	findings2, err := c.GenerateReview(context.Background(), ReviewParams{
		Diff:              diff,
		ValidateLocations: true,
	})
	if err != nil {
		t.Fatalf("GenerateReview with allow pattern: %v", err)
	}
	if len(findings2) != 0 {
		t.Fatalf("expected 0 findings with allow pattern, got %+v", findings2)
	}
}

func TestGeneratePRWithTemplate(t *testing.T) {
	setLang(t, "en")
	var gotPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotPrompt = req.Messages[0].Content + "\n" + req.Messages[1].Content
		json.NewEncoder(w).Encode(reply("feat(pr): fill custom template\n\n### Motivation\nSupport repo templates.\n\n### Checklist\n- [x] Unit tests added"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "test-model", time.Minute)
	tpl := "### Motivation\n<!-- why -->\n\n### Checklist\n- [ ] Unit tests added"
	title, body, err := c.GeneratePRWithTemplate(context.Background(), testCommit(),
		[]byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1,2 @@\n package a\n+// x\n"), tpl)
	if err != nil {
		t.Fatalf("GeneratePRWithTemplate: %v", err)
	}
	if title != "feat(pr): fill custom template" {
		t.Errorf("title = %q", title)
	}
	if !strings.Contains(body, "### Motivation") || !strings.Contains(body, "### Checklist") {
		t.Errorf("body missing template sections:\n%s", body)
	}
	if !strings.Contains(gotPrompt, "### Motivation") {
		t.Errorf("prompt did not include repository PR template:\n%s", gotPrompt)
	}
}

func TestSlice2Generators(t *testing.T) {
	setLang(t, "en")

	t.Run("GenerateCommitExplanation", func(t *testing.T) {
		var gotUser string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req chatRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotUser = req.Messages[1].Content
			json.NewEncoder(w).Encode(reply("This commit adds retry logic."))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "", "test-model", time.Minute)
		got, err := c.GenerateCommitExplanation(context.Background(), testCommit(), "abc1234", []byte("commit abc1234\n+retry()"))
		if err != nil {
			t.Fatalf("GenerateCommitExplanation: %v", err)
		}
		if got != "This commit adds retry logic." {
			t.Errorf("got %q", got)
		}
		if !strings.Contains(gotUser, "abc1234") || !strings.Contains(gotUser, "+retry()") {
			t.Errorf("unexpected user prompt: %s", gotUser)
		}
	})

	t.Run("GenerateWhyExplanation", func(t *testing.T) {
		var gotUser string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req chatRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotUser = req.Messages[1].Content
			json.NewEncoder(w).Encode(reply("Line 10 was added to fix a race condition."))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "", "test-model", time.Minute)
		got, err := c.GenerateWhyExplanation(context.Background(), testCommit(), "app.go:10,20", []byte("commit 111\nfix race"))
		if err != nil {
			t.Fatalf("GenerateWhyExplanation: %v", err)
		}
		if !strings.Contains(got, "race condition") {
			t.Errorf("got %q", got)
		}
		if !strings.Contains(gotUser, "app.go:10,20") || !strings.Contains(gotUser, "fix race") {
			t.Errorf("unexpected user prompt: %s", gotUser)
		}
	})

	t.Run("GenerateSquashMsg", func(t *testing.T) {
		var gotUser string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req chatRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotUser = req.Messages[1].Content
			json.NewEncoder(w).Encode(reply("feat(auth): add token refresh"))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, "", "test-model", time.Minute)
		got, err := c.GenerateSquashMsg(context.Background(), testCommit(), "origin/main",
			[]byte("a1b2c3d wip\nd4e5f6a fix typo"),
			[]byte("diff --git a/auth.go b/auth.go\n--- a/auth.go\n+++ b/auth.go\n@@ -1 +1,2 @@\n package auth\n+// refresh\n"))
		if err != nil {
			t.Fatalf("GenerateSquashMsg: %v", err)
		}
		if got != "feat(auth): add token refresh" {
			t.Errorf("got %q", got)
		}
		if !strings.Contains(gotUser, "origin/main") || !strings.Contains(gotUser, "a1b2c3d wip") || !strings.Contains(gotUser, "auth.go") {
			t.Errorf("unexpected user prompt:\n%s", gotUser)
		}
	})
}
