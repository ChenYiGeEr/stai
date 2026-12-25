# stai — AI Companion for SourceTree

[中文](README.md) | English

stai is a standalone CLI that plugs into SourceTree workflows through standard
git mechanisms (hooks, custom actions). It is not a SourceTree plugin
(SourceTree has no plugin API — see [docs/design.md](docs/design.md)).

## UI language

The language of CLI text, system notifications and AI output (commit
messages, PR descriptions, review reports, ...) is controlled by
`[global] lang`: `zh-CN` (default) or `en`. The `STAI_LANG` environment
variable overrides it temporarily.

## Feature status

| Feature | Command | Status |
| --- | --- | --- |
| Commit message generation | `stai gen`, `stai hook prepare-commit-msg`, `stai install` | ✅ Available (M1) |
| Pre-commit / historical review | `stai review`, `stai review -rev <sha\|range>`, `stai hook pre-commit` | ✅ Available (M2) |
| PR description generation | `stai pr` (auto-discovers repo PR templates) | ✅ Available (M3-A) |
| PR title generation | `stai pr-title` | ✅ Available (M3-C) |
| Branch review | `stai review-branch`, `stai hook pre-push` | ✅ Available (M3-B) |
| Stash message generation | `stai stash-msg` | ✅ Available (M3-C) |
| File / commit explanation | `stai explain <file>`, `stai explain -commit <sha>` | ✅ Available (M3-C) |
| Code archaeology | `stai why <file>:<start>[,<end>]` | ✅ Available |
| Interactive repo chat | `stai chat [-model <name>] [repo]` (TUI + `!git` exec + `/model` memory + `/settings`) | ✅ Available |
| Commit split suggestion | `stai split` | ✅ Available (M3-C) |
| Branch squash message | `stai squash-msg [-base <ref>]` | ✅ Available |
| Changelog generation | `stai changelog [since]` | ✅ Available (M3-C) |
| Local secret redaction & alerting | `[security] redact_secrets` (enabled by default) | ✅ Available |
| Read-only MCP server | `stai mcp` (4 read-only tools) | ✅ Available |
| Review patch adoption | `stai apply-fixes` | ✅ Available |
| Configuration wizard | `stai config` | ✅ Available |
| Setup diagnosis | `stai doctor` | ✅ Available |
| Conflict resolution assist | `stai mergetool` | ✅ Available (text conflicts) |

## Prerequisites

