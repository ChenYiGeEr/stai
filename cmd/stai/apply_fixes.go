package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/applyfixes"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// cmdApplyFixes implements `stai apply-fixes`. It never opens Terminal.app.
// Hooks must not call it. auto_apply in the config is ignored by loadConfig
// and is not read here. --all and --yes are not implemented.
func cmdApplyFixes(args []string) {
	os.Exit(runApplyFixes(args, os.Stdin, os.Stdout, os.Stderr))
}

func runApplyFixes(args []string, in io.Reader, stdout, stderr io.Writer) int {
	loadConfig()
	repo, dry, code, help := parseApplyFixesArgs(args)
	if help {
		fmt.Fprint(stderr, i18n.T("usage_apply_fixes"))
		return 0
	}
	if code != 0 {
		fmt.Fprint(stderr, i18n.T("usage_apply_fixes"))
		return code
	}
	if repo == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(stdout, i18n.T("apply_fixes_not_repo", err.Error()))
			return 1
		}
		repo = wd
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		fmt.Fprintln(stdout, i18n.T("apply_fixes_not_repo", err.Error()))
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	applyFixesCalls++
	// TTY is taken from the real stdin only. A pipe is not a terminal, so
	// this command cannot silently write when stdin is not a TTY. It also
	// never opens Terminal.app.
	return applyfixes.Run(ctx, applyfixes.Options{
		Repo:   abs,
		DryRun: dry,
		TTY:    stdinIsTTY(in),
		In:     in,
		Out:    stdout,
	})
}

// applyFixesCalls counts entries into stai apply-fixes. Hooks must leave it
// unchanged. Tests read it; production only increments.
var applyFixesCalls int

// stdinIsTTY reports whether apply-fixes may read keys. Tests replace it to
// simulate a terminal. The default is the real stdin check.
var stdinIsTTY = stdinIsTerminal

// parseApplyFixesArgs accepts `stai apply-fixes [repo]` and
// `stai apply-fixes --dry-run`, in either order. Any other flag, including
// --all and --yes, is rejected.
func parseApplyFixesArgs(args []string) (repo string, dry bool, code int, help bool) {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			pos = append(pos, args[i+1:]...)
			return oneRepo(pos, dry)
		case a == "--dry-run" || a == "-dry-run":
			dry = true
		case a == "--help" || a == "-h" || a == "-help":
			return "", false, 0, true
		case strings.HasPrefix(a, "-"):
			return "", false, 2, false
		default:
			pos = append(pos, a)
		}
	}
	return oneRepo(pos, dry)
}

func oneRepo(pos []string, dry bool) (string, bool, int, bool) {
	if len(pos) > 1 {
		return "", false, 2, false
	}
	if len(pos) == 1 {
		return pos[0], dry, 0, false
	}
	return "", dry, 0, false
}
