package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"stai/internal/i18n"
)

func TestApplyFixesRejectsBulkFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--all"},
		{"--yes"},
		{"--dry-run", "--yes"},
		{"--all=true"},
		{"repo", "extra"},
	} {
		repo, dry, code, help := parseApplyFixesArgs(args)
		if help || code != 2 || repo != "" || dry {
			t.Fatalf("%q: repo=%q dry=%v code=%d help=%v", args, repo, dry, code, help)
		}
	}
}

func TestApplyFixesParsesRepoAndDryRun(t *testing.T) {
	repo, dry, code, help := parseApplyFixesArgs([]string{"--dry-run", "/tmp/repo"})
	if help || code != 0 || !dry || repo != "/tmp/repo" {
		t.Fatalf("flag first: repo=%q dry=%v code=%d help=%v", repo, dry, code, help)
	}
	repo, dry, code, help = parseApplyFixesArgs([]string{"/tmp/repo", "--dry-run"})
	if help || code != 0 || !dry || repo != "/tmp/repo" {
		t.Fatalf("repo first: repo=%q dry=%v code=%d help=%v", repo, dry, code, help)
	}
	repo, dry, code, help = parseApplyFixesArgs(nil)
	if help || code != 0 || dry || repo != "" {
		t.Fatalf("bare: repo=%q dry=%v code=%d help=%v", repo, dry, code, help)
	}
}

func TestApplyFixesHelp(t *testing.T) {
	t.Setenv("STAI_LANG", "zh-CN")
	t.Cleanup(func() { i18n.SetLang("zh-CN") })
	var stdout, stderr bytes.Buffer
	if code := runApplyFixes([]string{"-h"}, bytes.NewReader(nil), &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "stai apply-fixes") || !strings.Contains(stderr.String(), "[a]") {
		t.Fatalf("help = %s", stderr.String())
	}
}

func TestApplyFixesNoTTYDoesNotWrite(t *testing.T) {
	t.Setenv("STAI_LANG", "zh-CN")
	t.Cleanup(func() { i18n.SetLang("zh-CN") })
	repo := initApplyRepo(t)
	keep := filepath.Join(repo, "keep.txt")
	before := mustReadFile(t, keep)
	index := mustReadFile(t, filepath.Join(repo, ".git", "index"))
	writeApplyManifest(t, repo, "review", []string{"keep.txt"}, []byte(oneLinePatch("keep.txt", "before", "AFTER-NO-TTY")))
	var stdout, stderr bytes.Buffer
	code := runApplyFixes([]string{"--dry-run", repo}, strings.NewReader("a\n"), &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), i18n.T("apply_fixes_no_tty")) {
		t.Fatalf("stdout = %s", stdout.String())
	}
	if !bytes.Equal(mustReadFile(t, keep), before) {
		t.Fatal("worktree changed without a TTY")
	}
	if !bytes.Equal(mustReadFile(t, filepath.Join(repo, ".git", "index")), index) {
		t.Fatal("index changed without a TTY")
	}
}

func TestApplyFixesEnglishNoTTY(t *testing.T) {
	t.Setenv("STAI_LANG", "en")
	t.Cleanup(func() { i18n.SetLang("zh-CN") })
	repo := initApplyRepo(t)
	var stdout, stderr bytes.Buffer
	code := runApplyFixes([]string{repo}, bytes.NewReader(nil), &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stdout.String(), "stdin is not a terminal") {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestApplyFixesNotARepo(t *testing.T) {
	t.Setenv("STAI_LANG", "zh-CN")
	t.Cleanup(func() { i18n.SetLang("zh-CN") })
	var stdout, stderr bytes.Buffer
	dir := t.TempDir()
	code := runApplyFixes([]string{dir}, bytes.NewReader(nil), &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), i18n.T("apply_fixes_not_repo", dir)) && !strings.Contains(stdout.String(), "不是 git 仓库") {
		t.Fatalf("stdout = %s", stdout.String())
	}
}

func TestHooksAndMCPDoNotCallApplyFixes(t *testing.T) {
	for _, name := range []string{"hook_cmds.go", "mcp.go", "install_cmds.go", "mergetool.go", "review_loop_gen.go"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("apply-fixes")) || bytes.Contains(b, []byte("applyfixes")) || bytes.Contains(b, []byte("stai-review-fixes")) {
			t.Fatalf("%s must not call apply-fixes or write the review manifest", name)
		}
	}
	b, err := os.ReadFile("review_cmds.go")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("apply-fixes")) || bytes.Contains(b, []byte("cmdApplyFixes")) {
		t.Fatal("review must write the manifest without invoking apply-fixes")
	}
}

func initApplyRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %s", args, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "stai-test@example.com")
	git("config", "user.name", "stai-test")
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "keep.txt")
	git("commit", "-q", "-m", "init")
	return repo
}

func writeApplyManifest(t *testing.T, repo, source string, files []string, patch []byte) {
	t.Helper()
	cmd := exec.Command("git", "-C", repo, "rev-parse", "--absolute-git-dir")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	body := "{\n  \"version\": 1,\n  \"source\": \"" + source + "\",\n  \"files\": [\"" + strings.Join(files, "\", \"") + "\"],\n  \"entries\": [{\"patch\": " + jsonString(string(patch)) + "}]\n}\n"
	path := filepath.Join(strings.TrimSpace(string(out)), "stai-review-fixes.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func oneLinePatch(path, old, new string) string {
	return "diff --git a/" + path + " b/" + path + "\n" +
		"--- a/" + path + "\n" +
		"+++ b/" + path + "\n" +
		"@@ -1 +1 @@\n" +
		"-" + old + "\n" +
		"+" + new + "\n"
}

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
