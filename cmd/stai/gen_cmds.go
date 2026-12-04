package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// diffOrFallback runs filtered first and falls back to unfiltered when all
// touched files matched ignore_patterns, so lockfile-only commits still get a
// generated message instead of falsely reporting an empty diff.
func diffOrFallback(exclude []string, filtered, unfiltered func() ([]byte, error)) ([]byte, error) {
	diff, err := filtered()
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(diff)) == 0 && len(exclude) > 0 {
		return unfiltered()
	}
	return diff, nil
}

// deliverClipboard writes text to the clipboard, sends the post-copy
// notification, logs the verification snapshot, and prints text to stdout
// (unless alreadyPrinted is true because output was already streamed).
// When notifyOnErr is true, clipboard write failures also emit an action
// notification (used by short SourceTree custom actions whose stdout/stderr
// are hidden).
func deliverClipboard(cfg config.Config, cmdName, text string, notifyOnErr, alreadyPrinted bool, sendNote func()) {
	if err := writeClipboard(text); err != nil {
		logf("%s clipboard write failed: %v", cmdName, err)
		msg := fmt.Sprintf(i18n.T("clipboard_failed"), err)
		if notifyOnErr {
			actionNotifyErr(cfg.Notify.Title, msg)
		} else {
			fmt.Fprintln(os.Stderr, msg)
		}
		return
	}
	sendNote()
	logClipboard("exit", text)
	fmt.Fprintln(os.Stderr, i18n.T("copied"))
	if !alreadyPrinted {
		fmt.Println(text)
	}
}

// attachTTYStream wires live SSE streaming to stdout when running in an
// interactive terminal, returning a pointer to a flag indicating whether any
// delta was actually written. Non-TTY callers (pipes, SourceTree custom
// actions, tests) stay non-streaming.
func attachTTYStream(client *ai.Client) *bool {
	var streamed bool
	if isTerminal(os.Stdout.Fd()) {
		client.OnStreamDelta = func(delta string) {
			streamed = true
			fmt.Fprint(os.Stdout, delta)
		}
	}
	return &streamed
}

// cmdGen implements "stai gen": generate a commit message for the staged
// diff and copy it to the clipboard, then surface it in a macOS
// notification — SourceTree custom actions discard stdout, so without the
// notification the user would see nothing before pasting. The paste into
// the commit box is a deliberate user action (Cmd+V), which replaces the
// old dialog's confirm step. With -edit, the message first shows in an
// editable macOS dialog; the edited text is what gets copied. An optional
// positional argument is the repository path (SourceTree passes $REPO).
func cmdGen(args []string) {
	fs := flag.NewFlagSet("gen", flag.ExitOnError)
	editFlag := fs.Bool("edit", false, "show the message in an editable dialog before copying")
	fs.Parse(args)

	// SourceTree custom actions append $REPO (the repository path) to the
	// parameters; the plain CLI passes nothing and uses the current dir.
	repoDir, err := resolveRepoDir(fs.Arg(0))
	actionFatal(config.Default().Notify.Title, err)

	cfg := loadConfigForDir(repoDir)
	logf("gen start args=%q model=%s base_url=%s", args, cfg.Provider.Model, cfg.Provider.BaseURL)

	diff, err := diffOrFallback(cfg.Global.IgnorePatterns,
		func() ([]byte, error) { return git.StagedDiffDirExclude(repoDir, cfg.Global.IgnorePatterns) },
		func() ([]byte, error) { return git.StagedDiffDir(repoDir) },
	)
	actionFatal(cfg.Notify.Title, err)
	if len(bytes.TrimSpace(diff)) == 0 {
		actionExit(cfg.Notify.Title, "stai: "+i18n.T("staged_empty"), 1)
	}

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	msg, err := generate(ctx, cfg, diff)
	actionFatal(cfg.Notify.Title, err)

	if *editFlag {
		edited, ok := dialogEdit(msg)
		if !ok {
			return // user cancelled: copy nothing
		}
		msg = edited
	}
	logf("gen repo=%s message=%q", repoDir, msg)
	deliverClipboard(cfg, "gen", msg, true, false, func() { notifyCopied(cfg.Notify, msg) })
}

