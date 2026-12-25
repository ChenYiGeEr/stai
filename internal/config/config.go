// Package config loads stai's layered configuration: built-in defaults,
// environment overrides, a global file (~/.config/stai/config.toml) and an
// optional per-repo .stai.toml whose fields override everything else.
package config

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/redact"
)

// Global holds process-wide settings. Lang drives both the CLI text and the
// AI output language; it is normalized (strict "zh-CN"/"en", invalid values
// fall back to zh-CN with a warning) by the caller after Load.
// IgnorePatterns lists git pathspec glob patterns excluded from diffs sent to
// the model (lockfiles, minified bundles, etc.). Setting it to [] disables
// exclusions.
type Global struct {
	Lang           string   // "zh-CN" (default) or "en"
	IgnorePatterns []string // git diff exclude globs (lockfiles, minified assets, ...)
}

// DefaultIgnorePatterns are excluded from git diffs by default so lockfiles
// and minified bundles do not eat the model's context budget.
var DefaultIgnorePatterns = []string{
	"package-lock.json",
	"yarn.lock",
	"pnpm-lock.yaml",
	"Cargo.lock",
	"go.sum",
	"poetry.lock",
	"Gemfile.lock",
	"composer.lock",
	"*.min.js",
	"*.min.css",
}

type Provider struct {
	BaseURL     string
	APIKey      string
	Model       string
	TimeoutSec  int     // HTTP timeout for one chat completion request
	Temperature float64 // request temperature; 0 = deterministic
}

type Commit struct {
	Style        string   // "conventional" or "free"
	Types        []string // allowed Conventional Commits types
	SubjectMax   int      // subject length hint (characters) given to the model
	BodyMinLines int      // a body is requested only when changed lines exceed this
	BodyMinFiles int      // ... or when touched files exceed this
	BodyMaxItems int      // maximum bullet points in a body
	MaxDiffChars int      // diff is truncated beyond this many bytes
	Retries      int      // validation retries after a non-conforming reply
}

type Review struct {
	Strict            bool     // true: pre-commit blocks on high-severity findings
	NotifyMaxFindings int      // findings beyond this go to the report file, not the notification
	ReportPath        string   // full report location, relative to the repo root
	GroupMaxLines     int      // diff is reviewed in per-file groups whose changed lines stay under this
	Concurrency       int      // groups reviewed in parallel; 1 = serial
	SuggestFixes      bool     // ask the model for a concrete fix suggestion per finding
	Deterministic     bool     // master switch: make review deterministic via seed + cache (forces both on when true)
	Seed              bool     // send a deterministic seed to the model API
	Cache             bool     // cache review results keyed by diff+config
	ValidateLocations bool     // drop findings whose file/line is outside the diff
	Bundle            bool     // bundle related files into the same review group
	Agent             bool     // multi-turn read-only tool review; false keeps the single-shot path
	MaxToolRounds     int      // max tool-calling rounds per review group before forcing a final answer
	Rules             []string // project-specific rules injected into the review prompt
	// Optional provider overrides; empty fields inherit [provider]. Lets
	// review use a stronger model than gen while gen stays on a fast one.
	BaseURL     string
	APIKey      string
	Model       string
	Temperature *float64 // nil inherits provider.temperature (some models only accept 1)

	// RuleSets are path-scoped rule blocks from [[review.rule]] tables.
	// Rules listed here are ADDED to Rules for matching files; global Rules
	// always apply. See RulesForPath.
	RuleSets []ReviewRule
}

// ReviewRule is one [[review.rule]] block: when a file path matches any
// include pattern (and no exclude pattern), its rules are appended to the
// prompt for the review group containing that file.
type ReviewRule struct {
	Include []string // glob patterns; empty means "match every file"
	Exclude []string // glob patterns; a match skips this rule set
	Rules   []string // rules appended for matching files
}

