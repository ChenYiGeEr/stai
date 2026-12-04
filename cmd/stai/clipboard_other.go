//go:build !darwin && !linux && !windows

package main

import "fmt"

func writeClipboard(_ string) error {
	return fmt.Errorf("clipboard is not supported on this platform")
}

func logClipboard(_, _ string) {}
