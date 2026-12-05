package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectRepoSnapshot(t *testing.T) {
	nonRepo := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(nonRepo))
	if _, err := CollectRepoSnapshot(nonRepo); err == nil {
		t.Fatal("expected CollectRepoSnapshot to fail outside a git repo")
	}

	repo := initRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "feat: initial commit")

	// Clean snapshot
	clean, err := CollectRepoSnapshot(repo)
	if err != nil {
		t.Fatalf("CollectRepoSnapshot clean: %v", err)
	}
	if clean.Dirty {
		t.Errorf("expected clean repo, got Dirty=true status=%q", clean.Status)
	}
	if !strings.Contains(clean.RecentLog, "initial commit") {
		t.Errorf("RecentLog missing commit: %q", clean.RecentLog)
	}
	if clean.Reflog == "" {
		t.Errorf("expected non-empty reflog")
	}

	// Dirty snapshot
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, err := CollectRepoSnapshot(repo)
	if err != nil {
		t.Fatalf("CollectRepoSnapshot dirty: %v", err)
	}
	if !dirty.Dirty || !strings.Contains(dirty.Badge(), "*") {
		t.Errorf("expected dirty badge with '*', got %q", dirty.Badge())
	}
	prompt := dirty.FormatForPrompt(4000)
	if !strings.Contains(prompt, "a.txt") || !strings.Contains(prompt, "initial commit") {
		t.Errorf("unexpected snapshot prompt:\n%s", prompt)
	}
	short := dirty.FormatForPrompt(60)
	if !strings.Contains(short, "truncated") {
		t.Errorf("expected truncated note for small maxBytes, got:\n%s", short)
	}
}
