package main

import (
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// launchMergetoolTerminal opens the interactive session when stdin is not a
// TTY. Tests replace it. The default opens Terminal.app on macOS and refuses
// everywhere else.
var launchMergetoolTerminal = openMergetoolTerminal

// stdinIsTerminal reports whether r is an os.File attached to a terminal.
// Any other reader, including a pipe used by tests, is not a terminal.
func stdinIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	return isTerminal(f.Fd())
}

// mergetoolTerminalCommand is the shell command Terminal.app runs. It sets
// STAI_MERGETOOL_TERMINAL so the child does not open another terminal, then
// records the child's exit code for the parent to relay.
func mergetoolTerminalCommand(exe, base, local, remote, merged, status string) string {
	return strings.Join([]string{
		"STAI_MERGETOOL_TERMINAL=1",
		shellQuote(exe),
		"mergetool",
		"--base", shellQuote(base),
		"--local", shellQuote(local),
		"--remote", shellQuote(remote),
		"--merged", shellQuote(merged),
		";",
		"code=$?",
		";",
		"echo \"$code\" > " + shellQuote(status),
		";",
		"exit \"$code\"",
	}, " ")
}

// mergetoolTerminalDocumentName is what Launch Services opens. It is a
// Terminal window-settings plist, mode 0644, not an executable .command.
// SourceTree copies com.apple.quarantine onto files this process creates
// (observed value 0081;…;Sourcetree;). Gatekeeper then refuses an unsigned
// quarantined executable with only 「完成」 and 「移到废纸篓」.
const mergetoolTerminalDocumentName = "stai-mergetool.terminal"

// mergetoolTerminalDocument is a Terminal window-settings plist.
// CommandString runs inside the user's shell. shellExitAction 2 asks
// Terminal not to close the window when that command exits.
func mergetoolTerminalDocument(exe, base, local, remote, merged, status string) []byte {
	cmd := xmlText(mergetoolTerminalCommand(exe, base, local, remote, merged, status))
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CommandString</key>
	<string>` + cmd + `</string>
	<key>ProfileCurrentVersion</key>
	<real>2.07</real>
	<key>RunCommandAsShell</key>
	<false/>
	<key>columnCount</key>
	<integer>120</integer>
	<key>name</key>
	<string>stai mergetool</string>
	<key>rowCount</key>
	<integer>40</integer>
	<key>shellExitAction</key>
	<integer>2</integer>
	<key>type</key>
	<string>Window Settings</string>
</dict>
</plist>
`)
}

func xmlText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// terminalOpenArgv asks Launch Services to open a document in Terminal.app.
// It does not send `tell application "Terminal"`, which TCC denies with
// Apple event -1743 when SourceTree started stai.
func terminalOpenArgv(documentPath string) []string {
	return []string{"/usr/bin/open", "-a", "Terminal", documentPath}
}

func readMergetoolStatus(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return n, true
}

func waitMergetoolStatus(ctx context.Context, path string) int {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if code, ok := readMergetoolStatus(path); ok {
			return code
		}
		select {
		case <-ctx.Done():
			if code, ok := readMergetoolStatus(path); ok {
				return code
			}
			return 1
		case <-ticker.C:
		}
	}
}
