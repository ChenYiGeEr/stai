package git

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=stai", "GIT_AUTHOR_EMAIL=test@example.test",
			"GIT_COMMITTER_NAME=stai", "GIT_COMMITTER_EMAIL=test@example.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("symbolic-ref", "HEAD", "refs/heads/main")
	run("config", "user.email", "test@example.test")
	run("config", "user.name", "stai")
	return dir
}

func TestStagedDiffDir(t *testing.T) {
	dir := initRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff, err := StagedDiffDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) != 0 {
		t.Fatal("expected empty diff before staging")
	}
	exec.Command("git", "-C", dir, "add", "a.txt").Run()
	diff, err = StagedDiffDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) == 0 {
		t.Fatal("expected non-empty staged diff")
	}
}

func TestBranchDiffDir(t *testing.T) {
	dir := initRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// Commit on main.
	os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644)
	run("add", "base.txt")
	run("commit", "-m", "base")

	// Create and switch to a feature branch.
	run("checkout", "-b", "feature")
	os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("feature\n"), 0o644)
	run("add", "feature.txt")
	run("commit", "-m", "feature")

	diff, err := BranchDiffDir(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) == 0 {
		t.Fatal("expected non-empty branch diff")
	}

	// No commits ahead should yield empty diff without error.
	diff, err = BranchDiffDir(dir, "feature")
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) != 0 {
		t.Fatalf("expected empty diff when comparing branch to itself, got:\n%s", diff)
	}
}

func TestWorkingTreeDiffDir(t *testing.T) {
	dir := initRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	os.WriteFile(filepath.Join(dir, "committed.txt"), []byte("committed\n"), 0o644)
	run("add", "committed.txt")
	run("commit", "-m", "committed")

	diff, err := WorkingTreeDiffDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) != 0 {
		t.Fatal("expected empty diff with a clean working tree")
	}

	// Modify a tracked file (git diff HEAD covers staged + unstaged tracked).
	os.WriteFile(filepath.Join(dir, "committed.txt"), []byte("changed\n"), 0o644)
	diff, err = WorkingTreeDiffDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff) == 0 {
		t.Fatal("expected non-empty working tree diff")
	}
}

func TestLastTagAndLogRange(t *testing.T) {
	dir := initRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	cwd, _ := os.Getwd()
	os.Chdir(dir)
	t.Cleanup(func() { os.Chdir(cwd) })

	if _, err := LastTag(); err == nil {
		t.Fatal("expected error when no tags exist")
	}

	os.WriteFile(filepath.Join(dir, "v1.txt"), []byte("v1\n"), 0o644)
	run("add", "v1.txt")
	run("commit", "-m", "first")
	run("tag", "v1.0.0")

	os.WriteFile(filepath.Join(dir, "v2.txt"), []byte("v2\n"), 0o644)
	run("add", "v2.txt")
	run("commit", "-m", "second")

	// LastTag should see v1.0.0 (git describe returns the nearest tag).
	tag, err := LastTag()
	if err != nil {
		t.Fatal(err)
	}
	if tag != "v1.0.0" {
		t.Errorf("LastTag = %q, want v1.0.0", tag)
	}

	// LogRange should return the commit since the tag.
	out, err := LogRange("v1.0.0", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte("second")) {
		t.Errorf("LogRange missing commit: %s", out)
	}
	if bytes.Contains(out, []byte("first")) {
		t.Errorf("LogRange should not include commits before the tag: %s", out)
	}

	// LogRange should reject an empty until ref.
	if _, err := LogRange("v1.0.0", ""); err == nil {
		t.Fatal("expected error for empty until")
	}

	// Dir variants should work without changing cwd.
	cwd2, _ := os.Getwd()
	tag2, err := LastTagDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if tag2 != "v1.0.0" {
		t.Errorf("LastTagDir = %q, want v1.0.0", tag2)
	}
	out2, err := LogRangeDir("v1.0.0", "HEAD", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out2, []byte("second")) {
		t.Errorf("LogRangeDir missing commit: %s", out2)
	}
	if after, _ := os.Getwd(); after != cwd2 {
		t.Errorf("LogRangeDir changed cwd: %s", after)
	}
}

func TestDiffDirExclude(t *testing.T) {
	dir := initRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	// Base commit on main so BranchDiffDirExclude and WorkingTreeDiffDirExclude work.
	os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644)
	run("add", "base.txt")
	run("commit", "-m", "base")
	run("checkout", "-b", "feat")

	sub := filepath.Join(dir, "sub")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(dir, "go.sum"), []byte("h1:sum\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "package-lock.json"), []byte("{}\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "app.min.js"), []byte("var a=1;\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "main.go"), []byte("package sub\n"), 0o644)
	run("add", ".")

	exclude := []string{"go.sum", "package-lock.json", "*.min.js"}

	// StagedDiffDirExclude from nested subdir must still include repo files and exclude patterns.
	staged, err := StagedDiffDirExclude(sub, exclude)
	if err != nil {
		t.Fatalf("StagedDiffDirExclude: %v", err)
	}
	if !bytes.Contains(staged, []byte("sub/main.go")) {
		t.Errorf("expected sub/main.go in staged diff, got:\n%s", staged)
	}
	for _, banned := range []string{"go.sum", "package-lock.json", "app.min.js"} {
		if bytes.Contains(staged, []byte(banned)) {
			t.Errorf("staged diff should have excluded %s:\n%s", banned, staged)
		}
	}

	// WorkingTreeDiffDirExclude also excludes the same patterns.
	wt, err := WorkingTreeDiffDirExclude(dir, exclude)
	if err != nil {
		t.Fatalf("WorkingTreeDiffDirExclude: %v", err)
	}
	if !bytes.Contains(wt, []byte("sub/main.go")) || bytes.Contains(wt, []byte("go.sum")) {
		t.Errorf("unexpected working tree diff:\n%s", wt)
	}

	// Commit and verify BranchDiffDirExclude.
	run("commit", "-m", "feat")
	branch, err := BranchDiffDirExclude(dir, "main", exclude)
	if err != nil {
		t.Fatalf("BranchDiffDirExclude: %v", err)
	}
	if !bytes.Contains(branch, []byte("sub/main.go")) {
		t.Errorf("expected sub/main.go in branch diff, got:\n%s", branch)
	}
	for _, banned := range []string{"go.sum", "package-lock.json", "app.min.js"} {
		if bytes.Contains(branch, []byte(banned)) {
			t.Errorf("branch diff should have excluded %s:\n%s", banned, branch)
		}
	}

	if _, err := BranchDiffDirExclude(dir, "--output=/tmp/evil", nil); err == nil {
		t.Fatal("expected flag-like baseRef to be rejected")
	}
	if _, err := LogRangeDir("--all", "HEAD", dir); err == nil {
		t.Fatal("expected flag-like since ref to be rejected")
	}
}

