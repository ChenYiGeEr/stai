package main

import (
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// notifyScript is the macOS notification channel: osascript
// `display notification`, no buttons, and it does not take focus.
// Kept in notify.go so cross-platform tests can verify its invariants.
const notifyScript = `on run argv
	display notification (item 1 of argv) with title (item 2 of argv) subtitle (item 3 of argv)
end run`

// notifyFn is the notification sink. Tests replace it; production calls notify.
var notifyFn = notify

// notifySink, when non-nil, receives the notification instead of the OS backend.
// Production leaves it nil. Tests set it to record title, subtitle, and body.
var notifySink func(title, subtitle, body string)

// notify shows a best-effort desktop notification. A failure must never break
// the workflow.
func notify(title, subtitle, body string) {
	if notifySink != nil {
		notifySink(title, subtitle, body)
		return
	}
	notifyOS(title, subtitle, body)
}

// notifyCopied surfaces the generated message in a desktop notification —
// SourceTree custom actions swallow stdout, so without it the user would
// see nothing before pasting. An empty configured subtitle falls back to the
// language-dependent default.
func notifyCopied(n config.Notify, msg string) {
	subtitle := n.Subtitle
	if subtitle == "" {
		subtitle = i18n.T("notify_subtitle")
	}
	notify(n.Title, subtitle, msg)
}
