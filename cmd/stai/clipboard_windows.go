//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// writeClipboard writes msg to the Windows clipboard using PowerShell
// Set-Clipboard with explicit UTF-8 input encoding, falling back to clip.exe
// under UTF-8 codepage 65001.
func writeClipboard(msg string) error {
	var psErr error
	if ps, err := exec.LookPath("powershell"); err == nil {
		var stderr bytes.Buffer
		cmd := exec.Command(ps, "-NoProfile", "-Command",
			"[Console]::InputEncoding=[Text.Encoding]::UTF8; Set-Clipboard -Value ([Console]::In.ReadToEnd())")
		cmd.Stdin = strings.NewReader(msg)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err == nil {
			logf("gen clipboard written via powershell Set-Clipboard")
			return nil
		} else {
			psErr = fmt.Errorf("powershell: %w (%s)", err, strings.TrimSpace(stderr.String()))
			logf("gen clipboard powershell failed: %v", psErr)
		}
	}
	var stderr bytes.Buffer
	cmd := exec.Command("cmd", "/c", "chcp 65001>nul & clip")
	cmd.Stdin = strings.NewReader(msg)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if psErr != nil {
			return fmt.Errorf("clip: %w (%s); %v", err, strings.TrimSpace(stderr.String()), psErr)
		}
		return fmt.Errorf("clip: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	logf("gen clipboard written via clip")
	return nil
}

func logClipboard(_, _ string) {}
