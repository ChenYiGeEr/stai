package applyfixes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func TestNoTTYDoesNotWrite(t *testing.T) {
	_, repo, gitDir := newRepo(t, map[string]string{"keep.txt": "before\n"})
	writeManifest(t, gitDir, Manifest{
		Version: 1,
		Source:  SourceReview,
		Files:   []string{"keep.txt"},
		Entries: []Entry{{Patch: onePatch("keep.txt", "before", "NO-TTY")}},
	})
	index := mustRead(t, filepath.Join(gitDir, "index"))
	var out bytes.Buffer
	code := Run(context.Background(), Options{
		Repo: repo, TTY: false, In: strings.NewReader("a\n"), Out: &out,
	})
	if code != 1 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), i18n.T("apply_fixes_no_tty")) {
		t.Fatalf("stdout = %s", out.String())
	}
	if string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "before\n" {
		t.Fatal("worktree changed")
	}
	if !bytes.Equal(mustRead(t, filepath.Join(gitDir, "index")), index) {
		t.Fatal("index changed")
	}
}

func TestMissingManifest(t *testing.T) {
	_, repo, _ := newRepo(t, map[string]string{"keep.txt": "before\n"})
	index := gitIndex(t, repo)
	var out bytes.Buffer
	code := Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("a\n"), Out: &out})
	if code != 1 || !strings.Contains(out.String(), i18n.T("apply_fixes_manifest_missing", ".git/"+ManifestName)) {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	if !bytes.Equal(gitIndex(t, repo), index) || string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "before\n" {
		t.Fatal("repo changed")
	}
}

func TestBadManifestAndNoAdoptablePatch(t *testing.T) {
	_, repo, gitDir := newRepo(t, map[string]string{"keep.txt": "before\n"})
	index := gitIndex(t, repo)
	writeManifest(t, gitDir, Manifest{Version: 1, Source: "nope", Files: []string{"keep.txt"}, Entries: []Entry{{Patch: onePatch("keep.txt", "before", "X")}}})
	var out bytes.Buffer
	code := Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("a\n"), Out: &out})
	if code != 1 || !strings.Contains(out.String(), i18n.T("apply_fixes_manifest_bad", "source \"nope\"")) {
		t.Fatalf("bad source exit %d\n%s", code, out.String())
	}
	writeManifest(t, gitDir, Manifest{Version: 1, Source: SourceReview, Files: []string{"keep.txt"}})
	out.Reset()
	code = Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("a\n"), Out: &out})
	if code != 1 || !strings.Contains(out.String(), i18n.T("apply_fixes_none")) {
		t.Fatalf("empty exit %d\n%s", code, out.String())
	}
	writeManifest(t, gitDir, Manifest{Version: 1, Source: SourceReview, Files: []string{"keep.txt"}, Entries: []Entry{{Patch: "just a sentence\n"}}})
	out.Reset()
	code = Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("a\n"), Out: &out})
	if code != 1 || !strings.Contains(out.String(), i18n.T("apply_fixes_none")) {
		t.Fatalf("sentence exit %d\n%s", code, out.String())
	}
	if !bytes.Equal(gitIndex(t, repo), index) || string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "before\n" {
		t.Fatal("repo changed")
	}
}

func TestPreviewAgainDoesNotWrite(t *testing.T) {
	_, repo, gitDir := newRepo(t, map[string]string{"keep.txt": "before\n"})
	writeManifest(t, gitDir, Manifest{
		Version: 1, Source: SourceReview, Files: []string{"keep.txt"},
		Entries: []Entry{{Patch: onePatch("keep.txt", "before", "PREVIEW-ONLY")}},
	})
	index := gitIndex(t, repo)
	var out bytes.Buffer
	code := Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("pq"), Out: &out})
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	if strings.Count(out.String(), i18n.T("apply_fixes_preview")) < 2 {
		t.Fatalf("p did not preview again\n%s", out.String())
	}
	if strings.Contains(out.String(), msgPrefix("apply_fixes_accepted")) {
		t.Fatalf("p or q wrote\n%s", out.String())
	}
	if string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "before\n" || !bytes.Equal(gitIndex(t, repo), index) {
		t.Fatal("p/q changed the repo")
	}
}

