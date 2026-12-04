package git

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindPRTemplateAutoDiscovery(t *testing.T) {
	dir := initRepo(t)

	// No template initially.
	rel, body, err := FindPRTemplate(dir, "")
	if err != nil || rel != "" || body != "" {
		t.Fatalf("expected empty result without template, got rel=%q body=%q err=%v", rel, body, err)
	}

	// Fallback docs template discovered.
	docsDir := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "pull_request_template.md"), []byte("## Docs PR\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, body, err = FindPRTemplate(dir, "")
	if err != nil || rel != "docs/pull_request_template.md" || body != "## Docs PR" {
		t.Fatalf("got rel=%q body=%q err=%v", rel, body, err)
	}

	// Higher-priority .github template wins.
	ghDir := filepath.Join(dir, ".github")
	if err := os.MkdirAll(ghDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ghDir, "pull_request_template.md"), []byte("## Motivation\n\n## Checklist\n- [ ] Tests\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, body, err = FindPRTemplate(dir, "")
	if err != nil || rel != ".github/pull_request_template.md" || body == "" {
		t.Fatalf("expected .github template to win, got rel=%q body=%q err=%v", rel, body, err)
	}
}

func TestFindPRTemplateExplicitAndContainment(t *testing.T) {
	dir := initRepo(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Explicit path inside repo works.
	custom := filepath.Join(dir, "custom_pr.md")
	if err := os.WriteFile(custom, []byte("### Why\n### How\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, body, err := FindPRTemplate(dir, "custom_pr.md")
	if err != nil || rel != "custom_pr.md" || body != "### Why\n### How" {
		t.Fatalf("explicit template failed: rel=%q body=%q err=%v", rel, body, err)
	}

	// Explicit path outside repo must be rejected.
	if _, _, err := FindPRTemplate(dir, outside); err == nil {
		t.Fatal("expected explicit template outside repo to be rejected")
	}

	// Symlink escaping repo must also be rejected.
	link := filepath.Join(dir, "escape.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FindPRTemplate(dir, "escape.md"); err == nil {
		t.Fatal("expected symlink escaping repo to be rejected")
	}
}
