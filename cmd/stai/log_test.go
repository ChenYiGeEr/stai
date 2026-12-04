package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLogfRotatesWhenExceedingLimit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "nested", "stai.log")

	logMu.Lock()
	prevPath, prevMax := logPath, logMaxBytes
	logPath = p
	logMaxBytes = 120
	logMu.Unlock()
	t.Cleanup(func() {
		logMu.Lock()
		logPath = prevPath
		logMaxBytes = prevMax
		logMu.Unlock()
	})

	logf("first line %s", strings.Repeat("a", 80))
	logf("second line\ninjected")
	logf("third line %s", strings.Repeat("b", 80))

	rotated, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("expected rotated backup file %s.1: %v", p, err)
	}
	if !strings.Contains(string(rotated), "first line") {
		t.Errorf("rotated log missing first line: %q", rotated)
	}
	current, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("reading current log %s: %v", p, err)
	}
	if !strings.Contains(string(current), "third line") {
		t.Errorf("current log missing third line: %q", current)
	}
	if strings.Contains(string(rotated)+string(current), "\ninjected") {
		t.Errorf("newline was not escaped in log output")
	}
	if info, err := os.Stat(p); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("log file perm = %o, want 0600", info.Mode().Perm())
	}
}

func TestLogfConcurrentSafe(t *testing.T) {
	p := filepath.Join(t.TempDir(), "concurrent.log")

	logMu.Lock()
	prevPath, prevMax := logPath, logMaxBytes
	logPath = p
	logMaxBytes = 1024 * 1024
	logMu.Unlock()
	t.Cleanup(func() {
		logMu.Lock()
		logPath = prevPath
		logMaxBytes = prevMax
		logMu.Unlock()
	})

	var wg sync.WaitGroup
	const goroutines = 8
	const perG = 10
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perG; i++ {
				logf("worker=%d seq=%d", id, i)
			}
		}(g)
	}
	wg.Wait()

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != goroutines*perG {
		t.Errorf("got %d log lines, want %d", len(lines), goroutines*perG)
	}
}
