package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/color"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// cmdDoctor implements "stai doctor": a quick self-check of the stai setup.
func cmdDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	fs.Parse(args)

	cfg := loadConfig()
	globalPath := config.GlobalPath()

	fmt.Println(color.Cyan(color.Bold(i18n.T("doctor_title"))))
	fmt.Println(strings.Repeat("─", 40))

	// Config file
	if globalPath != "" {
		if info, err := os.Stat(globalPath); err == nil {
			ok(i18n.T("doctor_config_exists"))
			perm := info.Mode().Perm()
			infof(fmt.Sprintf(i18n.T("doctor_config_perms"), perm))
			if perm&0o077 != 0 {
				warn(fmt.Sprintf(i18n.T("doctor_config_perms_insecure"), perm, globalPath))
			}
		} else {
			warn(i18n.T("doctor_config_missing"))
		}
	}

	// Env overrides
	var envs []string
	for _, k := range []string{
		"STAI_LANG", "STAI_BASE_URL", "STAI_API_KEY", "STAI_MODEL",
		"STAI_REDACT_SECRETS", "STAI_REVIEW_DETERMINISTIC", "STAI_REVIEW_SEED",
		"STAI_REVIEW_CACHE", "STAI_NO_CACHE", "STAI_REVIEW_VALIDATE_LOCATIONS",
		"STAI_REVIEW_BUNDLE", "STAI_DISABLE",
	} {
		if os.Getenv(k) != "" {
			envs = append(envs, k)
		}
	}
	if len(envs) > 0 {
		infof(fmt.Sprintf(i18n.T("doctor_env_active"), strings.Join(envs, ", ")))
	}

	// Provider reachability
	client := ai.NewClient(cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model, 10*time.Second)
	client.Temperature = cfg.Provider.Temperature
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	models, err := client.ListModels(ctx)
	cancel()
	if err == nil {
		ok(fmt.Sprintf(i18n.T("doctor_provider_ok"), len(models)))

		// Model validity: check if configured model is in the provider's model list
		if cfg.Provider.Model != "" {
			found := false
			for _, m := range models {
				if m == cfg.Provider.Model {
					found = true
					break
				}
			}
			if found {
				ok(fmt.Sprintf(i18n.T("doctor_model_ok"), cfg.Provider.Model))
			} else {
				warn(fmt.Sprintf(i18n.T("doctor_model_warn"), cfg.Provider.Model))
			}
		}

		// Model responsiveness: measure time to first token (TTFT)
		if cfg.Provider.Model != "" {
			ttftCtx, ttftCancel := context.WithTimeout(context.Background(), 10*time.Second)
			ttft, _, ttftErr := client.ChatTTFT(ttftCtx)
			ttftCancel()
			if ttftErr == nil {
				ok(fmt.Sprintf(i18n.T("doctor_ttft_ok"), ttft))
			} else {
				warn(fmt.Sprintf(i18n.T("doctor_ttft_fail"), ttftErr))
			}
		}
	} else {
		fail(fmt.Sprintf(i18n.T("doctor_provider_fail"), err))
		infof(i18n.T("doctor_model_skip"))
	}

	// Git repo
	if _, err := git.RepoRoot(); err == nil {
		ok(i18n.T("doctor_git_repo"))
	} else {
		warn(i18n.T("doctor_not_git_repo"))
	}

	// Hooks
	installed := 0
	for _, name := range []string{"prepare-commit-msg", "pre-commit", "pre-push"} {
		path, err := git.HookPath(name)
		if err != nil {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode()&0o111 != 0 {
			if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), "installed by stai") {
				installed++
			}
		}
	}
	if installed == 3 {
		ok(fmt.Sprintf(i18n.T("doctor_hooks_ok"), installed))
	} else {
		warn(fmt.Sprintf(i18n.T("doctor_hooks_missing"), installed))
	}

	// SourceTree actions. Warn when the app is running, then keep checking.
	warnIfSourceTreeRunningDoctor()
	exe, err := os.Executable()
	if err == nil {
		if resolved, ferr := filepathEvalSymlinks(exe); ferr == nil {
			exe = resolved
		}
	}
	// Also check common symlink location (~/.local/bin/stai) in case actions.plist
	// was registered with the symlink path instead of the resolved binary path.
	var symlinkPath string
	home, _ := os.UserHomeDir()
	if home != "" {
		symlinkPath = filepath.Join(home, ".local", "bin", "stai")
		if fi, err := os.Lstat(symlinkPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(symlinkPath)
			// Resolve relative target to absolute path for comparison
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(symlinkPath), target)
				target, _ = filepath.EvalSymlinks(target)
			}
			// Only use it if it points to our executable
			if target == exe {
				// symlinkPath is valid
			} else {
				symlinkPath = ""
			}
		} else {
			symlinkPath = ""
		}
	}
	if count, err := countSourceTreeActionsFn(exe, symlinkPath); err == nil {
		ok(fmt.Sprintf(i18n.T("doctor_actions_count"), count))
		if count > 0 {
			if actions, ierr := inspectSourceTreeActionsFn(exe, symlinkPath); ierr == nil {
				mismatches := checkSourceTreeActionMatrix(actions, sourceTreeActions(cfg.SourceTree))
				if len(mismatches) == 0 {
					ok(i18n.T("doctor_actions_matrix_ok"))
				} else {
					for _, m := range mismatches {
						warn(fmt.Sprintf(i18n.T("doctor_actions_matrix_mismatch"), m))
					}
				}
			} else {
				warn(fmt.Sprintf(i18n.T("doctor_actions_error"), ierr))
			}
		}
	} else if errors.Is(err, errSourceTreeUnsupported) {
		infof(i18n.T("sourcetree_macos_only"))
	} else {
		warn(fmt.Sprintf(i18n.T("doctor_actions_error"), err))
	}
	infof(i18n.T("doctor_install_scope"))

	// Log writable
	if cfg.Log.Path != "" {
		p := config.ExpandHome(cfg.Log.Path)
		if dir := filepath.Dir(p); dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0o755)
		}
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			f.Close()
			ok(fmt.Sprintf(i18n.T("doctor_log_writable"), p))
		} else {
			fail(fmt.Sprintf(i18n.T("doctor_log_not_writable"), err))
		}
	}
}

