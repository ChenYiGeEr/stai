package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ChenYiGeEr/stai/internal/config"
)

const defaultLogMaxBytes int64 = 5 * 1024 * 1024 // 5 MiB

var (
	logMu       sync.Mutex
	logPath     = config.Default().Log.Path
	logMaxBytes = defaultLogMaxBytes
)

// setLogPath updates the active diagnostic log file path safely.
func setLogPath(p string) {
	logMu.Lock()
	logPath = p
	logMu.Unlock()
}

// logf appends a timestamped line to the log file. SourceTree discards
// custom-action output, so this is the only record of why a run failed.
// Logging is best-effort and never affects the exit path. Writes are
// serialized across goroutines and rotate to "<path>.1" when the file
// exceeds logMaxBytes so long-term usage stays bounded.
func logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	// Escape newlines to prevent log injection/falsification
	msg = strings.ReplaceAll(msg, "\n", "\\n")
	line := fmt.Sprintf("%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)

	logMu.Lock()
	defer logMu.Unlock()

	p := logPath
	if p == "" {
		return
	}
	if max := logMaxBytes; max > 0 {
		if info, err := os.Stat(p); err == nil && info.Size() >= max {
			_ = os.Rename(p, p+".1")
		}
	}
	if dir := filepath.Dir(p); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line)
}
