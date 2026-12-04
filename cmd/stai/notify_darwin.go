//go:build darwin

package main

import (
	"fmt"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// notifyScript is the existing notification channel: osascript
// `display notification`, no buttons, and it does not take focus.
// Success and failure of custom actions, and the prepare-commit-msg
// after-the-fact note, all use this script. There is no second channel.
const notifyScript = `on run argv
	display notification (item 1 of argv) with title (item 2 of argv) subtitle (item 3 of argv)
end run`

func notifyOS(title, subtitle, body string) {
	cmd := utf8Cmd("osascript", "-e", notifyScript, "--", body, title, subtitle)
	_ = cmd.Run()
}

// dialogEdit shows the generated message in an editable macOS dialog. It
// returns the edited text, or ok=false when the user cancels or the dialog
// fails (never block the workflow because of a UI hiccup).
func dialogEdit(msg string) (edited string, ok bool) {
	cancel, okBtn := i18n.T("dialog_cancel"), i18n.T("dialog_ok")
	script := fmt.Sprintf(`on run argv
	return text returned of (display dialog %q default answer (item 1 of argv) buttons {%q, %q} default button %q cancel button %q with title %q)
end run`, i18n.T("dialog_edit_body"), cancel, okBtn, okBtn, cancel, i18n.T("dialog_edit_title"))
	cmd := utf8Cmd("osascript", "-e", script, "--", msg)
	out, err := cmd.Output()
	if err != nil {
		return "", false // -128 = user cancelled
	}
	return strings.TrimSuffix(string(out), "\n"), true
}
