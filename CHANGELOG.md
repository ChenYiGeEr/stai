# Changelog

All notable changes to `stai` are documented in this file.

## [Unreleased]

### Added
- **Interactive repository chat (`stai chat [-model <name>] [repo]`)**: Charm Bubble Tea inline TUI grounded in a live git repository snapshot, supporting `!git ...` shell-free execution (with `[y/N]` dangerous-command confirmation, `tea.ExecProcess` for interactive git subcommands, and redacted output feedback), `/model` interactive selection with persistent memory (`~/.config/stai/chat-state.json`), `/settings` (`/config`) comment-preserving live editor for `~/.config/stai/config.toml`, and ergonomic command aliases (`/run`/`/exec`/`/execute`, `/exit`/`/quit`/`/q`, `/diff`/`/changes`, `/refresh`/`/reload`, `/clear`/`/reset`).
- **Local secret scanning & redaction (`internal/redact`)**: Automatically scrubs common credentials (AWS, GitHub, GitLab, OpenAI, Anthropic, Google, Slack, Stripe, JWT, PEM private keys, DB URLs, Bearer tokens, and high-entropy assignments) before sending text to LLMs, and emits deterministic `[HIGH]` review findings on added diff lines (`[security] redact_secrets`, `allow_patterns`, `STAI_REDACT_SECRETS`).
- **Prompt-injection boundary isolation**: Wraps repository-supplied diffs, files, logs, and templates in `<untrusted_*>` tags (neutralizing breakout tags) with anti-injection rules in system prompts.
- **Automatic PR template discovery (`internal/git/template.go`)**: `stai pr` automatically detects standard GitHub/GitLab PR templates (or `[pr] template_path`) with symlink-contained repo validation.
- **Historical commit analysis & SourceTree `$SHA` actions**:
  - `stai review -rev <sha|range>` (supports root commits, single commits, and ranges without modifying `.git/stai-review-fixes.json`).
  - `stai explain -commit <sha>` (single historical commit explanation).
  - Two new SourceTree log context-menu actions (`AI 解释选中提交` and `AI 审查选中提交`, bringing the custom-action matrix to 11).
- **Code archaeology (`stai why`)**: Tracks line-range history via `git log -L` and summarizes why code evolved to its current form.
- **Branch squash message (`stai squash-msg`)**: Summarizes branch commits and combined diff against `base_ref` into one Conventional Commits message.
- **Three additional read-only MCP tools**: `generate_commit_message`, `generate_pr_description`, and `explain_file` alongside `review_diff` (all annotated with `readOnlyHint: true`, `destructiveHint: false`).
- **SSE streaming & review telemetry**: Live SSE streaming on TTYs for `explain` / `why` / `split` / `changelog`, live group progress indicator, and `-stats` (request count, tokens, elapsed time) on `review` / `review-branch`.
- **Cross-platform support**: Clipboard, notifications, and default log paths for macOS, Linux, and Windows; GitHub Actions CI (Linux/macOS/Windows + `govulncheck` + `staticcheck`) and multi-platform SHA-256-verified Release pipeline; `install.sh` auto-resolves the latest release.
- **Open-source governance**: Added MIT `LICENSE`, `CONTRIBUTING.md`, and `CHANGELOG.md`.

### Changed
- Upgraded `stai install` and `stai config` interactive setup wizard to Charm Bubble Tea + Bubbles + Lip Gloss (arrow-key language/model pickers, masked password input, async `/models` loading spinner with manual fallback, checkbox multi-select for SourceTree actions, `Esc` back navigation, and Lip Gloss summary card).
- Structured JSON review parsing with trailing patch rescue, multi-group file manifest context, location-based finding deduplication, and multi-language checklists (Go, JS/TS, Python, Rust, JVM).
- Unified `signalContext` (`SIGINT`/`SIGTERM`) cancellation across CLI commands and dedicated HTTP transport separating header timeout from SSE stream reads.
- Shared `readRepoTextFile` helper enforcing regular-file, symlink-containment, 2 MiB size-cap, and UTF-8 checks across both CLI `explain` and MCP `explain_file`.

## [v0.1.0] - 2026-11-10

### Added
- Initial release of `stai` with zero third-party Go dependencies.
- `stai gen`, `stai review`, `stai review-branch`, `stai pr`, `stai pr-title`, `stai stash-msg`, `stai explain`, `stai split`, `stai changelog`, `stai apply-fixes`, `stai mergetool`, `stai install`, `stai uninstall`, `stai config`, `stai doctor`, and `stai mcp` (`review_diff`).
- SourceTree custom-action registration, git hooks (`prepare-commit-msg`, `pre-commit`, `pre-push`), layered TOML config, and bilingual `zh-CN` / `en` UI & prompts.
