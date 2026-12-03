package applyfixes

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

func TestMain(m *testing.M) {
	i18n.SetLang("zh-CN")
	os.Exit(m.Run())
}

type fixtureHooks struct {
	before         func(parent, repo string)
	mutate         func([]byte) []byte
	allowUntracked []string
	after          func(parent, repo, out string)
}

func TestFixture_apply_fixes_accept_from_review(t *testing.T) {
	runFixture(t, "apply-fixes-accept-from-review", fixtureHooks{})
}

func TestFixture_apply_fixes_accept_from_review_branch(t *testing.T) {
	runFixture(t, "apply-fixes-accept-from-review-branch", fixtureHooks{})
}

func TestFixture_apply_fixes_dry_run(t *testing.T) {
	runFixture(t, "apply-fixes-dry-run", fixtureHooks{})
}

func TestFixture_apply_fixes_dry_run_english(t *testing.T) {
	prev := i18n.Current()
	i18n.SetLang("en")
	t.Cleanup(func() { i18n.SetLang(prev) })
	runFixture(t, "apply-fixes-dry-run", fixtureHooks{})
}

func TestFixture_apply_fixes_skip(t *testing.T) {
	runFixture(t, "apply-fixes-skip", fixtureHooks{})
}

func TestFixture_apply_fixes_quit(t *testing.T) {
	runFixture(t, "apply-fixes-quit", fixtureHooks{})
}

func TestFixture_apply_fixes_check_fail(t *testing.T) {
	runFixture(t, "apply-fixes-check-fail", fixtureHooks{})
}

func TestFixture_apply_fixes_reject_escape_path(t *testing.T) {
	var abs string
	runFixture(t, "apply-fixes-reject-escape-path", fixtureHooks{
		before: func(parent, repo string) {
			outside := filepath.Join(parent, "outside")
			if err := os.MkdirAll(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			abs = filepath.Join(outside, "abs-escaped.txt")
			if err := os.Symlink(outside, filepath.Join(repo, "leak")); err != nil {
				t.Fatal(err)
			}
		},
		mutate: func(b []byte) []byte {
			return bytes.ReplaceAll(b, []byte("__ABSOLUTE__"), []byte(abs))
		},
		allowUntracked: []string{"leak"},
		after: func(parent, repo, out string) {
			outside := filepath.Join(parent, "outside")
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("outside directory was written: %v", entries)
			}
			if _, err := os.Stat(filepath.Join(parent, "escaped-outside.txt")); !os.IsNotExist(err) {
				t.Fatalf("path outside the repo was created: %v", err)
			}
			info, err := os.Lstat(filepath.Join(repo, "leak"))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode()&os.ModeSymlink == 0 {
				t.Fatal("leak symlink was replaced")
			}
			if blob, err := gitBytes(repo, "ls-files", "--", "leak"); err != nil || len(bytes.TrimSpace(blob)) != 0 {
				t.Fatalf("leak was staged: %q %v", blob, err)
			}
			for _, path := range []string{
				abs,
				filepath.Join(outside, "pwned.txt"),
				filepath.Join(parent, "escaped-outside.txt"),
			} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("escaped path exists: %s (%v)", path, err)
				}
			}
			if strings.Contains(out, "PWNED-") {
				t.Fatalf("rejected patch body was treated as a preview or a write\n%s", out)
			}
			for _, frag := range []string{"escaped-outside.txt", abs, "leak/pwned.txt", "not-in-review.txt"} {
				if !strings.Contains(out, frag) {
					t.Fatalf("reason for %s missing\n%s", frag, out)
				}
			}
			if !strings.Contains(out, i18n.T("apply_fixes_skip_outside", "leak/pwned.txt")) {
				t.Fatalf("symlink was not rejected as outside\n%s", out)
			}
			if !strings.Contains(out, i18n.T("apply_fixes_skip_not_in_diff", "not-in-review.txt")) {
				t.Fatalf("path outside this review diff was not rejected\n%s", out)
			}
			if walkContains(t, parent, "PWNED-") {
				t.Fatal("a rejected payload was written under the fixture parent")
			}
		},
	})
}

