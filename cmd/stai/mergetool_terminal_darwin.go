//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// openMergetoolTerminal opens Terminal.app on a non-executable window-settings
// file and waits for that session's exit code. It does not write $MERGED.
func openMergetoolTerminal(ctx context.Context, base, local, remote, merged string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	base, local, remote, merged, err = absoluteMergetoolPaths(base, local, remote, merged)
	if err != nil {
		return 1, err
	}
	dir, err := os.MkdirTemp("", "stai-mergetool-")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(dir)
	status := filepath.Join(dir, "status")
	docPath := filepath.Join(dir, mergetoolTerminalDocumentName)
	body := mergetoolTerminalDocument(exe, base, local, remote, merged, status)
	if err := os.WriteFile(docPath, body, 0o644); err != nil {
		return 1, err
	}
	if err := os.Chmod(docPath, 0o644); err != nil {
		return 1, err
	}
	// The file was just created by this process. SourceTree's quarantine is
	// copied onto it at creation. Remove that attribute before Launch
	// Services inspects the file. The user is not asked to run xattr.
	if err := clearQuarantine(docPath); err != nil {
		return 1, err
	}
	argv := terminalOpenArgv(docPath)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return 1, nil
		}
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return 1, fmt.Errorf("%s", msg)
	}
	return waitMergetoolStatus(ctx, status), nil
}

// clearQuarantine removes com.apple.quarantine from a file this process
// just wrote. A missing attribute is success.
func clearQuarantine(path string) error {
	if err := removeXattr(path, "com.apple.quarantine"); err == nil {
		return nil
	}
	cmd := exec.Command("/usr/bin/xattr", "-d", "com.apple.quarantine", path)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if strings.Contains(msg, "No such xattr") {
		return nil
	}
	if msg == "" {
		msg = err.Error()
	}
	return fmt.Errorf("clear com.apple.quarantine: %s", msg)
}

func removeXattr(path, name string) error {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	n, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_REMOVEXATTR, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(n)), 0)
	if errno == 0 || errno == syscall.ENOATTR {
		return nil
	}
	return errno
}
