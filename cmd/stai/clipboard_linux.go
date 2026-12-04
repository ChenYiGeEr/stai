//go:build linux

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// writeClipboard puts msg on the Wayland or X11 clipboard using the first
// available clipboard utility (wl-copy, xclip, or xsel).
func writeClipboard(msg string) error {
	type tool struct {
		name string
		args []string
	}
	var candidates []tool
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		candidates = append(candidates, tool{"wl-copy", nil})
	}
	candidates = append(candidates,
		tool{"xclip", []string{"-selection", "clipboard"}},
		tool{"xsel", []string{"--clipboard", "--input"}},
	)
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		candidates = append(candidates, tool{"wl-copy", nil})
	}

	var lastErr error
	for _, c := range candidates {
		path, err := exec.LookPath(c.name)
		if err != nil {
			continue
		}
		var stderr bytes.Buffer
		cmd := utf8Cmd(path, c.args...)
		cmd.Stdin = strings.NewReader(msg)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			lastErr = fmt.Errorf("%s: %w (%s)", c.name, err, strings.TrimSpace(stderr.String()))
			logf("gen clipboard %s failed: %v", c.name, lastErr)
			continue
		}
		logf("gen clipboard written via %s", c.name)
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("no clipboard tool found (install wl-copy, xclip, or xsel)")
}

func logClipboard(_, _ string) {}
