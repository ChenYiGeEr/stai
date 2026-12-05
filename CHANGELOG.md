# Changelog

All notable changes to `stai` are documented in this file.

## [Unreleased]

### Added
- **Interactive repository chat (`stai` / `stai chat [-model <name>] [-effort <off|low|medium|high>] [repo]`)**: Full-screen Charm Bubble Tea TUI (now the default command when running bare `stai`) featuring a 3D multi-color gradient `STAI` banner, full-width color-coded top/bottom dividers with timestamps/latency/token metadata, lightweight Markdown highlighting, simultaneous mouse-wheel scroll and CJK/ANSI-aware drag-to-copy, frequency-sorted `/` slash-command palette and `/run ` numbered command picker, `/model` 2-step model + `reasoning_effort` selection with persistent memory (`~/.config/stai/chat-state.json`), `/copy` clipboard shortcuts, `/settings` live config editor with bilingual per-item descriptions, and shell-free `!git ...` execution with `[y/N]` danger confirmation and TTY handoff.
- **Rich `stai --help` CLI output**: Upgraded `--help` / `-h` / `help` to Lip Gloss with the 3D gradient `STAI` banner, Quick Start examples, grouped command table highlighting `chat [default]`, `-v` / `--version` shorthand, and concise error prompts for unknown commands.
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
