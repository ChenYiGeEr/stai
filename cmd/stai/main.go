// Command stai is the AI companion for SourceTree git workflows.
//
// It is not a SourceTree plugin (SourceTree has no plugin API); it hooks into
// git itself — hooks, mergetool wrappers, and SourceTree "custom actions" —
// so everything also works with any other git client.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/color"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// version is the build version; release builds override it via:
// go build -ldflags "-X main.version=vX.Y.Z" ./cmd/stai
var version = "v0.1.0"

// loadConfig loads the layered config for the current working directory.
func loadConfig() config.Config {
	return loadConfigForDir("")
}

// loadConfigForDir loads the layered config for the repository at dir ("" =
// current directory), wires the output language into both the CLI text (i18n)
// and the AI prompts (ai), and sets the log path.
func loadConfigForDir(dir string) config.Config {
	cfg, err := config.LoadForDir(dir)
	fatal(err)
	setLangFromConfig(cfg)
	if _, ok := i18n.Normalize(cfg.Global.Lang); !ok {
		// Warn after the language switch so the message renders in the
		// active language (for invalid values that is the zh-CN fallback).
		fmt.Fprintf(os.Stderr, i18n.T("lang_fallback")+"\n", cfg.Global.Lang)
	}
	if insecure, perm := config.FileInsecure(); insecure {
		fmt.Fprintf(os.Stderr, i18n.T("config_perms_insecure")+"\n", perm, config.GlobalPath())
	}
	setLogPath(cfg.Log.Path)
	return cfg
}

// setLangFromConfig wires the (already loaded) config language into the i18n
// and ai packages, silently falling back to zh-CN. Silent because hooks use
// it and must never block or nag — the CLI path warns via loadConfig.
func setLangFromConfig(cfg config.Config) {
	lang, _ := i18n.Normalize(cfg.Global.Lang)
	i18n.SetLang(lang)
	ai.SetLang(lang)
}

// initLang wires the configured language before command dispatch without
// spawning git, so usage/error text on paths that never load full config
// (no args, unknown command, missing CLI args) honors [global] lang and
// STAI_LANG without paying a duplicate git rev-parse on every invocation.
func initLang() {
	lang, _ := i18n.Normalize(config.LoadGlobalLang())
	i18n.SetLang(lang)
	ai.SetLang(lang)
}

func main() {
	initLang()
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "gen":
		cmdGen(args)
	case "pr":
		cmdPR(args)
	case "pr-title":
		cmdPRTitle(args)
	case "review-branch":
		cmdReviewBranch(args)
	case "stash-msg":
		cmdStashMsg(args)
	case "explain":
		cmdExplain(args)
	case "why":
		cmdWhy(args)
	case "chat":
		cmdChat(args)
	case "split":
		cmdSplit(args)
	case "squash-msg":
		cmdSquashMsg(args)
	case "changelog":
		cmdChangelog(args)
	case "hook":
		cmdHook(args)
	case "review":
		cmdReview(args)
	case "apply-fixes":
		cmdApplyFixes(args)
	case "mcp":
		cmdMCP(args)
	case "mergetool":
		cmdMergetool(args)
	case "install":
		cmdInstall(args)
	case "uninstall":
		cmdUninstall(args)
	case "config":
		cmdConfig(args)
	case "doctor":
		cmdDoctor(args)
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, i18n.T("unknown_command")+"\n\n", cmd)
		usage()
		os.Exit(2)
	}
}

func usage() {
	header := i18n.T("usage_header")
	fmt.Fprintln(os.Stderr, color.Cyan(color.Bold(header)))

	groups := []struct {
		title string
		cmds  []string
	}{
		{i18n.T("usage_group_generate"), []string{"gen", "pr", "pr-title", "stash-msg", "split", "squash-msg", "changelog"}},
		{i18n.T("usage_group_review"), []string{"review", "review-branch", "apply-fixes"}},
		{i18n.T("usage_group_explain"), []string{"explain", "why", "chat"}},
		{i18n.T("usage_group_setup"), []string{"install", "uninstall", "config", "doctor", "mcp", "version"}},
		{i18n.T("usage_group_system"), []string{"hook", "mergetool"}},
	}

	maxLen := 0
	for _, g := range groups {
		for _, c := range g.cmds {
			if len(c) > maxLen {
				maxLen = len(c)
			}
		}
	}

	for _, g := range groups {
		fmt.Fprintf(os.Stderr, "%s\n", color.Cyan(g.title))
		for _, c := range g.cmds {
			key := "usage_cmd_" + strings.ReplaceAll(c, "-", "_")
			fmt.Fprintf(os.Stderr, "  %s  %s\n",
				color.Green(fmt.Sprintf("%-*s", maxLen, c)),
				color.Gray(i18n.T(key)))
		}
	}
	fmt.Fprint(os.Stderr, "\n"+i18n.T("usage_footer"))
}
