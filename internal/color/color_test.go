package color

import (
	"os"
	"strings"
	"testing"
)

func TestColorsAddEscapeCodes(t *testing.T) {
	old := disabled
	t.Cleanup(func() { disabled = old })
	disabled = false
	if !Enabled() {
		t.Fatal("Enabled() = false, want true")
	}
	for name, fn := range map[string]func(string) string{
		"Bold":   Bold,
		"Cyan":   Cyan,
		"Green":  Green,
		"Yellow": Yellow,
		"Red":    Red,
		"Gray":   Gray,
	} {
		s := fn("hello")
		if !strings.Contains(s, "\033[") || !strings.HasSuffix(s, "\033[0m") {
			t.Errorf("%s expected ANSI escape in %q", name, s)
		}
	}
}

func TestNoColorDisablesEscapes(t *testing.T) {
	old := disabled
	t.Cleanup(func() { disabled = old })
	t.Setenv("NO_COLOR", "1")
	disabled = os.Getenv("NO_COLOR") != ""
	if Enabled() {
		t.Fatal("Enabled() = true, want false with NO_COLOR")
	}
	for name, fn := range map[string]func(string) string{
		"Bold":   Bold,
		"Cyan":   Cyan,
		"Green":  Green,
		"Yellow": Yellow,
		"Red":    Red,
		"Gray":   Gray,
	} {
		s := fn("hello")
		if s != "hello" {
			t.Errorf("%s with NO_COLOR = %q, want %q", name, s, "hello")
		}
	}
}