// generate asks the configured model for a commit message for diff. Both
// gen and the hook use it so the provider and rules are wired in one place.
func generate(ctx context.Context, cfg config.Config, diff []byte) (string, error) {
	return newAIClient(cfg).GenerateCommit(ctx, cfg.Commit, diff)
}

// cmdPR implements "stai pr": generate a markdown PR description for the
// current branch against pre_push.base_ref and copy it to the clipboard.
func cmdPR(args []string) {
	fs := flag.NewFlagSet("pr", flag.ExitOnError)
	fs.Parse(args)

	repoDir, err := resolveRepoDir(fs.Arg(0))
	fatal(err)

	cfg := loadConfigForDir(repoDir)

	baseRef := cfg.PrePush.BaseRef
	logf("pr start args=%q model=%s base_url=%s base=%s", args, cfg.Provider.Model, cfg.Provider.BaseURL, baseRef)

	diff, err := diffOrFallback(cfg.Global.IgnorePatterns,
		func() ([]byte, error) { return git.BranchDiffDirExclude(repoDir, baseRef, cfg.Global.IgnorePatterns) },
		func() ([]byte, error) { return git.BranchDiffDir(repoDir, baseRef) },
	)
	fatal(err)
	if len(bytes.TrimSpace(diff)) == 0 {
		fmt.Fprintf(os.Stderr, i18n.T("ahead_none")+"\n", baseRef)
		return
	}

	tplPath, tplBody, err := git.FindPRTemplate(repoDir, cfg.PR.TemplatePath)
	fatal(err)
	if tplPath != "" {
		logf("pr template=%s bytes=%d", tplPath, len(tplBody))
	}

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	title, desc, err := newAIClient(cfg).GeneratePRWithTemplate(ctx, cfg.Commit, diff, tplBody)
	fatal(err)

	// F1 delivery: the clipboard holds the combined block (title line, blank
	// line, description); the notification subtitle carries the title.
	combined := title + "\n\n" + desc
	logf("pr repo=%s base=%s title=%q", repoDir, baseRef, title)
	deliverClipboard(cfg, "pr", combined, false, false, func() { notify(cfg.Notify.Title, title, desc) })
}

// cmdPRTitle implements "stai pr-title": generate a one-line PR title for
// the current branch against pre_push.base_ref and copy it to the clipboard.
func cmdPRTitle(args []string) {
	fs := flag.NewFlagSet("pr-title", flag.ExitOnError)
	fs.Parse(args)

	if fs.NArg() > 1 {
		cfg := loadConfig()
		actionExit(cfg.Notify.Title, i18n.T("usage_pr_title"), 2)
	}
	repoDir, err := resolveRepoDir(fs.Arg(0))
	actionFatal(config.Default().Notify.Title, err)

	cfg := loadConfigForDir(repoDir)

	baseRef := cfg.PrePush.BaseRef
	logf("pr-title start args=%q model=%s base_url=%s base=%s", args, cfg.Provider.Model, cfg.Provider.BaseURL, baseRef)

	diff, err := diffOrFallback(cfg.Global.IgnorePatterns,
		func() ([]byte, error) { return git.BranchDiffDirExclude(repoDir, baseRef, cfg.Global.IgnorePatterns) },
		func() ([]byte, error) { return git.BranchDiffDir(repoDir, baseRef) },
	)
	actionFatal(cfg.Notify.Title, err)
	if len(bytes.TrimSpace(diff)) == 0 {
		actionNotifyErr(cfg.Notify.Title, fmt.Sprintf(i18n.T("ahead_none"), baseRef))
		return
	}

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	title, err := newAIClient(cfg).GeneratePRTitle(ctx, cfg.Commit, diff)
	actionFatal(cfg.Notify.Title, err)

	logf("pr-title repo=%s base=%s title=%q", repoDir, baseRef, title)
	deliverClipboard(cfg, "pr-title", title, true, false, func() { notify(cfg.Notify.Title, i18n.T("notify_pr_title"), title) })
}

