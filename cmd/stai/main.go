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
	dispatchCLI(os.Args[1:])
}

func isExistingDir(p string) bool {
	if p == "" || strings.HasPrefix(p, "-") {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func isChatFlag(arg string) bool {
	for _, p := range []string{"-model", "--model", "-effort", "--effort"} {
		if arg == p || strings.HasPrefix(arg, p+"=") {
			return true
		}
	}
	return false
}

func dispatchCLI(args []string) {
	// Default command: bare `stai` enters interactive `stai chat`.
	if len(args) == 0 {
		cmdChat(nil)
		return
	}

	cmd, rest := args[0], args[1:]
	switch cmd {
	case "gen":
		cmdGen(rest)
	case "pr":
		cmdPR(rest)
	case "pr-title":
		cmdPRTitle(rest)
	case "review-branch":
		cmdReviewBranch(rest)
	case "stash-msg":
		cmdStashMsg(rest)
	case "explain":
		cmdExplain(rest)
	case "why":
		cmdWhy(rest)
	case "chat":
		cmdChat(rest)
	case "split":
		cmdSplit(rest)
	case "squash-msg":
		cmdSquashMsg(rest)
	case "changelog":
		cmdChangelog(rest)
	case "hook":
		cmdHook(rest)
	case "review":
		cmdReview(rest)
	case "apply-fixes":
		cmdApplyFixes(rest)
	case "mcp":
		cmdMCP(rest)
	case "mergetool":
		cmdMergetool(rest)
	case "install":
		cmdInstall(rest)
	case "uninstall":
		cmdUninstall(rest)
	case "config":
		cmdConfig(rest)
	case "doctor":
		cmdDoctor(rest)
	case "version", "-v", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		printHelp(os.Stdout)
	default:
		if isChatFlag(cmd) || isExistingDir(cmd) {
			cmdChat(args)
			return
		}
		fmt.Fprintf(os.Stderr, "stai: "+color.Red(i18n.T("unknown_command"))+"\n", cmd)
		fmt.Fprintln(os.Stderr, color.Gray(i18n.T("usage_try_help")))
		exitFunc(2)
	}
}
