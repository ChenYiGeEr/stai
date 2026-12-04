package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// exitFunc is os.Exit in production. Tests replace it to observe the code.
var exitFunc = os.Exit

// fatal prints the error to stderr and exits with code 1.
func fatal(err error) {
	if err != nil {
		logf("error: %v", err)
		fmt.Fprintf(os.Stderr, "stai: %v\n", err)
		exitFunc(1)
	}
}

// actionNotifyErr prints an existing error sentence and sends that same
// sentence through the existing notification channel. It does not open a
// window and does not add a channel.
func actionNotifyErr(title, sentence string) {
	fmt.Fprintln(os.Stderr, sentence)
	notify(title, "", sentence)
}

// actionExit is actionNotifyErr followed by exitFunc(code).
func actionExit(title, sentence string, code int) {
	actionNotifyErr(title, sentence)
	exitFunc(code)
}

// actionFatal notifies with the same sentence fatal prints, then exits 1.
// A nil err does nothing.
func actionFatal(title string, err error) {
	if err == nil {
		return
	}
	notify(title, "", fmt.Sprintf("stai: %v", err))
	fatal(err)
}

// utf8Cmd builds a command that runs with a UTF-8 locale. SourceTree starts
// custom actions without one: pbcopy then writes an empty pasteboard, and
// pbpaste and osascript mangle non-ASCII text, so stai's own read-back check
// would fail even when the write was fine.
func utf8Cmd(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	// Filter out existing locale vars so our UTF-8 settings take precedence.
	// LC_ALL overrides LANG/LC_CTYPE, so we must also clear it.
	env := os.Environ()
	filtered := make([]string, 0, len(env)+3)
	for _, e := range env {
		if strings.HasPrefix(e, "LANG=") ||
			strings.HasPrefix(e, "LC_CTYPE=") ||
			strings.HasPrefix(e, "LC_ALL=") {
			continue
		}
		filtered = append(filtered, e)
	}
	cmd.Env = append(filtered,
		"LANG=en_US.UTF-8",
		"LC_CTYPE=en_US.UTF-8",
		"LC_ALL=en_US.UTF-8",
	)
	return cmd
}

// filepathEvalSymlinks resolves symlinks in a path.
func filepathEvalSymlinks(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}

// commandContext derives a timeout context from parent for a CLI command.
// Callers pass context.Background() today — stai is a short-lived CLI process
// with no upstream cancellation — but accepting parent keeps the door open
// for embedding stai commands in a larger cancellable flow.
func commandContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, timeout)
}

// resolveRepoDir resolves raw (or the current working directory when empty)
// to an absolute path early so downstream git and containment checks stay
// unambiguous.
func resolveRepoDir(raw string) (string, error) {
	if raw == "" {
		var err error
		raw, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("resolve repo dir: %w", err)
	}
	return abs, nil
}

// newAIClient builds an AI client wired with cfg.Provider, the diagnostic
// logger, and an explicit normalized output language.
func newAIClient(cfg config.Config) *ai.Client {
	lang, _ := i18n.Normalize(cfg.Global.Lang)
	client := ai.NewClient(cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model,
		time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	client.Temperature = cfg.Provider.Temperature
	client.Logf = logf
	client.Lang = lang
	client.RedactSecrets = cfg.Security.RedactSecrets
	client.RedactAllowPatterns = cfg.Security.AllowPatterns
	return client
}

// newReviewAIClient builds an AI client for review commands, applying any
// [review] provider overrides on top of [provider].
func newReviewAIClient(cfg config.Config) *ai.Client {
	baseURL, apiKey, model, temperature := reviewProvider(cfg)
	lang, _ := i18n.Normalize(cfg.Global.Lang)
	client := ai.NewClient(baseURL, apiKey, model,
		time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	client.Temperature = temperature
	client.Logf = logf
	client.Lang = lang
	client.RedactSecrets = cfg.Security.RedactSecrets
	client.RedactAllowPatterns = cfg.Security.AllowPatterns
	return client
}

// validateFileInRepo ensures filePath is inside repoDir, preventing a custom
// action from reading arbitrary files via a crafted $FILE. Both paths are
// resolved to their real (symlink-free) locations first, so a symlink inside
// the repo cannot point outside it; ".." traversal is rejected via
// filepath.Rel. On Windows, filepath.Rel across drives returns an absolute
// path, which we also reject.
func validateFileInRepo(filePath, repoDir string) error {
	absFile, err := filepathEvalSymlinks(filePath)
	if err != nil {
		return fmt.Errorf("resolving file path: %w", err)
	}
	absRepo, err := filepathEvalSymlinks(repoDir)
	if err != nil {
		return fmt.Errorf("resolving repo path: %w", err)
	}
	rel, err := filepath.Rel(absRepo, absFile)
	if err != nil {
		return fmt.Errorf("checking file location: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("file %s is outside repository %s", filePath, repoDir)
	}
	return nil
}
