package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewTreeSnapshotsAndSafety(t *testing.T) {
	dir := initRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("tracked.txt", "index-one\n")
	run("add", "tracked.txt")
	run("commit", "-m", "base")
	write("tracked.txt", "staged-two\n")
	run("add", "tracked.txt")
	write("tracked.txt", "worktree-three\n")

	indexTree := ReviewTree{Dir: dir, Kind: ReviewSnapshotIndex}
	got, err := indexTree.ReadFile("tracked.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "staged-two\n" {
		t.Fatalf("index read = %q, want staged content", got)
	}

	headTree := ReviewTree{Dir: dir, Kind: ReviewSnapshotHEAD}
	got, err = headTree.ReadFile("tracked.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "index-one\n" {
		t.Fatalf("HEAD read = %q, want committed content", got)
	}

	rev, err := ResolveReviewTreeRev("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	revTree := ReviewTree{Dir: dir, Kind: ReviewSnapshotRev, Rev: rev}
	got, err = revTree.ReadFile("tracked.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "index-one\n" {
		t.Fatalf("rev read = %q", got)
	}

	if _, err := indexTree.ReadFile("../tracked.txt", 0); err == nil {
		t.Fatal("expected escaping path to fail")
	}
	if _, err := indexTree.ReadFile("/etc/passwd", 0); err == nil {
		t.Fatal("expected absolute path to fail")
	}

	write("blob.bin", "a\xffb")
	run("add", "blob.bin")
	if _, err := indexTree.ReadFile("blob.bin", 0); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("non-utf8 error = %v", err)
	}

	if err := os.Symlink("tracked.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	run("add", "link.txt")
	if _, err := indexTree.ReadFile("link.txt", 0); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink error = %v", err)
	}

	big := strings.Repeat("x", (2<<20)+8)
	write("big.txt", big)
	run("add", "big.txt")
	if _, err := indexTree.ReadFile("big.txt", 0); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversize error = %v", err)
	}

	files, err := indexTree.ListFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("expected indexed files")
	}

	hits, truncated, err := indexTree.Grep("staged-two", 50)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) == 0 || !strings.Contains(hits[0], "tracked.txt") {
		t.Fatalf("grep hits = %v truncated=%v", hits, truncated)
	}
	if _, _, err := indexTree.Grep("  ", 50); err == nil {
		t.Fatal("empty query should fail")
	}

	end, err := ResolveReviewTreeRev("HEAD~0..HEAD")
	if err != nil || end != "HEAD" {
		t.Fatalf("range end = %q err=%v", end, err)
	}
}