func runFixture(t *testing.T, id string, hooks fixtureHooks) {
	t.Helper()
	dir := filepath.Join("testdata", id)
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	parent, repo, gitDir := initRepoFrom(t, filepath.Join(dir, "repo"))
	if hooks.before != nil {
		hooks.before(parent, repo)
	}
	if hooks.mutate != nil {
		manifest = hooks.mutate(manifest)
	}
	manifestPath := filepath.Join(gitDir, ManifestName)
	if err := os.WriteFile(manifestPath, manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	var parsed Manifest
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		t.Fatal(err)
	}
	dry := fileExists(filepath.Join(dir, "dry-run"))
	indexBefore := mustRead(t, filepath.Join(gitDir, "index"))
	tracked := splitNUL(mustGit(t, repo, "ls-files", "-z"))
	type prior struct {
		data []byte
		mod  time.Time
	}
	original := map[string]prior{}
	for _, rel := range tracked {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		original[rel] = prior{data: mustRead(t, p), mod: st.ModTime()}
	}
	keys := mustRead(t, filepath.Join(dir, "keys.txt"))
	var out bytes.Buffer
	code := Run(context.Background(), Options{
		Repo:   repo,
		DryRun: dry,
		TTY:    true,
		In:     bytes.NewReader(keys),
		Out:    &out,
	})
	wantExit := atoiTrim(t, mustRead(t, filepath.Join(dir, "exit.txt")))
	if code != wantExit {
		t.Fatalf("exit %d, want %d\n%s", code, wantExit, out.String())
	}
	if !bytes.Equal(mustRead(t, manifestPath), manifest) {
		t.Fatal("manifest in .git was modified")
	}
	indexAfter := mustRead(t, filepath.Join(gitDir, "index"))
	if dry || parsed.Source == SourceReviewBranch {
		if !bytes.Equal(indexBefore, indexAfter) {
			t.Fatal("index bytes changed")
		}
	}
	allowed := map[string]bool{}
	for _, rel := range hooks.allowUntracked {
		allowed[rel] = true
	}
	for _, rel := range splitNUL(mustGit(t, repo, "ls-files", "--others", "--exclude-standard", "-z")) {
		if !allowed[rel] {
			t.Fatalf("unexpected untracked file %s", rel)
		}
	}
	for _, rel := range tracked {
		got := mustRead(t, filepath.Join(repo, filepath.FromSlash(rel)))
		want := original[rel].data
		expPath := filepath.Join(dir, "expected", filepath.FromSlash(rel))
		if fileExists(expPath) {
			want = mustRead(t, expPath)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s worktree\n got %q\nwant %q\n%s", rel, got, want, out.String())
		}
		if bytes.Equal(got, original[rel].data) {
			st, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatal(err)
			}
			if !st.ModTime().Equal(original[rel].mod) {
				t.Fatalf("mtime changed for unchanged %s", rel)
			}
		}
		staged := gitBlob(t, repo, ":"+rel)
		head := gitBlob(t, repo, "HEAD:"+rel)
		if !bytes.Equal(head, original[rel].data) {
			t.Fatalf("HEAD blob for %s changed", rel)
		}
		switch {
		case dry || parsed.Source == SourceReviewBranch:
			if !bytes.Equal(staged, head) {
				t.Fatalf("index blob for %s changed", rel)
			}
		case bytes.Equal(got, original[rel].data):
			if !bytes.Equal(staged, head) {
				t.Fatalf("unchanged %s was staged", rel)
			}
		default:
			if !bytes.Equal(staged, got) {
				t.Fatalf("accepted %s was not staged\nindex %q\nwork %q", rel, staged, got)
			}
		}
	}
	assertOutput(t, id, out.String())
	if hooks.after != nil {
		hooks.after(parent, repo, out.String())
	}
}