func TestUnknownKeyDoesNotWrite(t *testing.T) {
	_, repo, gitDir := newRepo(t, map[string]string{"keep.txt": "before\n"})
	writeManifest(t, gitDir, Manifest{
		Version: 1, Source: SourceReview, Files: []string{"keep.txt"},
		Entries: []Entry{{Patch: onePatch("keep.txt", "before", "VIA-A")}},
	})
	var out bytes.Buffer
	code := Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("xa"), Out: &out})
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), i18n.T("apply_fixes_unknown_key", "x")) {
		t.Fatalf("unknown key not reported\n%s", out.String())
	}
	if string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "VIA-A\n" {
		t.Fatalf("file = %q", mustRead(t, filepath.Join(repo, "keep.txt")))
	}
}

func TestAutoApplyConfigDoesNotWrite(t *testing.T) {
	_, repo, gitDir := newRepo(t, map[string]string{
		"keep.txt":   "before\n",
		".stai.toml": "auto_apply = true\n",
	})
	writeManifest(t, gitDir, Manifest{
		Version: 1, Source: SourceReview, Files: []string{"keep.txt"},
		Entries: []Entry{{Patch: onePatch("keep.txt", "before", "AUTO")}},
	})
	index := gitIndex(t, repo)
	var out bytes.Buffer
	code := Run(context.Background(), Options{Repo: repo, TTY: true, In: strings.NewReader("q"), Out: &out})
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	if string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "before\n" || !bytes.Equal(gitIndex(t, repo), index) {
		t.Fatal("auto_apply wrote without a")
	}
}

func TestApplyEntryRestoresHalfWrite(t *testing.T) {
	_, repo, gitDir := newRepo(t, map[string]string{"keep.txt": "before\n"})
	index := gitIndex(t, repo)
	err := applyEntry(context.Background(), repo, gitDir, onePatch("keep.txt", "before", "after"), []string{"keep.txt"}, true, func() error {
		if writeErr := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("HALF-APPLIED\n"), 0o644); writeErr != nil {
			return writeErr
		}
		return errors.New("boom")
	})
	if err == nil {
		t.Fatal("expected hook error")
	}
	if string(mustRead(t, filepath.Join(repo, "keep.txt"))) != "before\n" {
		t.Fatalf("half-applied file left behind: %q", mustRead(t, filepath.Join(repo, "keep.txt")))
	}
	if !bytes.Equal(gitIndex(t, repo), index) {
		t.Fatal("index changed after a failed write")
	}
}

func TestPathInsideRejectsSymlinkEscape(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	outside := filepath.Join(parent, "outside")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "keep.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "leak")); err != nil {
		t.Fatal(err)
	}
	if !pathInsideWorktree(repo, "keep.txt") {
		t.Fatal("keep.txt should stay inside")
	}
	if pathInsideWorktree(repo, "leak/pwned.txt") {
		t.Fatal("symlink path was treated as inside")
	}
	if pathInsideWorktree(repo, "../escaped-outside.txt") {
		t.Fatal(".. path was treated as inside")
	}
}

func newRepo(t *testing.T, files map[string]string) (parent, repo, gitDir string) {
	t.Helper()
	src := t.TempDir()
	for name, body := range files {
		path := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return initRepoFrom(t, src)
}

func writeManifest(t *testing.T, gitDir string, m Manifest) {
	t.Helper()
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	body = append(body, '\n')
	if err := os.WriteFile(filepath.Join(gitDir, ManifestName), body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitIndex(t *testing.T, repo string) []byte {
	t.Helper()
	gitDir := strings.TrimSpace(string(mustGit(t, repo, "rev-parse", "--absolute-git-dir")))
	return mustRead(t, filepath.Join(gitDir, "index"))
}

func onePatch(path, old, new string) string {
	return "diff --git a/" + path + " b/" + path + "\n" +
		"--- a/" + path + "\n" +
		"+++ b/" + path + "\n" +
		"@@ -1 +1 @@\n" +
		"-" + old + "\n" +
		"+" + new + "\n"
}