// cmdStashMsg implements "stai stash-msg": generate a stash message from
// the working tree diff (staged + unstaged) and copy it to the clipboard.
func cmdStashMsg(args []string) {
	fs := flag.NewFlagSet("stash-msg", flag.ExitOnError)
	fs.Parse(args)

	repoDir, err := resolveRepoDir(fs.Arg(0))
	actionFatal(config.Default().Notify.Title, err)

	cfg := loadConfigForDir(repoDir)
	logf("stash-msg start args=%q model=%s base_url=%s", args, cfg.Provider.Model, cfg.Provider.BaseURL)

	diff, err := diffOrFallback(cfg.Global.IgnorePatterns,
		func() ([]byte, error) { return git.WorkingTreeDiffDirExclude(repoDir, cfg.Global.IgnorePatterns) },
		func() ([]byte, error) { return git.WorkingTreeDiffDir(repoDir) },
	)
	actionFatal(cfg.Notify.Title, err)
	if len(bytes.TrimSpace(diff)) == 0 {
		actionExit(cfg.Notify.Title, "stai: "+i18n.T("worktree_empty"), 1)
	}

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	msg, err := newAIClient(cfg).GenerateStashMsg(ctx, cfg.Commit, diff)
	actionFatal(cfg.Notify.Title, err)

	logf("stash-msg repo=%s message=%q", repoDir, msg)
	deliverClipboard(cfg, "stash-msg", msg, true, false, func() { notify(cfg.Notify.Title, i18n.T("notify_stash"), msg) })
}

// cmdExplain implements "stai explain [-file <file>] [<file> [repo]]": explain
// the content of a single file. Designed for SourceTree's $FILE custom-action
// placeholder, which the registered action passes as -file=$FILE.
func cmdExplain(args []string) {
	fs := flag.NewFlagSet("explain", flag.ExitOnError)
	fileFlag := fs.String("file", "", "file to explain (SourceTree $FILE)")
	repoFlag := fs.String("repo", "", "repository path (overrides positional repo)")
	fs.Parse(args)

	// -file wins (SourceTree action form); positional file is the CLI form.
	// SourceTree expands $FILE to space-separated tokens when multiple files
	// are selected, which show up as extra positional args after -file=...
	if (*fileFlag != "" && fs.NArg() > 0) || (*fileFlag == "" && fs.NArg() > 2) {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("explain_one_file_only"))
		exitFunc(2)
	}
	filePath := *fileFlag
	if filePath == "" && fs.NArg() > 0 {
		filePath = fs.Arg(0)
	}
	if filePath == "" {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("select_file_first"))
		exitFunc(2)
	}
	rawRepo := *repoFlag
	if rawRepo == "" && fs.NArg() > 1 {
		rawRepo = fs.Arg(1)
	}
	repoDir, err := resolveRepoDir(rawRepo)
	fatal(err)

	// Resolve relative paths against the repository root, validate, then read
	// the absolute path directly. No chdir: the file is addressed absolutely
	// and the process cwd must stay untouched.
	if !filepath.IsAbs(filePath) {
		filePath = filepath.Join(repoDir, filePath)
	}

	cfg := loadConfigForDir(repoDir)
	logf("explain start file=%q repo=%q model=%s", filePath, repoDir, cfg.Provider.Model)

	if err := validateFileInRepo(filePath, repoDir); err != nil {
		fatal(err)
	}

	content, err := os.ReadFile(filePath)
	fatal(err)
	if len(bytes.TrimSpace(content)) == 0 {
		fmt.Fprintf(os.Stderr, i18n.T("file_empty")+"\n", filePath)
		return
	}

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	client := newAIClient(cfg)
	streamed := attachTTYStream(client)
	explanation, err := client.GenerateExplanation(ctx, cfg.Commit, filePath, content)
	if *streamed && !strings.HasSuffix(explanation, "\n") {
		fmt.Println()
	}
	fatal(err)

	logf("explain file=%q repo=%q", filePath, repoDir)
	deliverClipboard(cfg, "explain", explanation, false, *streamed, func() { notify(cfg.Notify.Title, i18n.T("notify_explain"), filePath) })
}

