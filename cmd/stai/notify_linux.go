//go:build linux

package main

import (
	"os/exec"
)

func notifyOS(title, subtitle, body string) {
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	summary := title
	if subtitle != "" {
		summary = title + " — " + subtitle
	}
	cmd := utf8Cmd(bin, summary, body)
	_ = cmd.Run()
}

// dialogEdit is not supported on Linux CLI; return false so callers skip editing.
func dialogEdit(_ string) (string, bool) {
	return "", false
}
