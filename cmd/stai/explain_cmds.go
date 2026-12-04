package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// cmdExplain implements "stai explain [-file <file>] [-commit <sha>] [<file> [repo]]":
// explain the content of a single file or a single historical commit.
// Designed for SourceTree's $FILE and $SHA custom-action placeholders.
func cmdExplain(args []string) {
	fs := flag.NewFlagSet("explain", flag.ExitOnError)
	fileFlag := fs.String("file", "", "file to explain (SourceTree $FILE)")
	commitFlag := fs.String("commit", "", "historical commit SHA/ref to explain (SourceTree $SHA)")
	repoFlag := fs.String("repo", "", "repository path (overrides positional repo)")
	fs.Parse(args)

	if *commitFlag != "" {
		if *fileFlag != "" {
			fatal(fmt.Errorf("cannot specify both -commit and -file"))
			return
		}
		// SourceTree expands $SHA to space-separated tokens when multiple
		// commits are selected, which show up as extra positional args.
		if fs.NArg() > 0 {
			fmt.Fprintln(os.Stderr, "stai: "+i18n.T("explain_one_commit_only"))
			exitFunc(2)
			return
		}
		rev := strings.TrimSpace(*commitFlag)
		if strings.HasPrefix(rev, "-") {
			fatal(fmt.Errorf("invalid -commit %q: must not start with '-'", rev))
			return
		}
		repoDir, err := resolveRepoDir(*repoFlag)
		fatal(err)

		cfg := loadConfigForDir(repoDir)
		logf("explain commit=%q repo=%q model=%s", rev, repoDir, cfg.Provider.Model)

		showOut, err := git.ShowCommitDir(repoDir, rev, cfg.Global.IgnorePatterns)
		fatal(err)
		if !bytes.Contains(showOut, []byte("diff --git ")) && len(cfg.Global.IgnorePatterns) > 0 {
			if raw, rerr := git.ShowCommitDir(repoDir, rev, nil); rerr == nil && len(bytes.TrimSpace(raw)) > 0 {
				showOut = raw
			}
		}
		if len(bytes.TrimSpace(showOut)) == 0 {
			fmt.Fprintf(os.Stderr, "stai: "+i18n.T("rev_empty")+"\n", rev)
			exitFunc(2)
			return
		}

		ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
		defer cancel()
		client := newAIClient(cfg)
		streamed := attachTTYStream(client)
		explanation, err := client.GenerateCommitExplanation(ctx, cfg.Commit, rev, showOut)
		if *streamed && !strings.HasSuffix(explanation, "\n") {
			fmt.Println()
		}
		fatal(err)

		logf("explain commit=%q repo=%q done", rev, repoDir)
		deliverClipboard(cfg, "explain", explanation, false, *streamed, func() { notify(cfg.Notify.Title, i18n.T("notify_explain_commit"), rev) })
		return
	}

	// -file wins (SourceTree action form); positional file is the CLI form.
	// SourceTree expands $FILE to space-separated tokens when multiple files
	// are selected, which show up as extra positional args after -file=...
	if (*fileFlag != "" && fs.NArg() > 0) || (*fileFlag == "" && fs.NArg() > 2) {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("explain_one_file_only"))
		exitFunc(2)
		return
	}
	filePath := *fileFlag
	if filePath == "" && fs.NArg() > 0 {
		filePath = fs.Arg(0)
	}
	if filePath == "" {
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("select_file_first"))
		exitFunc(2)
		return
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