func TestHistoricalAndLineHistory(t *testing.T) {
	dir := initRepo(t)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(bytes.TrimSpace(out))
	}

	// Root commit
	os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v1\")\n}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "go.sum"), []byte("h1:v1\n"), 0o644)
	run("add", ".")
	run("commit", "-m", "feat: initial app")
	rootSHA := run("rev-parse", "HEAD")

	// Branch with 2 commits
	run("checkout", "-b", "feat-work")
	os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "go.sum"), []byte("h1:v2\n"), 0o644)
	run("add", ".")
	run("commit", "-m", "fix: switch to v2")
	secondSHA := run("rev-parse", "HEAD")

	os.WriteFile(filepath.Join(dir, "app.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v3\")\n}\n"), 0o644)
	run("add", "app.go")
	run("commit", "-m", "feat: upgrade to v3")
	thirdSHA := run("rev-parse", "HEAD")

	// Root commit single-rev diff (must work without parent!)
	rootDiff, err := RevDiffDirExclude(dir, rootSHA, []string{"go.sum"})
	if err != nil {
		t.Fatalf("RevDiffDirExclude root: %v", err)
	}
	if !bytes.Contains(rootDiff, []byte("app.go")) || bytes.Contains(rootDiff, []byte("go.sum")) {
		t.Errorf("unexpected root rev diff:\n%s", rootDiff)
	}

	// Single non-root commit diff with exclude
	secondDiff, err := RevDiffDirExclude(dir, secondSHA, []string{"go.sum"})
	if err != nil {
		t.Fatalf("RevDiffDirExclude single: %v", err)
	}
	if !bytes.Contains(secondDiff, []byte("v2")) || bytes.Contains(secondDiff, []byte("go.sum")) {
		t.Errorf("unexpected single rev diff:\n%s", secondDiff)
	}

	// Range diff
	rangeDiff, err := RevDiffDirExclude(dir, rootSHA+".."+thirdSHA, []string{"go.sum"})
	if err != nil {
		t.Fatalf("RevDiffDirExclude range: %v", err)
	}
	if !bytes.Contains(rangeDiff, []byte("v3")) || bytes.Contains(rangeDiff, []byte("go.sum")) {
		t.Errorf("unexpected range rev diff:\n%s", rangeDiff)
	}

	// ShowCommitDir
	showOut, err := ShowCommitDir(dir, secondSHA, []string{"go.sum"})
	if err != nil {
		t.Fatalf("ShowCommitDir: %v", err)
	}
	if !bytes.Contains(showOut, []byte("fix: switch to v2")) || !bytes.Contains(showOut, []byte("v2")) || bytes.Contains(showOut, []byte("go.sum")) {
		t.Errorf("unexpected ShowCommitDir output:\n%s", showOut)
	}

	// LineHistoryDir
	hist, err := LineHistoryDir(dir, "app.go", 3, 5, 5)
	if err != nil {
		t.Fatalf("LineHistoryDir: %v", err)
	}
	if !bytes.Contains(hist, []byte("upgrade to v3")) || !bytes.Contains(hist, []byte("switch to v2")) {
		t.Errorf("unexpected LineHistoryDir output:\n%s", hist)
	}

	// BranchLogDir
	blog, err := BranchLogDir(dir, "main")
	if err != nil {
		t.Fatalf("BranchLogDir: %v", err)
	}
	if !bytes.Contains(blog, []byte("fix: switch to v2")) || !bytes.Contains(blog, []byte("feat: upgrade to v3")) {
		t.Errorf("unexpected BranchLogDir output:\n%s", blog)
	}

	// Option injection & invalid argument guards
	if _, err := RevDiffDirExclude(dir, "--stat", nil); err == nil {
		t.Error("expected flag-like rev to be rejected by RevDiffDirExclude")
	}
	if _, err := ShowCommitDir(dir, "--format=raw", nil); err == nil {
		t.Error("expected flag-like rev to be rejected by ShowCommitDir")
	}
	if _, err := BranchLogDir(dir, "--all"); err == nil {
		t.Error("expected flag-like baseRef to be rejected by BranchLogDir")
	}
	if _, err := LineHistoryDir(dir, "app.go", 0, 5, 5); err == nil {
		t.Error("expected startLine <= 0 to be rejected")
	}
	if _, err := LineHistoryDir(dir, "app.go", 5, 3, 5); err == nil {
		t.Error("expected endLine < startLine to be rejected")
	}
	if _, err := LineHistoryDir(dir, "-evil.go", 1, 2, 5); err == nil {
		t.Error("expected flag-like file path to be rejected")
	}
}
