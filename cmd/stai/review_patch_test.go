package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/applyfixes"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func TestFixture_review_patch_preview(t *testing.T) {
	repo := newReviewRepo(t, true)
	body, note := runReviewCmd(t, repo, []string{repo}, readReply(t, "review-patch-preview/reply.txt"))
	if !strings.Contains(body, "> 建议修改: ONLY-ONE-LINE") || !strings.Contains(body, "> 建议修改: ADOPT-ME") {
		t.Fatalf("one-line suggestions missing\n%s", body)
	}
	if strings.Count(body, i18n.T("review_patch_preview")) != 1 {
		t.Fatalf("preview count\n%s", body)
	}
	if !strings.Contains(body, "diff --git a/keep.txt b/keep.txt") || !strings.Contains(body, "+after") {
		t.Fatalf("patch preview missing\n%s", body)
	}
	if !strings.Contains(body, i18n.T("review_adoptable_count", 1)) {
		t.Fatalf("adoptable count missing\n%s", body)
	}
	adopt := strings.Index(body, "ADOPT-ME")
	preview := strings.Index(body, i18n.T("review_patch_preview"))
	idea := strings.Index(body, "ONLY-ONE-LINE")
	if !(adopt >= 0 && adopt < preview && preview < idea) {
		t.Fatalf("preview was not under the adoptable suggestion\n%s", body)
	}
	report := mustReadFile(t, filepath.Join(repo, ".git", "stai-review.md"))
	if !bytes.Contains(report, []byte(i18n.T("review_patch_preview"))) || !bytes.Contains(report, []byte("+after")) {
		t.Fatalf("report missing preview\n%s", report)
	}
	if !bytes.Contains(report, []byte("ONLY-ONE-LINE")) || !bytes.Contains(report, []byte(i18n.T("review_adoptable_count", 1))) {
		t.Fatalf("report missing suggestion or count\n%s", report)
	}
	if strings.Contains(note, "diff --git") || strings.Contains(note, "+after") || strings.Contains(note, "补丁预览") || strings.Contains(note, "Patch preview") {
		t.Fatalf("notification included the patch\n%s", note)
	}
	if !strings.Contains(note, i18n.T("review_adoptable_count", 1)) || !strings.Contains(note, "stai-review.md") {
		t.Fatalf("notification missing count or report path\n%s", note)
	}
}

func TestFixture_review_patch_preview_english(t *testing.T) {
	repo := newReviewRepo(t, true)
	t.Setenv("STAI_LANG", "en")
	body, note := runReviewCmd(t, repo, []string{repo}, readReply(t, "review-patch-preview/reply.txt"))
	if !strings.Contains(body, "Patch preview:") || !strings.Contains(body, "adoptable 1") {
		t.Fatalf("english preview missing\n%s", body)
	}
	if strings.Contains(note, "diff --git") || strings.Contains(note, "+after") {
		t.Fatalf("english notification included the patch\n%s", note)
	}
}

func TestFixture_review_patch_json(t *testing.T) {
	repo := newReviewRepo(t, true)
	body, _ := runReviewCmd(t, repo, []string{"-format", "json", repo}, readReply(t, "review-patch-json/reply.txt"))
	var raw map[string]any
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatalf("json: %v\n%s", err, body)
	}
	if raw["complete"] != true {
		t.Fatalf("complete = %v", raw["complete"])
	}
	if _, ok := raw["error"]; ok {
		t.Fatalf("error field present: %v", raw["error"])
	}
	findings, _ := raw["findings"].([]any)
	if len(findings) != 2 {
		t.Fatalf("findings = %#v", raw["findings"])
	}
	var sawPatch, sawPlain bool
	for _, item := range findings {
		f := item.(map[string]any)
		for _, key := range []string{"severity", "location", "message", "suggested_fix"} {
			if _, ok := f[key]; !ok {
				t.Fatalf("finding missing %s: %#v", key, f)
			}
		}
		if _, ok := f["patch"]; ok {
			sawPatch = true
			if !strings.Contains(f["patch"].(string), "+after") {
				t.Fatalf("patch = %v", f["patch"])
			}
		} else if f["suggested_fix"] == "ONLY-ONE-LINE" {
			sawPlain = true
		}
	}
	if !sawPatch || !sawPlain {
		t.Fatalf("want one patch and one suggestion without patch\n%s", body)
	}

	commitStaged(t, repo)
	branchBody, _ := runReviewCmd(t, repo, []string{"review-branch", "-format", "json", repo}, readReply(t, "review-patch-json/reply.txt"))
	var branch map[string]any
	if err := json.Unmarshal([]byte(branchBody), &branch); err != nil {
		t.Fatalf("review-branch json: %v\n%s", err, branchBody)
	}
	if branch["complete"] != true {
		t.Fatalf("review-branch complete = %v", branch["complete"])
	}
	bfs, _ := branch["findings"].([]any)
	found := false
	for _, item := range bfs {
		if patch, ok := item.(map[string]any)["patch"].(string); ok && strings.Contains(patch, "+after") {
			found = true
		}
	}
	if !found {
		t.Fatalf("review-branch json has no patch\n%s", branchBody)
	}
}