- macOS (the SourceTree integration relies on `osascript`, `pbcopy` and
  SourceTree's `actions.plist`);
- SourceTree (check version 4.2.21 (macOS));
- Go 1.24+ (only for building from source; pure Go, CGO-free single static binary);
- An OpenAI-compatible model endpoint — local Ollama by default
  (`http://localhost:11434/v1`), LM Studio or API gateways work too.

## Installation

Run in a repository root (after a global install it works in any repo):

```bash
stai install                  # runs the config wizard on first use; writes hooks + registers SourceTree custom actions
stai install -no-sourcetree   # hooks only, leave SourceTree alone
stai uninstall                # remove everything install wrote (stai-owned entries only)
stai config                   # re-run the config wizard (old config is backed up to .bak)
stai config --path            # print the global config path
stai doctor                   # check the stai installation and runtime environment
stai mcp                      # expose 4 read-only tools as an MCP server (stdio) for MCP clients
```

`install` does the following:

1. If the global config file `~/.config/stai/config.toml` does not exist and
   stdin is an interactive terminal, it runs a guided wizard: choose the
   language, enter the provider base URL and API key, pick a model from the
   `/models` endpoint (or type one manually if the endpoint fails), and select
   which SourceTree custom actions to register (`all` or a subset). The
   resulting config file is written before the hooks are installed.
2. Writes a `prepare-commit-msg` hook into the current repo (on a CLI
   commit, if the message file is still empty after comments are removed,
   the hook writes a generated message into that file and never blocks the
   commit; this is separate from the SourceTree commit-box path below);
3. Writes a `pre-commit` hook (reviews and blocks only when
   `review.strict = true`; passes otherwise);
4. Writes a `pre-push` hook (reviews the branch diff and blocks the push
   only when `pre_push.strict = true`; passes otherwise);
5. Registers the selected custom actions in SourceTree's action storage,
   `~/Library/Application Support/SourceTree/actions.plist`. The default
   menu captions are Chinese (fixed defaults, independent of `global.lang`;
   override them via the `sourcetree.*_caption` keys):
   - **AI 生成提交信息**, params `gen $REPO`, shortcut **⌥G**;
   - **AI 审查改动**, params `review $REPO`, shortcut **⌥R**;
   - **AI 生成 PR 描述**, params `pr $REPO`, shortcut **⌥P**;
   - **AI 生成 PR 标题**, params `pr-title $REPO`, no shortcut;
   - **AI 审查分支**, params `review-branch $REPO`, no shortcut;
   - **AI 生成 stash 信息**, params `stash-msg $REPO`, no shortcut;
   - **AI 解释选中文件**, params `explain -file=$FILE -repo=$REPO`, no
     shortcut (requires a selected file; select one file at a time);
   - **AI 解释选中提交**, params `explain -commit=$SHA -repo=$REPO`, no
     shortcut (log context menu; select one commit at a time);
   - **AI 审查选中提交**, params `review -no-color -rev=$SHA $REPO`, no
     shortcut (log context menu; does not write a patch manifest);
   - **AI 拆分 commit 建议**, params `split -repo=$REPO`, no shortcut;
   - **AI 生成 changelog**, params `changelog -repo=$REPO`, no shortcut.

   (`$REPO` is expanded by SourceTree to the repository path; shortcuts can
   be changed in SourceTree → Settings → Custom Actions.)

`uninstall` always removes the hooks, the SourceTree custom actions, and the
log file. In an interactive terminal it also asks whether to remove the global
config file. Both `install` and `uninstall` are idempotent: install replaces
old entries pointing at the same binary or carrying the same captions;
uninstall removes only hooks marked `installed by stai` and stai's action
entries — anything created by other tools is preserved.

> **Note**: quit SourceTree before re-running `install`. While running,
> SourceTree overwrites `actions.plist` from its in-memory list, which
> discards the registration. Restart SourceTree afterwards to see the menu
> items.

Before `install` writes `actions.plist`, and when `doctor` checks that file,
stai looks for a running app by two case-sensitive exact process names:
`pgrep -x Sourcetree` and `pgrep -x SourceTree`. The verified process name is
`Sourcetree`. The `SourceTree` check is only an exact-name compatibility
match; it is not a claim that any current version was verified to still use
that spelling. If either name is running, the command prints the sentence
below on stderr (an interactive `install` puts it in its own block) or in the
doctor report, then keeps writing or checking. The exit code does not become
a failure because of this warning:

> A running SourceTree may overwrite the file just written with the action
> list it still has in memory. Quit SourceTree before installing, then open
> it again after installing.

If neither exact name is running, this warning is not printed. The check does
not use a window title, a plist lock, or a bundle path, and it does not do a
case-insensitive or substring match.

## Usage

### Custom actions (SourceTree 4.2.21 on macOS)

Stage your changes in SourceTree 4.2.21 (macOS), then press **⌥G**
(**Actions → Custom Actions → AI 生成提交信息**). The main path is
**⌥G → notification → Cmd+V in the commit box**:

1. The generated message is copied to the clipboard and shown in a system
   notification that does not take focus (SourceTree discards custom-action
   stdout — without the notification you would see nothing);
2. Click into the commit box and press Cmd+V;
3. Review, edit, and commit.

Opening the commit box does not run `prepare-commit-msg`. The window focus
never changes; nothing is written into the commit box without your
confirmation, and your existing draft is never overwritten.

Committing from an empty box on SourceTree 4.2.21 (macOS) first shows the
system warning "Empty Commit Message / 你没有填写提交说明". After you confirm
that warning, git runs `prepare-commit-msg`. The hook writes the message
file; the generated text does not show up in the commit box.

These SourceTree statements are limited to 4.2.21 (macOS). Windows and older
versions are outside what this document has checked. Other unchecked versions
are outside it as well.

CLI equivalent: `stai gen`; `stai gen --edit` first shows an editable dialog
and copies only after confirmation.

### CLI commit with an empty message file (hook writes the message file)

This section describes command-line `git commit` only. The hook works on
git's message file.

When the message file is still empty after comments are removed,
`prepare-commit-msg` generates a message and writes it into that file. After
the write succeeds, the hook posts a notification that does not take focus,
saying this commit used a generated message. It does not write the file and
does not post that notification when the file already has a message, on
merge, squash, or amend (`source == "commit"`), when nothing is staged, or
when `STAI_DISABLE` is set.

On failure the hook may report the error through that same notification
channel and still exits 0, so the commit is not blocked. If you confirm an
empty commit and generation fails, an empty commit can still be left behind;
this policy is unchanged. A 120-second internal timeout caps the wait.

### Pre-commit review (M2)

Stage your changes, then run **Actions → Custom Actions → AI 审查改动**
(or press ⌥R):

- The report prints to stdout (CLI) or shows up in a system notification
  (SourceTree);
- Both review actions (**AI 审查改动**, **AI 审查分支**) enable
  "Show Full Output", so SourceTree pops up the output window with the full
  report;
- Severity labels are uppercase `[HIGH]` / `[MEDIUM]` / `[LOW]`;
- With `review.suggest_fixes` (default `true`) each finding is followed by a
  `> Suggested fix: ...` line; suggestions appear on stdout and in the
  report file, while notifications stay concise. If the model also attaches a
  parseable unified diff, a patch preview is shown under that suggestion and
  the report counts how many are adoptable. A one-line idea with no valid
  diff is not auto-adoptable, and the review does not fail because of that.
  When at least one patch is adoptable, the list is written to
  `.git/stai-review-fixes.json` (not committed). With `suggest_fixes = false`
  there is no patch block and no list;
- SourceTree actions run with `-no-color` (plain text in the output window);
  run `stai review` / `stai review-branch` in a terminal for colored output;
- Notifications and the report file stay plain text;
- When changed lines exceed `review.group_max_lines` (default 100), the diff
  is split into per-file groups, reviewed group by group, then merged and
  sorted (high → low). Small models miss issues in large diffs that dilute
  their attention; per-file review mitigates this (grouping design borrowed
  from alibaba/open-code-review);
- `review.deterministic` defaults to `true`: stai derives a deterministic
  `seed` from the diff and config, uses `base seed + group index` per group,
  and caches results in `.git/stai-review-cache.jsonl` so repeated reviews of
  the same diff return the same output without calling the model again;
- Force a fresh review with `--no-cache` or `STAI_NO_CACHE=1`;
- If a provider call fails mid-review (e.g. 1 of 6 groups times out), stai
  prints the findings from the groups that completed, then prints the error,
  and exits with code 1. Already-discovered issues are no longer discarded.
- If the provider does not support `seed` (some local models), a one-time log
  warning is emitted; disable seed sending with `review.seed = false` or turn
  off determinism entirely with `review.deterministic = false`;
- The review prompt embeds two core principles (precision beats recall; no
  findings deterministic tooling already surfaces) plus a condensed Go
  checklist (injected when the diff touches `.go` files); `review.rules`
  appends project-specific rules;
- When findings exceed `review.notify_max_findings` (default 5), the
  notification shows a per-severity summary and the full report goes to
  `review.report_path` (default `.git/stai-review.md`), whose path is
  included in the notification;
- With no findings the notification shows "OK — no issues found";
- review can use a stronger model via `review.base_url` / `review.model`
  while gen stays on the fast local one (see the config table).

CLI equivalent: `stai review`; `stai review -strict` enables strict mode for
this run (exit code 1 on high-severity findings, scriptable).

`stai review` also supports:

- `-format json [-output result.json]`: structured output `{"complete":bool,"error":string,"findings":[...]}` for CI / MCP / scripts. A finding may include an optional `patch`; `complete`, `error`, `severity`, `location`, `message`, and `suggested_fix` stay. With `-output` the JSON goes to the file and stdout gets a one-line summary;
- `-rev <sha|range>`: review a historical commit (including root commits) or range (e.g. `HEAD~3..HEAD`) without overwriting `.git/stai-review-fixes.json`;
- `-resume <id>`: when a group fails, session progress is recorded in `.git/stai-review-sessions.jsonl` (7-day TTL) and the failure message shows an 8-char short ID; re-running with `-resume` reviews only the remaining groups;
- `-no-cache`, `-no-validate-locations`: skip the cache / location validation for one run;
- **Local secret scanning & redaction**: `[security] redact_secrets = true` by default — scans and redacts common credentials/private keys locally before sending text to the LLM, and emits deterministic `[HIGH]` findings whenever added diff lines contain hardcoded secrets.
- **Read-only multi-turn review**: `review.agent = true` by default. `stai review` / `review-branch` / `review -rev` can call `file_read`, `file_read_diff`, `file_find`, and `code_search` on models that support OpenAI-compatible `tools`. Staged review reads the index, branch review reads `HEAD`, and `-rev` reads that commit tree — never the possibly dirty working tree. `review.agent = false` or a provider that rejects tools falls back to single-shot review. `pre-commit` / `pre-push` hooks always stay single-shot.

### Branch-level helpers (M3-A/B/C)

#### PR description (M3-A)

Run **Actions → Custom Actions → AI 生成 PR 描述** (or press ⌥P):

- Reads the diff of the current branch against `pre_push.base_ref`
  (default `origin/main`);
- Auto-discovers repository PR templates (`.github/pull_request_template.md`,
  `.gitlab/merge_request_templates/Default.md`, etc., or an explicit
  `[pr] template_path`) and populates their sections and checklists; falls back
  to `## Summary` and `## Main changes` when no template is present;
- Produces the PR title and description in a SINGLE model call: the
  clipboard holds the combined block (title line, blank line, then the body),
  and the notification subtitle shows the title line;
- The title is validated as a Conventional Commits subject (auto-retried on
  violation) — cut the first line into the title field and paste the rest as
  the PR body on GitHub/GitLab.

CLI equivalent: `stai pr`. Use `stai pr-title` when you only want the
one-line title.

#### Branch review (M3-B)

Run **Actions → Custom Actions → AI 审查分支** (menu only, no default
shortcut):

- Reviews the full branch diff against `pre_push.base_ref`;
- Everything else matches `stai review`: report, notification, report file,
  severity summary.

CLI equivalent: `stai review-branch`; `stai review-branch -strict` for a
strict run.
The patch list shares `.git/stai-review-fixes.json` with `stai review`. When
the source is `review-branch`, `apply-fixes` changes the worktree only and
does not `git add`.

With `pre_push.strict = true`, `git push` triggers a branch review
automatically: **high**-severity findings block the push, everything else
passes. Off by default; AI or parse failures never block a push.
Bypass: `STAI_DISABLE=1 git push ...` or `git push --no-verify`.

#### Apply review patches

On a TTY, after a review, run `stai apply-fixes` (optional repo path;
`stai apply-fixes --dry-run` only checks and previews):

- `a` accepts the current entry. A `review` source writes the worktree and
  `git add`s the affected paths; a `review-branch` source only changes the
  worktree;
- `s` skips the entry; `p` shows the preview again and writes nothing; `q`
  stops and keeps entries already accepted with `a`;
- Without a TTY, stai does not write silently: it prints the reason and
  exits 1. This slice does not open Terminal for `apply-fixes`, and it does
  not register a new SourceTree action. There is no `--all` or `--yes`.

#### Stash message (M3-C)

Run **Actions → Custom Actions → AI 生成 stash 信息**:

- Reads the working-tree changes vs HEAD (staged + unstaged tracked files)
  and generates a one-line description;
- Copies it to the clipboard — paste into SourceTree's Stash dialog.

CLI equivalent: `stai stash-msg`.

#### PR title (M3-C)

Run **Actions → Custom Actions → AI 生成 PR 标题**:

- Reads the diff of the current branch against `pre_push.base_ref`;
- Generates a one-line Conventional Commits style title and copies it to the
  clipboard;
- Paste into the PR title field on GitHub/GitLab.

CLI equivalent: `stai pr-title`.

#### File and commit explanation (M3-C)

Select a single file in SourceTree (one file at a time) and run
**Actions → Custom Actions → AI 解释选中文件**, or right-click a commit in the
log view and run **AI 解释选中提交**:

- File mode: reads the selected file and explains its responsibility, key
  structure and caveats in 2-5 sentences;
- Commit mode: reads the commit metadata and diff, summarizing intent, main
  changes, and potential impact;
- Copies the explanation to the clipboard (and streams on interactive TTYs).

CLI equivalent: `stai explain <file>`, `stai explain -commit <sha>`.

#### Code archaeology (`stai why`)

```bash
stai why internal/ai/review.go:120,160
stai why -limit 15 cmd/stai/mcp.go:40
```

- Uses `git log -L` to trace the evolution of the selected line range and
  summarizes why the code was introduced and how it evolved;
- Streams on interactive TTYs and copies the summary to the clipboard.

#### Interactive repository chat (`stai` / `stai chat`)

```bash
stai                              # default command: launch interactive chat in current git repo
stai /path/to/repo                # target a specific local git repo (errors if not a git repo)
stai -model gpt-5.4 -effort high  # override model & reasoning effort for this session
stai --help                       # view rich grouped help, examples, and config summary
```

- Full-screen Charm Bubble Tea TUI featuring a 3D gradient `STAI` banner, full-width color-coded top/bottom dividers (`you` sky-blue right, `stai` violet left, `!git` amber right), pinned bottom composer, simultaneous mouse-wheel scrolling and in-viewport drag-to-copy (CJK & ANSI aware), and a live repository snapshot (branch, ahead/behind, `status`, last 20 commits, branches, stashes, and `reflog`);
- Rich per-message metadata headers (`you` send time, `stai` model/effort/response time/latency/token count, `!git` timestamp/latency/exit status) plus `[1]`/`[2]` numbered suggested command lists inside AI replies;
- Typing `/` opens a frequency-sorted bilingual slash-command palette (persisted in `~/.config/stai/chat-state.json`), and typing `/run ` opens a numbered picker for suggested commands;
- `/model [name] [effort]` switches both model and OpenAI `reasoning_effort` (interactive 2-step flow or 2-arg command) with cross-session memory; `/effort` (`/think`, `/reasoning`) adjusts effort independently (`off` omits `reasoning_effort`);
- `/settings` (alias `/config`) edits common `~/.config/stai/config.toml` keys live with localized descriptions for every setting, preserving comments and `0600` permissions;
- `!git <args...>` runs git directly without a shell (blocking `; | && $()`), prompts `[y/N]` before destructive operations, hands over TTY for interactive git subcommands (`commit`, `commit -e`, `rebase -i`, `add -p`), and feeds redacted, bounded output back into conversation history;
- Built-in aliases: `/run` (`/exec`, `/execute`), `/copy` (`/cp`, `/yank`), `/effort` (`/think`, `/reasoning`), `/diff` (`/changes`), `/show <sha>`, `/refresh` (`/reload`), `/clear` (`/reset`), `/help` (`/?`), `/exit` (`/quit`, `/q`).

#### Branch squash message (`stai squash-msg`)

```bash
stai squash-msg                  # compares against pre_push.base_ref (default origin/main)
stai squash-msg -base main       # explicit base ref
```

- Reads all commits and the combined diff on the current branch relative to the
  base ref, generating a single clean Conventional Commits message suitable for
  `git rebase -i` or PR squash merges;
- Copies the result to the clipboard without mutating git history.

#### Commit split suggestion (M3-C)

Run **Actions → Custom Actions → AI 拆分 commit 建议**:

- Reads the staged diff and suggests how to split it into logical commits;
- Each proposed commit comes with its file list; copied to the clipboard.

CLI equivalent: `stai split`.

#### Changelog (M3-C)

Run **Actions → Custom Actions → AI 生成 changelog**:

- By default reads the history from the most recent tag
  (`git describe --tags --abbrev=0`) to HEAD;
- Generates a categorized markdown changelog and copies it to the clipboard;
- Pass a range explicitly: `stai changelog v1.0.0`.

With `review.strict = true` (global or repo config), every `git commit` is
reviewed before it lands:

- **high**-severity findings block the commit and the report shows in the
  commit output;
- no high findings, model errors, or unparseable output all pass (AI
  failures never block a commit);
- bypass: `STAI_DISABLE=1 git commit ...` or `git commit --no-verify`.

Off by default. Run in advisory mode (⌥R / `stai review`) for a while and
check the false-positive rate on your project before enabling it.

> Tip: review quality depends on the model. Use a small local model for gen
> (seconds) and point `review.model` at a stronger one; with a small local
> model, lowering `review.group_max_lines` (e.g. 50) improves recall at the
> cost of more serial calls and longer waits. review-branch inherits the
> same `review.*` model and threshold settings.

Disable hooks temporarily (without uninstalling):
`STAI_DISABLE=1 git commit ...` or `STAI_DISABLE=1 git push ...`

## Configuration

Configuration is merged in this order, later winning:

1. Built-in defaults
2. Global config `~/.config/stai/config.toml`
3. Repo config `.stai.toml` (in the repo root; committable for team-wide
   conventions)
4. Environment variables (highest priority, for temporary overrides)

Every key has a default; the example below is a complete starting point:

```toml
[global]
lang = "zh-CN"            # UI and AI output language: "zh-CN" or "en"
ignore_patterns = [       # diff exclude globs; set to [] to disable defaults
  "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "Cargo.lock",
  "go.sum", "poetry.lock", "Gemfile.lock", "composer.lock",
  "*.min.js", "*.min.css",
]

[provider]
base_url        = "http://localhost:11434/v1"
api_key         = ""
model           = "qwen2.5-coder:7b"
timeout_seconds = 120

[commit]
style            = "conventional"
types            = ["feat", "fix", "refactor", "docs", "chore", "test", "style", "perf", "build", "ci"]
subject_max      = 50
body_min_lines   = 100
body_min_files   = 3
body_max_items   = 5
max_diff_chars   = 60000
retries          = 1

[review]
strict = false
notify_max_findings = 5
report_path = ".git/stai-review.md"
group_max_lines = 100
concurrency = 4                                  # parallel group reviews; remote providers benefit, a local single GPU queues, 1 = serial
suggest_fixes = true                             # ask the model for a concrete fix per finding
deterministic = true                             # derive deterministic seed from diff+config and enable result caching
seed = true                                      # send seed in request (provider support required)
cache = true                                     # enable .git/stai-review-cache.jsonl local result cache
# rules = ["every error in a new function must be logf'd or returned"]  # project-specific review rules
# base_url = "" / api_key = "" / model = ""        # review-only model overrides; empty inherits [provider]
# temperature = 1                                  # set when the review model only accepts temperature=1

[hook]
timeout_seconds = 120

[chat]
# model = ""              # optional default model for stai chat (/model remembers last choice in chat-state.json)
# temperature = 0.2       # empty inherits provider.temperature
# max_history = 20        # max conversation turns retained

[pre_push]
base_ref = "origin/main"  # comparison baseline for PR descriptions, branch review and the pre-push hook
strict = false            # true: review the branch diff before git push and block on high findings

[pr]
# template_path = ""      # explicit PR template path (relative to repo root); empty = auto-discover standard templates

[security]
redact_secrets = true     # locally scan and redact hardcoded secrets/private keys before LLM calls, and emit [HIGH] in review
# allow_patterns = []     # regex patterns for allowed test/placeholder secrets

[notify]
title    = "stai"
subtitle = ""  # empty = pick the zh/en default text automatically

[sourcetree]
action_caption            = "AI 生成提交信息"
shortcut_key_code         = 5
shortcut_modifiers        = 524288
shortcut_display          = "⌥G"
review_action_caption     = "AI 审查改动"
review_shortcut_key_code  = 15
review_shortcut_modifiers = 524288
review_shortcut_display   = "⌥R"

[log]
path = "~/Library/Logs/stai.log"
```

Reference:

Note: the `sourcetree.*_caption` defaults are Chinese menu captions — they are
fixed config defaults and do NOT follow `global.lang`; set them explicitly if
you want English menu items.

| Key | Default | Description |
| --- | --- | --- |
| `global.lang` | `zh-CN` | Language of CLI text, notifications and AI output; strictly `zh-CN` or `en`; invalid values fall back to `zh-CN` with one warning |
| `provider.base_url` | `http://localhost:11434/v1` | OpenAI-compatible endpoint (Ollama, LM Studio, gateways) |
| `provider.api_key` | `""` | API key; empty for local models |
| `provider.model` | `qwen2.5-coder:7b` | Model name |
| `provider.timeout_seconds` | `120` | Per-request timeout (seconds); for review, each group gets its own timeout, so multiple groups do not share one global countdown |
| `provider.temperature` | `0` | Request temperature, `0` = deterministic; some models only accept `1` |
| `commit.style` | `conventional` | Only `conventional` is supported; other values error out |
| `commit.types` | `feat` … `ci` (10 total) | Allowed types; out-of-list output is retried, then errors |
| `commit.subject_max` | `50` | Subject length hint (characters) given to the model |
| `commit.body_min_lines` | `100` | Write a body only above this many changed lines |
| `commit.body_min_files` | `3` | … or above this many touched files |
| `commit.body_max_items` | `5` | Max body bullets |
| `commit.max_diff_chars` | `60000` | Diffs longer than this are truncated before sending |
| `commit.retries` | `1` | Retries after a non-conforming reply |
| `review.strict` | `false` | `true`: the pre-commit hook blocks on high-severity findings (see "Strict mode") |
| `review.notify_max_findings` | `5` | Above this many findings the notification shows a summary and the full report goes to the report file |
| `review.report_path` | `.git/stai-review.md` | Full report location (relative to the repo root) |
| `review.group_max_lines` | `100` | Changed lines above this split the diff into per-file review groups (open-code-review's grouping threshold) |
| `review.concurrency` | `4` | Parallel group reviews; remote providers cut wall time, a local single GPU queues, `1` = serial |
| `review.suggest_fixes` | `true` | Ask the model for a concrete fix per finding, shown on stdout and in the report file; notifications stay summary-only |
| `review.deterministic` | `true` | `true`: derive a deterministic seed from diff+config and enable result caching for repeatable reviews |
| `review.seed` | `true` | `true`: send a `seed` in the request; set to `false` if the provider does not support it |
| `review.cache` | `true` | `true`: enable `.git/stai-review-cache.jsonl` local result cache |
| `review.validate_locations` | `true` | Validate that finding locations appear in this diff; drifted file/line findings are dropped. One-off off: `stai review -no-validate-locations` |
| `review.bundle` | `true` | Smart bundling: related files (same dir, locale suffixes like `_en`/`_zh`, test/platform suffixes) go into the same review group first (inspired by open-code-review smart bundling) |
| `review.agent` | `true` | Enable the read-only multi-turn tool loop for interactive review; `false` restores single-shot diff review. Hooks ignore this switch and stay single-shot |
| `review.max_tool_rounds` | `16` | Max tool-calling rounds per review group; at the cap the model is asked for final findings from the context already collected |
| `review.rules` | `[]` | Project-specific review rules appended verbatim to the review prompt |
| `[[review.rule]]` | (none) | Path-scoped rules: `include`/`exclude` globs (slash-free patterns also match the base name); matching files get the block's rules on top of the global rules |
| `review.base_url` / `review.api_key` / `review.model` | inherit `[provider]` | Review-only model overrides; lets review use a big model while gen stays on the fast local one |
| `review.temperature` | inherit `provider.temperature` | Set only when the review model restricts temperature (e.g. reasoning models that accept only `1`) |
| `hook.timeout_seconds` | `120` | Overall hook timeout (seconds) for `prepare-commit-msg`, `pre-commit` and `pre-push` |
| `chat.model` | inherit `provider.model` | Default model for `stai chat` (below `-model`, `STAI_MODEL`, and `chat-state.json`) |
| `chat.temperature` | inherit `provider.temperature` | Separate sampling temperature for `stai chat` |
| `chat.max_history` | `20` | Maximum conversation turns retained in `stai chat` |
| `pre_push.base_ref` | `"origin/main"` | Comparison baseline for PR descriptions, branch review, squash-msg, and the pre-push hook |
| `pre_push.strict` | `false` | `true`: review the branch diff before `git push` and block on high findings |
| `pr.template_path` | `""` | Explicit PR template path (relative to repo root, symlink-contained); empty auto-discovers standard GitHub/GitLab templates |
| `security.redact_secrets` | `true` | Locally scan and redact hardcoded secrets/private keys before LLM requests and emit deterministic `[HIGH]` findings on added diff lines |
| `security.allow_patterns` | `[]` | Regex patterns for allowed test/placeholder secrets (validated at config load time) |
| `notify.title` | `stai` | System notification title |
| `notify.subtitle` | `""` (empty = language-dependent default) | Notification subtitle for generated commit messages |
| `sourcetree.action_caption` | `AI 生成提交信息` | Menu caption of the commit-message action; re-run `stai install` after changing |
| `sourcetree.shortcut_key_code` | `5` | Shortcut key code, `5` = G |
| `sourcetree.shortcut_modifiers` | `524288` | Modifier flags, `524288` = Option (⌥) |
| `sourcetree.shortcut_display` | `⌥G` | Shortcut display text |
| `sourcetree.review_action_caption` | `AI 审查改动` | Menu caption of the review action; re-run `stai install` after changing |
| `sourcetree.review_shortcut_key_code` | `15` | Review shortcut key code, `15` = R |
| `sourcetree.review_shortcut_modifiers` | `524288` | Modifier flags, `524288` = Option (⌥) |
| `sourcetree.review_shortcut_display` | `⌥R` | Review shortcut display text |
| `sourcetree.pr_action_caption` | `AI 生成 PR 描述` | Menu caption of the PR-description action |
| `sourcetree.pr_shortcut_key_code` | `35` | PR shortcut key code, `35` = P |
| `sourcetree.pr_shortcut_modifiers` | `524288` | Modifier flags, `524288` = Option (⌥) |
| `sourcetree.pr_shortcut_display` | `⌥P` | PR shortcut display text |
| `sourcetree.review_branch_action_caption` | `AI 审查分支` | Menu caption of the branch-review action |
| `sourcetree.stash_msg_action_caption` | `AI 生成 stash 信息` | Menu caption of the stash-message action |
| `sourcetree.pr_title_action_caption` | `AI 生成 PR 标题` | Menu caption of the PR-title action |
| `sourcetree.explain_action_caption` | `AI 解释选中文件` | Menu caption of the file-explain action |
| `sourcetree.explain_commit_action_caption` | `AI 解释选中提交` | Menu caption of the commit-explain log action (`$SHA`) |
| `sourcetree.review_commit_action_caption` | `AI 审查选中提交` | Menu caption of the commit-review log action (`$SHA`) |
| `sourcetree.split_action_caption` | `AI 拆分 commit 建议` | Menu caption of the commit-split action |
| `sourcetree.changelog_action_caption` | `AI 生成 changelog` | Menu caption of the changelog action |
| `log.path` | `~/Library/Logs/stai.log` | Diagnostic log: every `gen` / `review` / `pr` / hook run and clipboard result |

A repo-level `.stai.toml` uses the same structure; write only the keys you
want to override.

### Environment variables

| Variable | Effect |
| --- | --- |
| `STAI_BASE_URL` | Overrides `provider.base_url` |
| `STAI_API_KEY` | Overrides `provider.api_key` |
| `STAI_MODEL` | Overrides `provider.model` |
| `STAI_LANG` | Overrides `global.lang` (`zh-CN` or `en`) |
| `STAI_REDACT_SECRETS` | Overrides `security.redact_secrets` (`0`/`false` disables local redaction for one run) |
| `STAI_DISABLE` | When non-empty, hooks pass through without generating anything |
| `NO_COLOR` | When non-empty, disables ANSI colors in usage, wizard and doctor output |

## Development

```bash
go build ./...                 # build
go test ./...                  # tests
go run ./cmd/stai help         # command help
```

## Layout

```
cmd/stai/            CLI entrypoint and subcommands (gen / hook / review / review-branch / apply-fixes / pr / pr-title / stash-msg / explain / why / split / squash-msg / changelog / mergetool / install / uninstall / config / doctor / mcp)
internal/ai          OpenAI-compatible client; commit/PR/stash/explain/why/split/squash-msg/changelog generation, staged/branch/historical review, merge-hunk advice, review cache and sessions
internal/applyfixes  review patch parsing, path safety validation, manifest handling and per-entry interactive adoption
internal/config      layered configuration loading
internal/git         git command wrappers (staged/branch/worktree/rev diffs, PR template discovery, git show, git log -L, tags, hook paths)
internal/i18n        zh/en CLI string tables and language switching
internal/mergetool   text conflict parsing, non-text conflict rejection and per-hunk interactive session
internal/redact      local secret scanning, redaction before LLM calls, and deterministic added-line findings
docs/                design notes (design.md) and slice proofs (proofs/)
```

## Security

See [SECURITY.md](SECURITY.md) for the security design (config file permissions, path validation, threat model).

## MCP Server

`stai mcp` exposes four strictly **read-only** tools over stdio JSON-RPC (never modifying the worktree, index, or patch manifest; each loads the target repository's `.stai.toml` and applies local secret redaction) for MCP clients such as Claude Code or Cursor:

- `review_diff`: review `diff` text or a `repo_dir` (staged changes, or branch changes with `base_ref`), with optional `no_cache` and `no_validate_locations`; returns `{complete, error, findings[]}`. The read-only tool loop runs only when the tool itself fetches the staged or `base_ref` diff; a caller-supplied `diff` stays single-shot;
- `generate_commit_message`: generate a Conventional Commits message from `diff` or staged changes in `repo_dir`; returns `{message}`;
- `generate_pr_description`: generate a PR title and markdown description from `diff` or branch changes in `repo_dir` (auto-discovering any repository PR template); returns `{title, body, template_path?}`;
- `explain_file`: explain a single file inside `repo_dir` (strictly enforcing repo containment and symlink checks); returns `{file, explanation}`.

> Tip: In CLI mode, `review` / `review-branch` accept `-stats` to print request count, token usage, and elapsed time to stderr (plus live group progress on interactive terminals); `explain` / `why` / `split` / `changelog` stream via SSE on TTYs; clipboard and desktop notifications support macOS, Linux, and Windows; `./install.sh` prefers SHA-256-verified prebuilt GitHub Release binaries (pass `--from-source` to force `go install`).

## Roadmap

- **M1 — commit message generation** (done): `stai gen` (generate & copy),
  `stai hook prepare-commit-msg` (CLI empty message-file fallback), `stai install`.
  Acceptance: full flow works inside SourceTree without leaving the GUI.
- **M2 — pre-commit review** (done): `stai review` (⌥R custom action,
  advisory mode) + `stai hook pre-commit` (`review.strict` gate) +
  `stai uninstall`.
  Acceptance: ⌥R shows a report in SourceTree; strict mode blocks commits on
  high-severity findings; AI failures never block.
- **M3-A/B/C — branch-level helpers** (done): `stai pr` (PR description),
  `stai pr-title` (PR title), `stai review-branch` / `stai hook pre-push`
  (branch review), `stai stash-msg` (stash message), `stai explain` (file
  explanation), `stai split` (commit split suggestion), `stai changelog`
  (changelog generation).
  Acceptance: ⌥P generates a PR description in SourceTree; review-branch
  reuses M2's review pipeline on branch diffs via action and hook; all new
  actions deliver via the clipboard without changing window focus.
- **Text conflict resolution assist** (done): `stai mergetool` wired into
  `git config mergetool`, offering per-hunk "explain + recommend + preview +
  write after explicit key choice" interaction, launching Terminal.app on macOS
  when invoked without a TTY.
- **Review patch adoption** (done): `stai review` / `stai review-branch` emit
  adoptable unified diff previews and a patch manifest; `stai apply-fixes`
  checks and previews each patch and writes only after pressing `a`.
- **Security, history tools, and read-only MCP suite** (done): local secret
  scanning/redaction and deterministic review alerts (`internal/redact`),
  automatic PR template discovery in `stai pr`, historical `stai review -rev`
  and `stai explain -commit` (with SourceTree `$SHA` log actions), code
  archaeology (`stai why`), branch squash messages (`stai squash-msg`), and four
  read-only MCP tools (`review_diff`, `generate_commit_message`,
  `generate_pr_description`, `explain_file`).
- **Review agent tool calling (phase 1)** (done): interactive review and
  eligible MCP `review_diff` calls default to a four-tool read-only loop;
  hooks stay single-shot.
- **Upcoming slices** (approved order in [docs/design.md](docs/design.md)):
  `split --apply` → `auto_apply` → non-text conflict handling.

## Changelog & Contributing

- Release history: [CHANGELOG.md](CHANGELOG.md)
- Development guidelines, testing, and safety invariants: [CONTRIBUTING.md](CONTRIBUTING.md)

## License

Released under the [MIT License](LICENSE).
