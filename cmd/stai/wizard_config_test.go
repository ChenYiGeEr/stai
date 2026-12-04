package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/config"
)

func withWizardInput(t *testing.T, input string) {
	t.Helper()
	prev := inputReader
	inputReader = bufio.NewReader(strings.NewReader(input))
	t.Cleanup(func() { inputReader = prev })
}

func TestWizardHelpers(t *testing.T) {
	if got := visibleLen("abc"); got != 3 {
		t.Errorf("visibleLen ascii = %d, want 3", got)
	}
	if got := visibleLen("\x1b[32m中文\x1b[0m"); got != 4 {
		t.Errorf("visibleLen cjk+ansi = %d, want 4", got)
	}
	if got := maskKey(""); got != "(empty)" {
		t.Errorf("maskKey empty = %q", got)
	}
	if got := maskKey("abcd"); got != "***" {
		t.Errorf("maskKey short = %q", got)
	}
	if got := maskKey("sk-12345678"); got != "***5678" {
		t.Errorf("maskKey long = %q", got)
	}
	if got := envDefault("envval", "fallback"); got != "envval" {
		t.Errorf("envDefault set = %q", got)
	}
	if got := envDefault("", "fallback"); got != "fallback" {
		t.Errorf("envDefault empty = %q", got)
	}

	t.Run("promptString", func(t *testing.T) {
		_ = pipeStdout(t)
		withWizardInput(t, "\ncustom\n")
		if got := promptString("URL", "http://default"); got != "http://default" {
			t.Errorf("empty prompt = %q, want default", got)
		}
		if got := promptString("URL", "http://default"); got != "custom" {
			t.Errorf("entered prompt = %q, want custom", got)
		}
	})

	t.Run("choose", func(t *testing.T) {
		_ = pipeStdout(t)
		withWizardInput(t, "bad\n99\n2\n\n")
		if got := choose("Pick", []string{"a", "b"}, 0); got != 1 {
			t.Errorf("choose valid = %d, want 1", got)
		}
		if got := choose("Pick", []string{"a", "b"}, 0); got != 0 {
			t.Errorf("choose default = %d, want 0", got)
		}
	})

	t.Run("multiSelect", func(t *testing.T) {
		_ = pipeStdout(t)
		withWizardInput(t, "\n0\nbad\n2,1,2\n")
		all := multiSelect("Actions", []string{"one", "two", "three"})
		if len(all) != 3 {
			t.Errorf("all = %v, want 3 items", all)
		}
		none := multiSelect("Actions", []string{"one", "two"})
		if len(none) != 0 {
			t.Errorf("none = %v, want empty", none)
		}
		picked := multiSelect("Actions", []string{"one", "two", "three"})
		if len(picked) != 2 || picked[0] != 1 || picked[1] != 0 {
			t.Errorf("picked = %v, want [1 0]", picked)
		}
	})

	t.Run("confirm", func(t *testing.T) {
		_ = pipeStdout(t)
		withWizardInput(t, "maybe\nn\n\nyes\n")
		if confirm("Proceed?", true) {
			t.Errorf("expected false for 'n'")
		}
		if !confirm("Proceed?", true) {
			t.Errorf("expected true for empty with defaultYes=true")
		}
		if !confirm("Proceed?", false) {
			t.Errorf("expected true for 'yes'")
		}
	})

	t.Run("printSummary", func(t *testing.T) {
		out := pipeStdout(t)
		cfg := config.Default()
		suffix := "9999"
		cfg.Provider.APIKey = "demo-" + suffix
		printSummary(cfg, nil)
		printSummary(cfg, sourceTreeActions(cfg.SourceTree))
		printSummary(cfg, sourceTreeActions(cfg.SourceTree)[:2])
		if !strings.Contains(out.String(), "***9999") {
			t.Errorf("printSummary missing masked key:\n%s", out.String())
		}
	})
}

func TestCmdConfigPathAndNonTTY(t *testing.T) {
	home := isolateHome(t)

	out := pipeStdout(t)
	code := runExit(func() { cmdConfig([]string{"-path"}) })
	if code != 0 {
		t.Fatalf("cmdConfig -path exit = %d", code)
	}
	if !strings.Contains(out.String(), home) || !strings.Contains(out.String(), "config.toml") {
		t.Errorf("unexpected config path output: %q", out.String())
	}

	// Non-TTY stdin must exit 2 cleanly via exitFunc
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	prevIn := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = prevIn
		_ = r.Close()
	})

	stderr := pipeStderr(t)
	code = runExit(func() { cmdConfig(nil) })
	if code != 2 {
		t.Fatalf("cmdConfig non-TTY exit = %d, want 2 (stderr: %s)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "TTY") {
		t.Errorf("expected TTY message in stderr, got %q", stderr.String())
	}
}

func TestServeMCPProtocolLoop(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatal(err)
	}

	prevIn, prevOut := os.Stdin, os.Stdout
	os.Stdin = inR
	os.Stdout = outW
	t.Cleanup(func() {
		os.Stdin = prevIn
		os.Stdout = prevOut
		_ = inR.Close()
		_ = outR.Close()
	})

	payload := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{not valid json`,
		`{"jsonrpc":"2.0","id":3,"method":"does/not/exist"}`,
		"",
	}, "\n")
	go func() {
		_, _ = io.WriteString(inW, payload)
		_ = inW.Close()
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- serveMCP(config.Default(), context.Background())
		_ = outW.Close()
	}()

	rawOut, readErr := io.ReadAll(outR)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if serveErr := <-errCh; serveErr != nil {
		t.Fatalf("serveMCP returned error: %v", serveErr)
	}

	lines := strings.Split(strings.TrimSpace(string(rawOut)), "\n")
	// Expect 4 responses (notification produces no response).
	if len(lines) != 4 {
		t.Fatalf("got %d responses, want 4:\n%s", len(lines), string(rawOut))
	}

	var r0, r1, r2, r3 mcpResponse
	for i, dst := range []*mcpResponse{&r0, &r1, &r2, &r3} {
		if err := json.Unmarshal([]byte(lines[i]), dst); err != nil {
			t.Fatalf("line %d invalid json: %v (%s)", i, err, lines[i])
		}
	}
	if r0.Error != nil || r1.Error != nil {
		t.Fatalf("initialize/ping failed: r0=%+v r1=%+v", r0, r1)
	}
	if r2.Error == nil || r2.Error.Code != -32700 {
		t.Fatalf("malformed json expected -32700, got %+v", r2.Error)
	}
	if r3.Error == nil || r3.Error.Code != -32601 {
		t.Fatalf("unknown method expected -32601, got %+v", r3.Error)
	}
}
