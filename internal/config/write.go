package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// expandHome replaces a leading "~/" with the user's home directory.
func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}

// ExpandHome replaces a leading "~/" with the user's home directory.
// It is the exported form used by commands that delete log files and the like.
func ExpandHome(p string) string { return expandHome(p) }

// GlobalPath returns the path to the global configuration file.
func GlobalPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "stai", "config.toml")
}

// BackupGlobal copies the existing global config file to path.bak.
// If the file does not exist, it returns nil without doing anything.
func BackupGlobal() error {
	path := GlobalPath()
	if path == "" {
		return fmt.Errorf("cannot determine home directory")
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".bak", data, 0o600); err != nil {
		return err
	}
	// os.WriteFile does not change the mode of an existing file; tighten it
	// explicitly so backups never leak wider permissions.
	return os.Chmod(path+".bak", 0o600)
}

// WriteGlobal writes a fresh, fully-commented config file for the user.
// Only the values collected by the install wizard are uncommented; every
// other key is present as a comment so the file doubles as documentation.
func WriteGlobal(cfg Config, lang string) error {
	path := GlobalPath()
	if path == "" {
		return fmt.Errorf("cannot determine home directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	var tmpl string
	if lang == "en" {
		tmpl = configTemplateEN
	} else {
		tmpl = configTemplateZH
	}
	content := fmt.Sprintf(tmpl,
		cfg.Global.Lang,
		cfg.Provider.BaseURL,
		cfg.Provider.APIKey,
		cfg.Provider.Model,
	)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	// os.WriteFile does not change the mode of an existing file; tighten it
	// explicitly so an insecure pre-existing config is hardened on rewrite.
	return os.Chmod(path, 0o600)
}

// FileInsecure reports whether the global config file exists and has
// permission bits beyond the owner (i.e. group or others can read it).
// It returns false when the file does not exist or the home directory
// cannot be determined.
func FileInsecure() (bool, os.FileMode) {
	path := GlobalPath()
	if path == "" {
		return false, 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, 0
	}
	perm := info.Mode().Perm()
	return perm&0o077 != 0, perm
}

// UpdateGlobalKey updates or inserts `key = rawTOMLValue` inside `[section]`
// of ~/.config/stai/config.toml while preserving all existing comments and
// formatting. The resulting file is parsed and validated before atomically
// replacing the target with 0600 permissions.
func UpdateGlobalKey(section, key, rawTOMLValue string) error {
	path := GlobalPath()
	if path == "" {
		return fmt.Errorf("cannot determine home directory")
	}
	return UpdateFileKey(path, section, key, rawTOMLValue)
}

// UpdateFileKey performs a comment-preserving in-place TOML key update on path,
// creating the file (and parent directories) if absent.
func UpdateFileKey(path, section, key, rawTOMLValue string) error {
	section = strings.TrimSpace(section)
	key = strings.TrimSpace(key)
	rawTOMLValue = strings.TrimSpace(rawTOMLValue)
	if section == "" || key == "" || rawTOMLValue == "" {
		return fmt.Errorf("section, key, and value must be non-empty")
	}
	if strings.ContainsAny(rawTOMLValue, "\r\n") {
		return fmt.Errorf("value must be a single line")
	}

	var existing string
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !os.IsNotExist(err) {
		return err
	}

	updated := patchTOMLKey(existing, section, key, rawTOMLValue)

	// Validate the patched file before committing it to disk.
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".stai-config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(updated); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}

	probe := Default()
	if err := loadFile(&probe, tmpName); err != nil {
		return fmt.Errorf("invalid config update %s.%s: %w", section, key, err)
	}
	if err := probe.validate(); err != nil {
		return fmt.Errorf("invalid config update %s.%s: %w", section, key, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// patchTOMLKey rewrites key inside [section] while preserving comments and
// unrelated sections. Priority inside [section]:
//  1. Replace an existing active `key = ...` line.
//  2. Uncomment and replace a commented `# key = ...` line.
//  3. Insert `key = ...` at the end of `[section]`.
//  4. Append a new `[section]` block when absent.
func patchTOMLKey(src, section, key, rawVal string) string {
	newLine := key + " = " + rawVal
	if strings.TrimSpace(src) == "" {
		return fmt.Sprintf("[%s]\n%s\n", section, newLine)
	}

	hadTrailingNL := strings.HasSuffix(src, "\n")
	lines := strings.Split(strings.TrimSuffix(src, "\n"), "\n")

	secStart, secEnd := -1, len(lines)
	for i, line := range lines {
		t := strings.TrimSpace(stripComment(line))
		if strings.HasPrefix(t, "[[") && strings.HasSuffix(t, "]]") {
			if secStart >= 0 {
				secEnd = i
				break
			}
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			name := strings.TrimSpace(t[1 : len(t)-1])
			if secStart >= 0 {
				secEnd = i
				break
			}
			if name == section {
				secStart = i
			}
		}
	}

	if secStart < 0 {
		out := strings.TrimRight(src, "\n")
		return fmt.Sprintf("%s\n\n[%s]\n%s\n", out, section, newLine)
	}

	commentedIdx := -1
	lastContentIdx := secStart
	for i := secStart + 1; i < secEnd; i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "" {
			lastContentIdx = i
		}
		// Match active `key = ...`
		if k, _, ok := strings.Cut(stripComment(trimmed), "="); ok && strings.TrimSpace(k) == key {
			if cmt := trailingComment(trimmed); cmt != "" {
				lines[i] = newLine + " " + cmt
			} else {
				lines[i] = newLine
			}
			res := strings.Join(lines, "\n")
			if hadTrailingNL || !strings.HasSuffix(res, "\n") {
				res += "\n"
			}
			return res
		}
		// Remember first commented `# key = ...`
		if commentedIdx < 0 && strings.HasPrefix(trimmed, "#") {
			uncommented := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if k, _, ok := strings.Cut(uncommented, "="); ok && strings.TrimSpace(k) == key {
				commentedIdx = i
			}
		}
	}

	if commentedIdx >= 0 {
		lines[commentedIdx] = newLine
	} else {
		insertAt := lastContentIdx + 1
		lines = append(lines, "")
		copy(lines[insertAt+1:], lines[insertAt:])
		lines[insertAt] = newLine
	}
	res := strings.Join(lines, "\n")
	if hadTrailingNL || !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return res
}

// trailingComment returns any trailing unquoted `# ...` comment on a TOML line.
func trailingComment(s string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '#':
			return strings.TrimSpace(s[i:])
		}
	}
	return ""
}

const configTemplateZH = `# stai 配置文件
# 生效顺序(低到高): 内置默认值 < 本文件 < 仓库级 .stai.toml < 环境变量
# 文档: 见 README.md / README.en.md

[global]
# 界面语言与 AI 输出语言: zh-CN 或 en
lang = %q
# diff 排除规则(锁文件、压缩产物等);设为 [] 可关闭默认排除
# ignore_patterns = ["package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock", "go.sum", "poetry.lock", "Gemfile.lock", "composer.lock", "*.min.js", "*.min.css"]

[provider]
# OpenAI 兼容 API 地址,例如 Ollama 默认 http://localhost:11434/v1
base_url = %q
api_key = %q
# 模型名,例如 qwen2.5-coder:7b
model = %q
# 单次请求超时(秒)
# timeout_seconds = 120
# 采样温度;0 表示确定性,部分模型只接受 1
# temperature = 0

[commit]
# 提交信息风格,目前仅支持 conventional
# style = "conventional"
# 允许的 Conventional Commits type
# types = ["feat", "fix", "refactor", "docs", "chore", "test", "style", "perf", "build", "ci"]
# subject 长度建议
# subject_max = 50
# 超过多少行才请求 body
# body_min_lines = 100
# 超过多少个文件才请求 body
# body_min_files = 3
# body 最多条目数
# body_max_items = 5
# diff 截断长度(字节)
# max_diff_chars = 60000
# 输出不合规时的重试次数
# retries = 1

[review]
# strict = true 时,pre-commit/pre-push 发现高危问题会阻断
# strict = false
# 超过多少条问题时,通知改为报告文件路径
# notify_max_findings = 5
# 报告文件路径(相对仓库根)
# report_path = ".git/stai-review.md"
# 按文件分组审查,每组最大变更行数
# group_max_lines = 100
# 并行审查组数
# concurrency = 4
# 是否要求模型给出具体修改建议
# suggest_fixes = true
# 是否让 review 结果可复现:发送确定性 seed 并缓存结果
# deterministic = true
# 是否在请求中发送 seed(需 provider 支持)
# seed = true
# 是否启用本地结果缓存
# cache = true
# 是否校验审查结果中的文件/行号确实出现在本次 diff 中,丢弃漂移的 location
# validate_locations = true
# 是否把相关文件(同目录/本地化后缀/测试文件等)优先分到同一审查组
# bundle = true
# 交互式审查是否启用只读工具多轮循环(钩子仍走单轮)
# agent = true
# 每组审查最多工具轮数,触顶后要求模型给出最终 findings
# max_tool_rounds = 16
# 项目自定义审查规则(字符串数组)
# rules = []
# 按路径追加规则;include 命中的文件在全局 rules 之外额外收到这些规则
# [[review.rule]]
# include = ["*.go"]
# exclude = ["*_test.go"]
# rules = ["检查 err 是否被正确处理"]
# 以下三项若设置,则 review 使用独立模型/地址/密钥
# base_url = ""
# api_key = ""
# model = ""
# 独立采样温度,不填则继承 provider.temperature
# temperature = 0.7

[chat]
# stai chat 专用默认模型(留空继承 provider.model;交互中 /model 切换会单独记在 chat-state.json)
# model = ""
# 独立采样温度,不填则继承 provider.temperature
# temperature = 0.2
# 对话保留的最大轮数
# max_history = 20

[pre_push]
# 分支审查的对比基准
# base_ref = "origin/main"
# strict = true 时,push 前发现高危问题会阻断
# strict = false

[pr]
# 自定义 PR 模板路径(相对仓库根);留空则自动查找 .github/pull_request_template.md 等常见位置
# template_path = ""

[security]
# 发往 LLM 前自动扫描并脱敏硬编码密钥/私钥,并在 review 中报 HIGH
# redact_secrets = true
# 放行的测试/占位密钥正则列表
# allow_patterns = []

[hook]
# prepare-commit-msg 钩子超时(秒)
# timeout_seconds = 120

[notify]
# 通知标题
# title = "stai"
# 通知副标题;空则使用语言默认文案
# subtitle = ""

[sourcetree]
# SourceTree 自定义操作菜单文案与快捷键
# action_caption = "AI 生成提交信息"
# shortcut_key_code = 5
# shortcut_modifiers = 524288
# shortcut_display = "⌥G"
# review_action_caption = "AI 审查改动"
# review_shortcut_key_code = 15
# review_shortcut_modifiers = 524288
# review_shortcut_display = "⌥R"
# pr_action_caption = "AI 生成 PR 描述"
# pr_shortcut_key_code = 35
# pr_shortcut_modifiers = 524288
# pr_shortcut_display = "⌥P"
# review_branch_action_caption = "AI 审查分支"
# review_branch_shortcut_key_code = 0
# review_branch_shortcut_modifiers = 0
# review_branch_shortcut_display = ""
# stash_msg_action_caption = "AI 生成 stash 信息"
# stash_msg_shortcut_key_code = 0
# stash_msg_shortcut_modifiers = 0
# stash_msg_shortcut_display = ""
# pr_title_action_caption = "AI 生成 PR 标题"
# explain_action_caption = "AI 解释选中文件"
# explain_commit_action_caption = "AI 解释选中提交"
# review_commit_action_caption = "AI 审查选中提交"
# split_action_caption = "AI 拆分 commit 建议"
# changelog_action_caption = "AI 生成 changelog"

[log]
# 诊断日志路径,~ 会自动展开
# path = "~/Library/Logs/stai.log"
`

const configTemplateEN = `# stai configuration file
# Precedence (lowest to highest): built-in defaults < this file < repo .stai.toml < env vars
# Docs: see README.md / README.en.md

[global]
# UI and AI output language: zh-CN or en
lang = %q
# Diff exclude globs (lockfiles, minified bundles, etc.); set to [] to disable defaults
# ignore_patterns = ["package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock", "go.sum", "poetry.lock", "Gemfile.lock", "composer.lock", "*.min.js", "*.min.css"]

[provider]
# OpenAI-compatible API endpoint, e.g. http://localhost:11434/v1 for Ollama
base_url = %q
api_key = %q
# Model name, e.g. qwen2.5-coder:7b
model = %q
# Timeout for a single request (seconds)
# timeout_seconds = 120
# Sampling temperature; 0 is deterministic, some models only accept 1
# temperature = 0

[commit]
# Commit message style; only "conventional" is supported
# style = "conventional"
# Allowed Conventional Commits types
# types = ["feat", "fix", "refactor", "docs", "chore", "test", "style", "perf", "build", "ci"]
# Subject length hint
# subject_max = 50
# Request a body only when changed lines exceed this
# body_min_lines = 100
# ... or when more than this many files are touched
# body_min_files = 3
# Maximum body bullet items
# body_max_items = 5
# Diff truncation limit (bytes)
# max_diff_chars = 60000
# Retry count when output violates the rules
# retries = 1

[review]
# When strict = true, pre-commit/pre-push blocks on high-severity findings
# strict = false
# Findings beyond this are sent to the report file instead of the notification
# notify_max_findings = 5
# Report file path, relative to the repo root
# report_path = ".git/stai-review.md"
# Diff is split into groups; each group's changed lines stay under this
# group_max_lines = 100
# Number of groups reviewed in parallel
# concurrency = 4
# Ask the model for a concrete fix suggestion per finding
# suggest_fixes = true
# Make review results reproducible: send a deterministic seed and cache results
# deterministic = true
# Send a seed in the request (provider support required)
# seed = true
# Enable local result cache
# cache = true
# Drop findings whose file/line does not appear in this diff
# validate_locations = true
# Bundle related files (same dir/locale suffix/test files) into one group
# bundle = true
# Enable the read-only multi-turn tool loop for interactive review (hooks stay single-shot)
# agent = true
# Max tool-calling rounds per review group before forcing a final answer
# max_tool_rounds = 16
# Project-specific review rules (array of strings)
# rules = []
# Path-scoped rules; matching files get these on top of the global rules
# [[review.rule]]
# include = ["*.go"]
# exclude = ["*_test.go"]
# rules = ["check that errors are handled correctly"]
# If set, review uses a separate endpoint/key/model
# base_url = ""
# api_key = ""
# model = ""
# Separate sampling temperature; empty inherits provider.temperature
# temperature = 0.7

[chat]
# Optional default model for stai chat (empty inherits provider.model; /model switches persist in chat-state.json)
# model = ""
# Separate sampling temperature; empty inherits provider.temperature
# temperature = 0.2
# Maximum conversation turns retained in stai chat
# max_history = 20

[pre_push]
# Base ref for branch reviews
# base_ref = "origin/main"
# When strict = true, push is blocked on high-severity findings
# strict = false

[pr]
# Explicit PR template path (relative to repo root); empty = auto-discover standard repo templates
# template_path = ""

[security]
# Scan and redact hardcoded secrets/private keys before sending text to LLM, and report HIGH in review
# redact_secrets = true
# Regex patterns for allowed test/placeholder secrets
# allow_patterns = []

[hook]
# prepare-commit-msg hook timeout (seconds)
# timeout_seconds = 120

[notify]
# Notification title
# title = "stai"
# Notification subtitle; empty means use the language default
# subtitle = ""

[sourcetree]
# SourceTree custom-action captions and shortcuts
# action_caption = "AI 生成提交信息"
# shortcut_key_code = 5
# shortcut_modifiers = 524288
# shortcut_display = "⌥G"
# review_action_caption = "AI 审查改动"
# review_shortcut_key_code = 15
# review_shortcut_modifiers = 524288
# review_shortcut_display = "⌥R"
# pr_action_caption = "AI 生成 PR 描述"
# pr_shortcut_key_code = 35
# pr_shortcut_modifiers = 524288
# pr_shortcut_display = "⌥P"
# review_branch_action_caption = "AI 审查分支"
# review_branch_shortcut_key_code = 0
# review_branch_shortcut_modifiers = 0
# review_branch_shortcut_display = ""
# stash_msg_action_caption = "AI 生成 stash 信息"
# stash_msg_shortcut_key_code = 0
# stash_msg_shortcut_modifiers = 0
# stash_msg_shortcut_display = ""
# pr_title_action_caption = "AI 生成 PR 标题"
# explain_action_caption = "AI 解释选中文件"
# explain_commit_action_caption = "AI 解释选中提交"
# review_commit_action_caption = "AI 审查选中提交"
# split_action_caption = "AI 拆分 commit 建议"
# changelog_action_caption = "AI 生成 changelog"

[log]
# Diagnostic log path; ~/ is expanded automatically
# path = "~/Library/Logs/stai.log"
`