func ok(msg string)    { fmt.Printf("  %s %s\n", color.Green(i18n.T("doctor_ok")), msg) }
func warn(msg string)  { fmt.Printf("  %s %s\n", color.Yellow(i18n.T("doctor_warn")), msg) }
func fail(msg string)  { fmt.Printf("  %s %s\n", color.Red(i18n.T("doctor_fail")), msg) }
func infof(msg string) { fmt.Printf("  %s %s\n", color.Gray("[i]"), msg) }

// countSourceTreeActionsFn is countSourceTreeActions in production.
// Tests replace it so doctor can be exercised without reading a real
// SourceTree actions.plist.
var countSourceTreeActionsFn = countSourceTreeActions

// countSourceTreeActions returns how many stai entries are present in
// SourceTree's actions.plist without modifying the file.
func countSourceTreeActions(exe string, extraPaths ...string) (int, error) {
	if runtime.GOOS != "darwin" {
		return 0, errSourceTreeUnsupported
	}
	args := []string{"osascript", "-l", "JavaScript", "-e", countActionsPlistJXA, "--", exe}
	args = append(args, extraPaths...)
	cmd := utf8Cmd(args[0], args[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// countActionsPlistJXA counts entries whose target matches any of argv[0..n].
// argv[0] = resolved exe path, argv[1..] = additional paths to match (e.g., symlink paths).
const countActionsPlistJXA = `function run(argv) {
	ObjC.import('Foundation');
	var targets = [];
	for (var i = 0; i < argv.length; i++) {
		if (argv[i] && argv[i].length > 0) targets.push(argv[i]);
	}
	var path = $.NSHomeDirectory().stringByAppendingPathComponent('Library/Application Support/SourceTree/actions.plist');
	var fm = $.NSFileManager.defaultManager;
	if (!fm.fileExistsAtPath(path)) return '0';
	var data = $.NSData.dataWithContentsOfFile(path);
	if (!data || data.length == 0) return '0';
	var list = null;
	try {
		list = $.NSKeyedUnarchiver.unarchiveObjectWithData(data);
		if (!(list && list.isKindOfClass && list.isKindOfClass($.NSArray.class))) return '0';
	} catch (e) {
		return '0';
	}
	var count = 0;
	for (var i = 0; i < list.count; i++) {
		var d = list.objectAtIndex(i);
		var t = d.objectForKey('target');
		if (t) {
			for (var j = 0; j < targets.length; j++) {
				if (t.isEqualToString(targets[j])) { count++; break; }
			}
		}
	}
	return '' + count;
}`

// plistBoolField captures both the boolean value and whether the underlying
// Foundation NSNumber is a true CFBoolean (as opposed to an integer NSNumber).
type plistBoolField struct {
	Present bool `json:"present"`
	IsBool  bool `json:"isBool"`
	Value   bool `json:"value"`
}

// inspectedAction is one stai custom action entry decoded from actions.plist.
type inspectedAction struct {
	Name           string         `json:"name"`
	Params         string         `json:"params"`
	FileAction     plistBoolField `json:"fileAction"`
	LogAction      plistBoolField `json:"logAction"`
	RepoAction     plistBoolField `json:"repoAction"`
	SeparateWindow plistBoolField `json:"separateWindow"`
	ShowFullOutput plistBoolField `json:"showFullOutput"`
}

// inspectSourceTreeActionsFn is inspectSourceTreeActions in production.
// Tests replace it so doctor matrix checks can be exercised without touching a
// real SourceTree actions.plist.
var inspectSourceTreeActionsFn = inspectSourceTreeActions

func inspectSourceTreeActions(exe string, extraPaths ...string) ([]inspectedAction, error) {
	return inspectSourceTreeActionsAt("", exe, extraPaths...)
}

func inspectSourceTreeActionsAt(plistPath, exe string, extraPaths ...string) ([]inspectedAction, error) {
	args := []string{"-l", "JavaScript", "-e", inspectActionsPlistJXA, "--", plistPath, exe}
	args = append(args, extraPaths...)
	cmd := utf8Cmd("osascript", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	var actions []inspectedAction
	if err := json.Unmarshal(out, &actions); err != nil {
		return nil, fmt.Errorf("parsing actions.plist inspection output: %w", err)
	}
	return actions, nil
}

// checkSourceTreeActionMatrix compares inspected stai entries from
// actions.plist against the expected 4.2.21 native matrix. Each returned string
// names one action and every mismatched field.
func checkSourceTreeActionMatrix(actual []inspectedAction, expected []staiAction) []string {
	byParams := make(map[string]staiAction, len(expected))
	byCaption := make(map[string]staiAction, len(expected))
	for _, a := range expected {
		byParams[a.Params] = a
		byCaption[a.Caption] = a
	}
	var mismatches []string
	for _, got := range actual {
		want, ok := byParams[got.Params]
		if !ok {
			want, ok = byCaption[got.Name]
			if !ok {
				continue
			}
		}
		var diffs []string
		if got.Params != want.Params {
			diffs = append(diffs, fmt.Sprintf("params=%q (want %q)", got.Params, want.Params))
		}
		checkFlag := func(field string, f plistBoolField, wantVal bool) {
			if !f.Present {
				diffs = append(diffs, fmt.Sprintf("%s=missing (want bool %v)", field, wantVal))
			} else if !f.IsBool {
				diffs = append(diffs, fmt.Sprintf("%s=non-bool(%v) (want bool %v)", field, f.Value, wantVal))
			} else if f.Value != wantVal {
				diffs = append(diffs, fmt.Sprintf("%s=%v (want %v)", field, f.Value, wantVal))
			}
		}
		checkFlag("fileAction", got.FileAction, want.FileAction)
		checkFlag("logAction", got.LogAction, want.LogAction)
		checkFlag("repoAction", got.RepoAction, want.RepoAction)
		checkFlag("separateWindow", got.SeparateWindow, want.SeparateWindow)
		checkFlag("showFullOutput", got.ShowFullOutput, want.ShowFullOutput)
		if len(diffs) > 0 {
			label := got.Name
			if label == "" {
				label = want.Caption
			}
			mismatches = append(mismatches, fmt.Sprintf("%s: %s", label, strings.Join(diffs, ", ")))
		}
	}
	return mismatches
}

// inspectActionsPlistJXA reads actions.plist without modifying it and returns a
// JSON array describing every entry whose target matches argv[1..n].
// argv[0] = optional custom plist path (empty = default SourceTree path).
const inspectActionsPlistJXA = `function run(argv) {
	ObjC.import('Foundation');
	ObjC.import('CoreFoundation');
	var plistPath = argv[0];
	var targets = [];
	for (var i = 1; i < argv.length; i++) {
		if (argv[i] && argv[i].length > 0) targets.push(argv[i]);
	}
	var path = (plistPath && plistPath.length > 0)
		? $(plistPath)
		: $.NSHomeDirectory().stringByAppendingPathComponent('Library/Application Support/SourceTree/actions.plist');
	var fm = $.NSFileManager.defaultManager;
	if (!fm.fileExistsAtPath(path)) return '[]';
	var data = $.NSData.dataWithContentsOfFile(path);
	if (!data || data.length == 0) return '[]';
	var list = null;
	try {
		list = $.NSKeyedUnarchiver.unarchiveObjectWithData(data);
		if (!(list && list.isKindOfClass && list.isKindOfClass($.NSArray.class))) return '[]';
	} catch (e) {
		return '[]';
	}
	var boolTypeID = $.CFBooleanGetTypeID();
	function readBool(dict, key) {
		var v = dict.objectForKey(key);
		if (!v || v.isNil()) return {present: false, isBool: false, value: false};
		var isBool = ($.CFGetTypeID(v) == boolTypeID);
		var val = false;
		try { val = !!v.boolValue; } catch (e) { val = false; }
		return {present: true, isBool: isBool, value: val};
	}
	var out = [];
	for (var i = 0; i < list.count; i++) {
		var d = list.objectAtIndex(i);
		var t = d.objectForKey('target');
		var matched = false;
		if (t && !t.isNil()) {
			for (var j = 0; j < targets.length; j++) {
				if (t.isEqualToString(targets[j])) { matched = true; break; }
			}
		}
		if (!matched) continue;
		var n = d.objectForKey('name');
		var p = d.objectForKey('params');
		out.push({
			name: (n && !n.isNil()) ? ObjC.unwrap(n) : '',
			params: (p && !p.isNil()) ? ObjC.unwrap(p) : '',
			fileAction: readBool(d, 'fileAction'),
			logAction: readBool(d, 'logAction'),
			repoAction: readBool(d, 'repoAction'),
			separateWindow: readBool(d, 'separateWindow'),
			showFullOutput: readBool(d, 'showFullOutput')
		});
	}
	return JSON.stringify(out);
}`