// parseWhyTarget parses "<file>:<line>", "<file>:<start>,<end>", or
// "<file>:<start>-<end>" using the last colon so Windows drive letters survive.
func parseWhyTarget(raw string) (file string, start, end int, err error) {
	idx := strings.LastIndex(raw, ":")
	if idx <= 0 || idx == len(raw)-1 {
		return "", 0, 0, fmt.Errorf("missing line range")
	}
	file = raw[:idx]
	spec := strings.TrimSpace(raw[idx+1:])
	if sep := strings.IndexAny(spec, ",-"); sep >= 0 {
		s, err1 := strconv.Atoi(strings.TrimSpace(spec[:sep]))
		e, err2 := strconv.Atoi(strings.TrimSpace(spec[sep+1:]))
		if err1 != nil || err2 != nil || s <= 0 || e < s {
			return "", 0, 0, fmt.Errorf("invalid line range")
		}
		return file, s, e, nil
	}
	n, err := strconv.Atoi(spec)
	if err != nil || n <= 0 {
		return "", 0, 0, fmt.Errorf("invalid line number")
	}
	return file, n, n, nil
}

// cmdWhy implements "stai why [-repo <path>] [-limit <n>] <file>:<start>[,<end>]":
// code archaeology via git log -L.
func cmdWhy(args []string) {
	fs := flag.NewFlagSet("why", flag.ExitOnError)
	repoFlag := fs.String("repo", "", "repository path")
	limitFlag := fs.Int("limit", 10, "maximum number of commits to inspect")
	fs.Parse(args)

	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, i18n.T("usage_why"))
		exitFunc(2)
		return
	}
	if *limitFlag <= 0 {
		fatal(fmt.Errorf("-limit must be positive"))
		return
	}
	rawTarget := fs.Arg(0)
	fileArg, start, end, err := parseWhyTarget(rawTarget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stai: "+i18n.T("why_invalid_target")+"\n", rawTarget)
		exitFunc(2)
		return
	}

	var repoDir, absFile string
	if *repoFlag != "" {
		repoDir, err = resolveRepoDir(*repoFlag)
		fatal(err)
		if filepath.IsAbs(fileArg) {
			absFile = fileArg
		} else {
			absFile = filepath.Join(repoDir, fileArg)
		}
	} else {
		absFile, err = filepath.Abs(fileArg)
		fatal(err)
		repoDir, err = resolveRepoDir("")
		fatal(err)
	}
	if root, rerr := git.RepoRootAt(repoDir); rerr == nil {
		repoDir = root
	} else if root, rerr := git.RepoRootAt(filepath.Dir(absFile)); rerr == nil {
		repoDir = root
	}

	cfg := loadConfigForDir(repoDir)
	if err := validateFileInRepo(absFile, repoDir); err != nil {
		fatal(err)
		return
	}
	realFile, err := filepathEvalSymlinks(absFile)
	fatal(err)
	realRepo, err := filepathEvalSymlinks(repoDir)
	fatal(err)
	relPath, err := filepath.Rel(realRepo, realFile)
	fatal(err)
	relSlash := filepath.ToSlash(relPath)

	logf("why start target=%s:%d,%d repo=%q limit=%d model=%s", relSlash, start, end, repoDir, *limitFlag, cfg.Provider.Model)
	history, err := git.LineHistoryDir(repoDir, relSlash, start, end, *limitFlag)
	fatal(err)
	if len(bytes.TrimSpace(history)) == 0 {
		fmt.Fprintf(os.Stderr, i18n.T("why_empty")+"\n", rawTarget)
		return
	}

	targetLabel := fmt.Sprintf("%s:%d", relSlash, start)
	if end != start {
		targetLabel = fmt.Sprintf("%s:%d,%d", relSlash, start, end)
	}
	ctx, cancel := commandContext(context.Background(), time.Duration(cfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	client := newAIClient(cfg)
	streamed := attachTTYStream(client)
	summary, err := client.GenerateWhyExplanation(ctx, cfg.Commit, targetLabel, history)
	if *streamed && !strings.HasSuffix(summary, "\n") {
		fmt.Println()
	}
	fatal(err)

	logf("why done target=%s repo=%q", targetLabel, repoDir)
	deliverClipboard(cfg, "why", summary, false, *streamed, func() { notify(cfg.Notify.Title, i18n.T("notify_why"), targetLabel) })
}