// RulesForPath returns the deduplicated rules that apply to path: the
// global Rules always, plus the rules of every matching RuleSet. An invalid
// glob pattern in a rule set is reported as an error.
func (r Review) RulesForPath(p string) ([]string, error) {
	return MatchRules(r.Rules, r.RuleSets, p)
}

// MatchRules returns the deduplicated rules for path: the global rules
// always, plus the rules of every rule set whose globs match the path.
// It is exported so the ai package can apply the same matching when a
// review group is assembled from several files. An invalid glob pattern
// aborts with an error instead of silently not matching.
func MatchRules(rules []string, sets []ReviewRule, p string) ([]string, error) {
	out := make([]string, 0, len(rules)+4)
	out = append(out, rules...)
	seen := make(map[string]bool, len(out))
	for _, s := range out {
		seen[s] = true
	}
	for _, rs := range sets {
		ok, err := rs.matches(p)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, rule := range rs.Rules {
			if !seen[rule] {
				seen[rule] = true
				out = append(out, rule)
			}
		}
	}
	return out, nil
}

// matches reports whether path satisfies this rule's include/exclude globs.
// A pattern without "/" also matches against the file's base name, so
// "*.go" matches "src/a.go". Matching uses slash-separated paths. An
// unparsable glob pattern is returned as an error.
func (rs ReviewRule) matches(p string) (bool, error) {
	if len(rs.Exclude) > 0 {
		for _, ex := range rs.Exclude {
			ok, err := globMatch(ex, p)
			if err != nil {
				return false, fmt.Errorf("review.rule exclude %q: %w", ex, err)
			}
			if ok {
				return false, nil
			}
		}
	}
	if len(rs.Include) == 0 {
		return true, nil
	}
	for _, inc := range rs.Include {
		ok, err := globMatch(inc, p)
		if err != nil {
			return false, fmt.Errorf("review.rule include %q: %w", inc, err)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// globMatch matches pattern against the full path and, when the pattern has
// no slash, against the base name too (so "*.go" matches "src/a.go").
// A malformed pattern is surfaced as an error rather than a silent no-match.
func globMatch(pattern, p string) (bool, error) {
	ok, err := path.Match(pattern, p)
	if err != nil {
		return false, err
	}
	if ok {
		return true, nil
	}
	if !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(p))
		if err != nil {
			return false, err
		}
		return ok, nil
	}
	return false, nil
}

type PrePush struct {
	BaseRef string // ref to compare against, e.g. "origin/main"
	Strict  bool   // true: pre-push hook blocks push on high-severity findings
}

type Hook struct {
	TimeoutSec int // upper bound for the prepare-commit-msg hook
}

type Notify struct {
	Title    string
	Subtitle string
}

type SourceTree struct {
	ActionCaption                 string // menu caption of the gen custom action
	ShortcutKeyCode               int    // kVK code of the gen shortcut key (5 = G)
	ShortcutModifiers             int    // NSEvent modifier flags (524288 = Option)
	ShortcutDisplay               string // gen shortcut text shown in SourceTree
	ReviewActionCaption           string // menu caption of the review custom action
	ReviewShortcutKeyCode         int    // kVK code of the review shortcut key (15 = R)
	ReviewShortcutModifiers       int    // NSEvent modifier flags (524288 = Option)
	ReviewShortcutDisplay         string // review shortcut text shown in SourceTree
	PRActionCaption               string // menu caption of the PR description custom action
	PRShortcutKeyCode             int    // kVK code of the pr shortcut key (35 = P)
	PRShortcutModifiers           int    // NSEvent modifier flags (524288 = Option)
	PRShortcutDisplay             string // pr shortcut text shown in SourceTree
	ReviewBranchActionCaption     string // menu caption of the branch review custom action
	ReviewBranchShortcutKeyCode   int    // no shortcut by default (0)
	ReviewBranchShortcutModifiers int    // no shortcut by default (0)
	ReviewBranchShortcutDisplay   string // empty when no shortcut
	StashMsgActionCaption         string // menu caption of the stash message custom action
	StashMsgShortcutKeyCode       int    // no shortcut by default (0)
	StashMsgShortcutModifiers     int    // no shortcut by default (0)
	StashMsgShortcutDisplay       string // empty when no shortcut
	PRTitleActionCaption          string // menu caption of the PR title custom action
	ExplainActionCaption          string // menu caption of the file-explain custom action
	ExplainCommitActionCaption    string // menu caption of the commit-explain custom action ($SHA)
	ReviewCommitActionCaption     string // menu caption of the commit-review custom action ($SHA)
	SplitActionCaption            string // menu caption of the commit-split custom action
	ChangelogActionCaption        string // menu caption of the changelog custom action
}

type Log struct {
	Path string // diagnostic log file; "~/" is expanded
}

type Security struct {
	RedactSecrets bool     // redact secrets before sending text to LLM and flag added secrets in review
	AllowPatterns []string // regex patterns for allowed test/placeholder secrets
}

type PR struct {
	TemplatePath string // optional explicit PR template path; empty = auto-discover standard repo templates
}

type Chat struct {
	Model           string   // optional model override for stai chat; empty inherits [provider]
	Temperature     *float64 // nil inherits provider.temperature
	MaxHistory      int      // max conversation turns retained in stai chat (default 20)
	ReasoningEffort string   // optional reasoning_effort ("off", "low", "medium", "high"); "off" omits the field
}

type Config struct {
	Global     Global
	Provider   Provider
	Commit     Commit
	Review     Review
	Chat       Chat
	PrePush    PrePush
	PR         PR
	Security   Security
	Hook       Hook
	Notify     Notify
	SourceTree SourceTree
	Log        Log
}

func Default() Config {
	home, _ := os.UserHomeDir()
	return Config{
		Global: Global{
			Lang:           "zh-CN",
			IgnorePatterns: append([]string(nil), DefaultIgnorePatterns...),
		},
		Provider: Provider{
			BaseURL:    "http://localhost:11434/v1", // local Ollama by default
			APIKey:     "",
			Model:      "qwen2.5-coder:7b",
			TimeoutSec: 120,
		},
		Commit: Commit{
			Style:        "conventional",
			Types:        []string{"feat", "fix", "refactor", "docs", "chore", "test", "style", "perf", "build", "ci"},
			SubjectMax:   50,
			BodyMinLines: 100,
			BodyMinFiles: 3,
			BodyMaxItems: 5,
			MaxDiffChars: 60000,
			Retries:      1,
		},
		Review: Review{
			Strict:            false,
			NotifyMaxFindings: 5,
			ReportPath:        ".git/stai-review.md",
			GroupMaxLines:     100,
			Concurrency:       4,
			SuggestFixes:      true,
			Deterministic:     true,
			Seed:              true,
			Cache:             true,
			ValidateLocations: true,
			Bundle:            true,
			Agent:             true,
			MaxToolRounds:     16,
		},
		Chat: Chat{
			MaxHistory:      20,
			ReasoningEffort: "off",
		},
		PrePush: PrePush{
			BaseRef: "origin/main",
			Strict:  false,
		},
		Security: Security{
			RedactSecrets: true,
		},
		Hook: Hook{TimeoutSec: 120},
		Notify: Notify{
			Title:    "stai",
			Subtitle: "", // empty = language-dependent default resolved at notify time
		},
		SourceTree: SourceTree{
			ActionCaption:                 "AI 生成提交信息",
			ShortcutKeyCode:               5,
			ShortcutModifiers:             524288,
			ShortcutDisplay:               "⌥G",
			ReviewActionCaption:           "AI 审查改动",
			ReviewShortcutKeyCode:         15, // kVK_ANSI_R
			ReviewShortcutModifiers:       524288,
			ReviewShortcutDisplay:         "⌥R",
			PRActionCaption:               "AI 生成 PR 描述",
			PRShortcutKeyCode:             35, // kVK_ANSI_P
			PRShortcutModifiers:           524288,
			PRShortcutDisplay:             "⌥P",
			ReviewBranchActionCaption:     "AI 审查分支",
			ReviewBranchShortcutKeyCode:   0,
			ReviewBranchShortcutModifiers: 0,
			ReviewBranchShortcutDisplay:   "",
			StashMsgActionCaption:         "AI 生成 stash 信息",
			StashMsgShortcutKeyCode:       0,
			StashMsgShortcutModifiers:     0,
			StashMsgShortcutDisplay:       "",
			PRTitleActionCaption:          "AI 生成 PR 标题",
			ExplainActionCaption:          "AI 解释选中文件",
			ExplainCommitActionCaption:    "AI 解释选中提交",
			ReviewCommitActionCaption:     "AI 审查选中提交",
			SplitActionCaption:            "AI 拆分 commit 建议",
			ChangelogActionCaption:        "AI 生成 changelog",
		},
		Log: Log{Path: defaultLogPath(home)},
	}
}

// defaultLogPath returns the platform-conventional diagnostic log path.
func defaultLogPath(home string) string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Logs", "stai.log")
	case "windows":
		if localAppData := os.Getenv("LocalAppData"); localAppData != "" {
			return filepath.Join(localAppData, "stai", "stai.log")
		}
		return filepath.Join(home, "AppData", "Local", "stai", "stai.log")
	default:
		if stateHome := os.Getenv("XDG_STATE_HOME"); stateHome != "" {
			return filepath.Join(stateHome, "stai", "stai.log")
		}
		return filepath.Join(home, ".local", "state", "stai", "stai.log")
	}
}