func assertOutput(t *testing.T, id, out string) {
	t.Helper()
	switch id {
	case "apply-fixes-accept-from-review":
		need(t, out, i18n.T("apply_fixes_source"))
		need(t, out, i18n.T("apply_fixes_preview"))
		need(t, out, "+ACCEPTED-FROM-REVIEW")
		need(t, out, "+NOT-ACCEPTED-FROM-REVIEW")
		need(t, out, i18n.T("apply_fixes_accepted_staged", "keep.txt"))
		need(t, out, i18n.T("apply_fixes_skipped"))
		need(t, out, i18n.T("apply_fixes_hint"))
		reject(t, out, i18n.T("apply_fixes_dry_kept"))
	case "apply-fixes-accept-from-review-branch":
		need(t, out, i18n.T("apply_fixes_source_branch"))
		need(t, out, "+ACCEPTED-FROM-BRANCH")
		need(t, out, i18n.T("apply_fixes_accepted", "keep.txt"))
		need(t, out, i18n.T("apply_fixes_skipped"))
		need(t, out, i18n.T("apply_fixes_hint"))
		reject(t, out, msgPrefix("apply_fixes_accepted_staged"))
	case "apply-fixes-dry-run":
		need(t, out, i18n.T("apply_fixes_dry_banner"))
		need(t, out, i18n.T("apply_fixes_preview"))
		need(t, out, i18n.T("apply_fixes_prompt"))
		need(t, out, "+DRY-ONE-SHOULD-NOT")
		need(t, out, "+DRY-TWO-SHOULD-NOT")
		if strings.Count(out, i18n.T("apply_fixes_dry_kept")) < 2 {
			t.Fatalf("dry-run did not keep both entries\n%s", out)
		}
		reject(t, out, i18n.T("apply_fixes_hint"))
		reject(t, out, msgPrefix("apply_fixes_accepted"))
		reject(t, out, msgPrefix("apply_fixes_accepted_staged"))
	case "apply-fixes-skip":
		need(t, out, "+SKIP-SHOULD-NOT")
		need(t, out, "+SKIP-ACCEPTED")
		need(t, out, i18n.T("apply_fixes_skipped"))
		need(t, out, i18n.T("apply_fixes_accepted_staged", "take-me.txt"))
		need(t, out, i18n.T("apply_fixes_hint"))
	case "apply-fixes-quit":
		need(t, out, "+QUIT-ACCEPTED")
		need(t, out, i18n.T("apply_fixes_accepted_staged", "first.txt"))
		need(t, out, i18n.T("apply_fixes_quit"))
		need(t, out, i18n.T("apply_fixes_hint"))
		reject(t, out, i18n.T("apply_fixes_accepted_staged", "second.txt"))
		reject(t, out, i18n.T("apply_fixes_accepted", "second.txt"))
	case "apply-fixes-check-fail":
		if strings.Count(out, "git apply --check") < 2 {
			t.Fatalf("check failure was not reported for both bad entries\n%s", out)
		}
		need(t, out, strings.Split(i18n.T("apply_fixes_skip_check", "\x00"), "\x00")[0])
		need(t, out, "+LATER-ACCEPTED")
		need(t, out, i18n.T("apply_fixes_accepted_staged", "later.txt"))
		need(t, out, i18n.T("apply_fixes_hint"))
		reject(t, out, "CHANGED-HUNK1")
		reject(t, out, "PAIR-SHOULD-NOT")
	case "apply-fixes-reject-escape-path":
		need(t, out, i18n.T("apply_fixes_accepted_staged", "keep.txt"))
		need(t, out, "+ESCAPE-ACCEPTED")
		need(t, out, i18n.T("apply_fixes_hint"))
	default:
		t.Fatalf("no output asserts for %s", id)
	}
}

func need(t *testing.T, out, frag string) {
	t.Helper()
	if frag == "" || !strings.Contains(out, frag) {
		t.Fatalf("missing %q\n%s", frag, out)
	}
}

func reject(t *testing.T, out, frag string) {
	t.Helper()
	if frag != "" && strings.Contains(out, frag) {
		t.Fatalf("forbidden %q\n%s", frag, out)
	}
}

func msgPrefix(key string) string {
	return strings.TrimSuffix(i18n.T(key, "\x00"), "\x00")
}

func initRepoFrom(t *testing.T, src string) (parent, repo, gitDir string) {
	t.Helper()
	neutralGit(t)
	parent = t.TempDir()
	repo = filepath.Join(parent, "repo")
	copyTree(t, src, repo)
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
	git("add", "--", ".")
	git("commit", "-q", "-m", "init")
	gitDir = strings.TrimSpace(string(mustGit(t, repo, "rev-parse", "--absolute-git-dir")))
	return parent, repo, gitDir
}

func neutralGit(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func mustGit(t *testing.T, repo string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", args, err)
	}
	return out
}

func gitBlob(t *testing.T, repo, rev string) []byte {
	t.Helper()
	return mustGit(t, repo, "cat-file", "blob", rev)
}

func gitBytes(repo string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"-C", repo}, args...)...).Output()
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func atoiTrim(t *testing.T, b []byte) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func splitNUL(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	parts := bytes.Split(b, []byte{0})
	var out []string
	for _, p := range parts {
		if len(p) > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

func walkContains(t *testing.T, root, frag string) bool {
	t.Helper()
	found := false
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || !info.Mode().IsRegular() {
			return nil
		}
		if strings.Contains(path, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if bytes.Contains(body, []byte(frag)) {
			found = true
		}
		return nil
	})
	return found
}