// cmdSplit implements "stai split [repo]": suggest how to split the staged
// diff into logical commits.
func cmdSplit(args []string) {
	fs := flag.NewFlagSet("split", flag.ExitOnError)
	repoFlag := fs.String("repo", "", "repository path (overrides positional repo)")
	fs.Parse(args)

	if fs.NArg() > 1 {
		fmt.Fprintln(os.Stderr, i18n.T("usage_split"))
		os.Exit(2)
	}
	rawRepo := *repoFlag
	if rawRepo == "" && fs.NArg() > 0 {
		rawRepo = fs.Arg(0)
	}
	repoDir, err := resolveRepoDir(rawRepo)
	fatal(err)

	cfg := loadConfigForDir(repoDir)
	logf("split start args=%q repo=%q model=%s", args, repoDir, cfg.Provider.Model)

	diff, err := diffOrFallback(cfg.Global.IgnorePatterns,
		func() ([]byte, error) { return git.StagedDiffDirExclude(repoDir, cfg.Global.IgnorePatterns) },
		func() ([]byte, error) { return git.StagedDiffDir(repoDir) },
	)
	fatal(err)
	if len(bytes.TrimSpace(diff)) == 0 {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("staged_empty"))
		os.Exit(1)
	}

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	client := newAIClient(cfg)
	streamed := attachTTYStream(client)
	suggestion, err := client.GenerateSplitSuggestion(ctx, cfg.Commit, diff)
	if *streamed && !strings.HasSuffix(suggestion, "\n") {
		fmt.Println()
	}
	fatal(err)

	logf("split repo=%s", repoDir)
	deliverClipboard(cfg, "split", suggestion, false, *streamed, func() { notify(cfg.Notify.Title, i18n.T("notify_split"), "") })
}

// cmdChangelog implements "stai changelog [since]": generate release notes
// from git log. If since is empty, uses the most recent tag.
func cmdChangelog(args []string) {
	fs := flag.NewFlagSet("changelog", flag.ExitOnError)
	repoFlag := fs.String("repo", "", "repository path")
	fs.Parse(args)

	if fs.NArg() > 1 {
		fmt.Fprintln(os.Stderr, i18n.T("usage_changelog"))
		os.Exit(2)
	}
	repoDir, err := resolveRepoDir(*repoFlag)
	fatal(err)

	cfg := loadConfigForDir(repoDir)

	since := fs.Arg(0)
	if since == "" {
		tag, err := git.LastTagDir(repoDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, i18n.T("no_tag")+"\n", err)
			os.Exit(2)
		}
		since = tag
	}

	logf("changelog start since=%q repo=%q model=%s", since, repoDir, cfg.Provider.Model)

	logOut, err := git.LogRangeDir(since, "HEAD", repoDir)
	fatal(err)
	if len(bytes.TrimSpace(logOut)) == 0 {
		fmt.Fprintf(os.Stderr, i18n.T("log_empty")+"\n", since)
		return
	}
	input := fmt.Sprintf("范围: %s..HEAD\n\n提交历史:\n%s", since, string(logOut))

	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	client := newAIClient(cfg)
	streamed := attachTTYStream(client)
	notes, err := client.GenerateChangelog(ctx, cfg.Commit, input)
	if *streamed && !strings.HasSuffix(notes, "\n") {
		fmt.Println()
	}
	fatal(err)

	logf("changelog since=%q", since)
	deliverClipboard(cfg, "changelog", notes, false, *streamed, func() { notify(cfg.Notify.Title, i18n.T("notify_changelog"), since) })
}