// LoadGlobalLang returns the configured language from STAI_LANG or the global
// config file without invoking git. Used at CLI startup before command dispatch
// so usage/error messages honor the user's language without spawning an extra
// git subprocess on every invocation.
func LoadGlobalLang() string {
	if v := os.Getenv("STAI_LANG"); v != "" {
		return v
	}
	cfg := Default()
	if p := GlobalPath(); p != "" {
		if err := loadFile(&cfg, p); err != nil {
			return cfg.Global.Lang
		}
	}
	return cfg.Global.Lang
}

// Load builds the effective configuration for the current repository.
// Precedence (lowest to highest): defaults, global file, repo file, env.
func Load() (Config, error) {
	return LoadForDir("")
}

// LoadForDir builds the effective configuration for the repository at dir
// ("" = current working directory). Commands that accept an explicit repo
// path (such as SourceTree custom actions passing $REPO or MCP calls passing
// repo_dir) must use this so the target repository's .stai.toml takes effect.
func LoadForDir(dir string) (Config, error) {
	cfg := Default()

	home, err := os.UserHomeDir()
	if err == nil {
		if err := loadFile(&cfg, filepath.Join(home, ".config", "stai", "config.toml")); err != nil && !os.IsNotExist(err) {
			return cfg, fmt.Errorf("global config: %w", err)
		}
	}

	if root, err := git.RepoRootAt(dir); err == nil {
		if err := loadFile(&cfg, filepath.Join(root, ".stai.toml")); err != nil && !os.IsNotExist(err) {
			return cfg, fmt.Errorf("repo config: %w", err)
		}
	}
	applyEnv(&cfg)
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (cfg Config) validate() error {
	if cfg.Commit.Style != "conventional" {
		return fmt.Errorf("commit.style %q is not supported (only \"conventional\")", cfg.Commit.Style)
	}
	if len(cfg.Commit.Types) == 0 {
		return errors.New("commit.types must not be empty")
	}
	if cfg.Provider.TimeoutSec <= 0 || cfg.Hook.TimeoutSec <= 0 {
		return errors.New("timeout_seconds must be positive")
	}
	if cfg.Commit.Retries < 0 || cfg.Commit.MaxDiffChars < 0 {
		return errors.New("commit.retries and commit.max_diff_chars must not be negative")
	}
	if cfg.Provider.Temperature < 0 || (cfg.Review.Temperature != nil && *cfg.Review.Temperature < 0) || (cfg.Chat.Temperature != nil && *cfg.Chat.Temperature < 0) {
		return errors.New("temperature must not be negative")
	}
	if cfg.Chat.MaxHistory < 1 {
		return errors.New("chat.max_history must be at least 1")
	}
	if _, ok := NormalizeReasoningEffort(cfg.Chat.ReasoningEffort); !ok {
		return fmt.Errorf("chat.reasoning_effort %q is not supported (use off, low, medium, or high)", cfg.Chat.ReasoningEffort)
	}
	if cfg.Review.Concurrency < 1 {
		return errors.New("review.concurrency must be at least 1")
	}
	if cfg.Review.MaxToolRounds < 1 {
		return errors.New("review.max_tool_rounds must be at least 1")
	}
	if cfg.PrePush.BaseRef == "" {
		return errors.New("pre_push.base_ref must not be empty")
	}
	// Fail fast on unparsable [[review.rule]] globs instead of silently
	// never matching at review time.
	for _, rs := range cfg.Review.RuleSets {
		for _, pattern := range append(append([]string{}, rs.Include...), rs.Exclude...) {
			if _, err := path.Match(pattern, "probe"); err != nil {
				return fmt.Errorf("review.rule pattern %q: %w", pattern, err)
			}
		}
	}
	if err := redact.ValidatePatterns(cfg.Security.AllowPatterns); err != nil {
		return fmt.Errorf("security.allow_patterns: %w", err)
	}
	return nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("STAI_LANG"); v != "" {
		cfg.Global.Lang = v
	}
	if v := os.Getenv("STAI_BASE_URL"); v != "" {
		cfg.Provider.BaseURL = v
	}
	if v := os.Getenv("STAI_API_KEY"); v != "" {
		cfg.Provider.APIKey = v
	}
	if v := os.Getenv("STAI_MODEL"); v != "" {
		cfg.Provider.Model = v
	}
	if v := os.Getenv("STAI_REVIEW_DETERMINISTIC"); v != "" {
		cfg.Review.Deterministic = v == "1" || strings.EqualFold(v, "true")
	}
	// Deterministic mode requires seed + cache; force them on unless an
	// explicit per-feature env var disables them below.
	if cfg.Review.Deterministic {
		cfg.Review.Seed = true
		cfg.Review.Cache = true
	}
	if v := os.Getenv("STAI_REVIEW_SEED"); v != "" {
		cfg.Review.Seed = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("STAI_REVIEW_CACHE"); v != "" {
		cfg.Review.Cache = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("STAI_NO_CACHE"); v != "" {
		cfg.Review.Cache = !(v == "1" || strings.EqualFold(v, "true"))
	}
	if v := os.Getenv("STAI_REVIEW_VALIDATE_LOCATIONS"); v != "" {
		cfg.Review.ValidateLocations = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("STAI_REVIEW_BUNDLE"); v != "" {
		cfg.Review.Bundle = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("STAI_REVIEW_AGENT"); v != "" {
		cfg.Review.Agent = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("STAI_REVIEW_MAX_TOOL_ROUNDS"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			cfg.Review.MaxToolRounds = n
		}
	}
	if v := os.Getenv("STAI_REDACT_SECRETS"); v != "" {
		cfg.Security.RedactSecrets = v == "1" || strings.EqualFold(v, "true")
	}
	if v := os.Getenv("STAI_REASONING_EFFORT"); v != "" {
		cfg.Chat.ReasoningEffort = strings.ToLower(strings.TrimSpace(v))
	}
}