func TestFixture_review_fixes_manifest(t *testing.T) {
	repo := newReviewRepo(t, true)
	runReviewCmd(t, repo, []string{repo}, readReply(t, "review-fixes-manifest/reply-review.txt"))
	first := readManifest(t, repo)
	if first.Source != "review" || first.Version != 1 {
		t.Fatalf("manifest = %+v", first)
	}
	if len(first.Entries) != 1 || !strings.Contains(first.Entries[0].Patch, "+after") {
		t.Fatalf("entries = %+v", first.Entries)
	}
	if first.Entries[0].SuggestedFix != "ADOPT-ME" {
		t.Fatalf("suggested_fix = %q", first.Entries[0].SuggestedFix)
	}
	if !containsStr(first.Files, "keep.txt") {
		t.Fatalf("files = %v", first.Files)
	}

	commitStaged(t, repo)
	_, _ = runReviewCmd(t, repo, []string{"review-branch", repo}, readReply(t, "review-fixes-manifest/reply-branch.txt"))
	second := readManifest(t, repo)
	if second.Source != "review-branch" {
		t.Fatalf("source = %q", second.Source)
	}
	if len(second.Entries) != 1 || !strings.Contains(second.Entries[0].Patch, "+branch-after") || strings.Contains(second.Entries[0].Patch, "+after\n") {
		t.Fatalf("branch manifest did not overwrite: %+v", second.Entries)
	}

	restage(t, repo)
	runReviewCmd(t, repo, []string{repo}, readReply(t, "review-fixes-manifest/reply-idea-only.txt"))
	if _, err := os.Stat(manifestPath(t, repo)); !os.IsNotExist(err) {
		t.Fatal("idea-only review left the previous manifest in place")
	}
}

func TestFixture_review_suggest_fixes_off(t *testing.T) {
	repo := newReviewRepo(t, false)
	old := []byte("{\"source\":\"review\",\"entries\":[{\"patch\":\"diff --git a/keep.txt b/keep.txt\\n\"}]}\n")
	if err := os.WriteFile(manifestPath(t, repo), old, 0o644); err != nil {
		t.Fatal(err)
	}
	body, note := runReviewCmd(t, repo, []string{repo}, readReply(t, "review-suggest-fixes-off/reply.txt"))
	if !strings.Contains(body, "> 建议修改: OFF-STILL-SUGGESTS") {
		t.Fatalf("one-line suggestion missing\n%s", body)
	}
	if strings.Contains(body, "补丁预览") || strings.Contains(body, "Patch preview") || strings.Contains(body, "可采纳") || strings.Contains(body, "adoptable") || strings.Contains(body, "diff --git") {
		t.Fatalf("suggest_fixes off showed a patch block\n%s", body)
	}
	if strings.Contains(note, "diff --git") || strings.Contains(note, "可采纳") || strings.Contains(note, "adoptable") {
		t.Fatalf("notification changed\n%s", note)
	}
	if _, err := os.Stat(manifestPath(t, repo)); !os.IsNotExist(err) {
		t.Fatal("suggest_fixes off left a manifest")
	}
}

func newReviewRepo(t *testing.T, suggest bool) string {
	t.Helper()
	repo := t.TempDir()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("STAI_LANG", "zh-CN")
	t.Setenv("STAI_MODEL", "test-model")
	t.Setenv("STAI_API_KEY", "test")
	t.Setenv("STAI_REVIEW_DETERMINISTIC", "false")
	t.Setenv("STAI_REVIEW_CACHE", "0")
	t.Setenv("STAI_REVIEW_SEED", "0")
	t.Setenv("STAI_REVIEW_VALIDATE_LOCATIONS", "false")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %s", args, out)
		}
	}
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
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("alpha\nbefore\nomega\nextra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "keep.txt")
	logPath := filepath.Join(t.TempDir(), "stai.log")
	suggestText := "true"
	if !suggest {
		suggestText = "false"
	}
	toml := "[review]\nsuggest_fixes = " + suggestText + "\nvalidate_locations = false\nnotify_max_findings = 0\ndeterministic = false\ncache = false\nseed = false\n\n[pre_push]\nbase_ref = \"main\"\n\n[log]\npath = \"" + logPath + "\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".stai.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func runReviewCmd(t *testing.T, repo string, args []string, reply string) (stdout, note string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": reply}}},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("STAI_BASE_URL", srv.URL)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	prev := notifyFn
	notifyFn = func(title, subtitle, body string) { note = body }
	t.Cleanup(func() { notifyFn = prev })
	stdout = captureStdout(t, func() {
		if len(args) > 0 && args[0] == "review-branch" {
			cmdReviewBranch(args[1:])
			return
		}
		cmdReview(args)
	})
	return stdout, note
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	fn()
	_ = w.Close()
	os.Stdout = old
	return <-done
}

func readReply(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readManifest(t *testing.T, repo string) applyfixes.Manifest {
	t.Helper()
	var m applyfixes.Manifest
	b := mustReadFile(t, manifestPath(t, repo))
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func manifestPath(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), "stai-review-fixes.json")
}

func commitStaged(t *testing.T, repo string) {
	t.Helper()
	cmd := exec.Command("git", "-C", repo, "commit", "-q", "-m", "topic")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("commit: %s", out)
	}
}

func restage(t *testing.T, repo string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("alpha\nbefore\nomega\nextra\nagain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", repo, "add", "--", "keep.txt")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("add: %s", out)
	}
}

func containsStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
