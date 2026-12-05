---
name: stai
description: Drive the stai CLI to generate Conventional Commits messages (stai gen), run AI code review on staged changes or on the whole branch (stai review / review-branch), and produce PR title+description (stai pr / pr-title) against any target git repository. Use this skill whenever the user asks you to write or propose a commit message, review changes before committing, do a pre-commit / pre-push quality gate, summarize a branch as a PR description, or generally leans on stai for these — even if they don't say "stai" but say things like "帮我写个提交信息", "提交前审查一下", "生成 PR 描述", "commit message", "review my staged changes", or "draft a PR for this branch".
---

# stai — AI commit / review / PR workflow

stai is a local CLI that reads git diffs and calls an OpenAI-compatible LLM to
produce commit messages, code review reports, and PR text. You drive it with
plain shell commands against the target repository; the target project does not
need to have stai installed (hooks are optional), only the current machine does.

## Preconditions (check once, cheaply)

1. `stai` is on PATH. If not, check for a local source tree of stai and run
   `./install.sh`, or ask the user to install it.
2. `~/.config/stai/config.toml` exists and its provider URL is reachable
   (default is a local Ollama at `http://localhost:11434/v1`). If the LLM call
   fails with a connection error, tell the user to start their model service;
   do not retry blindly and never invent API keys.

Every command below takes the target repo as an optional positional argument.
When empty it uses the current working directory, so prefer passing the repo
path explicitly: the user's CWD may not be the target project.

## Task → command mapping

### Generate a commit message

```
stai gen <repo>
```

Reads the **staged** diff only. Prints the message to stdout and copies it to
the clipboard. If staged is empty, it errors out — stage changes with
`git add` first. Tell the user the commit message is also on their clipboard if
they are pasting it into a GUI like SourceTree.

### Code review before committing

```
stai review <repo>
```

Reviews the **staged** diff and prints a severity-annotated report.
Exit codes matter for automation:

- `0` — review completed (findings may still exist; no hard failure)
- `1` — review was incomplete (model error partway) or blocked by `--strict`
- `2` — staged diff is empty (nothing to review)

Agent-useful flags:

- `--strict` (or `-strict`) — exit 1 when any high-severity finding exists.
  Use when the user asks for a blocking review / quality gate.
- `--format json --output <file>` — machine-readable findings (with optional
  `patch` field when adoptable) written to a file; prefer this when you need to
  parse or fix findings programmatically.
- `--no-cache` — bypass the local result cache; use when the user suspects a time-out or the findings look out of sync.
- `--no-color` — strip ANSI escapes; use when capturing output to a file.
- `--rev <sha|range>` — review a historical commit (including root commits) or commit range (e.g. `HEAD~3..HEAD`) without touching `.git/stai-review-fixes.json`.
- `--stats` (or `-stats`) — print request count, token usage, and elapsed time to stderr.

### Agent-driven pre-commit loop (review → fix → verify → gen)

When the user asks you to "review, fix issues, and prepare a commit", drive the
loop yourself rather than expecting a blind CLI loop:

1. **Stage only intended files** — never blindly run `git add -u` over unrelated
   unstaged changes without checking `git status` first.
2. **Review** — run `stai review --no-color --no-cache <repo>` (or `--format json --output <file>`),
   or call the MCP `review_diff` tool (`repo_dir`, optional `base_ref`, `no_cache`, `no_validate_locations`).
3. **Triage with full repo context** — read the surrounding files before editing
   so you catch false positives and verify fixes against real callers/types.
4. **Fix & verify** — apply fixes for real findings (with user confirmation
   when intent or behavior is ambiguous), run the repo's test/lint suite, and
   re-stage the fixed files.
5. **Bound retries** — re-run `stai review` only if non-trivial fixes were made;
   stop after at most 3 rounds (or immediately if findings stop decreasing) to
   avoid burning tokens.
6. **Draft commit message** — run `stai gen <repo>` (which prints the message
   and copies it to the clipboard). Only run `git commit` / `git push` when the
   user explicitly asked you to.

### Review the whole branch before pushing / opening a PR

```
stai review-branch <repo>
```

Reviews the diff of the current branch against `pre_push.base_ref`
(default `origin/main`). Same flags and exit codes as `stai review`.

### Draft a PR (title + description)

```
stai pr <repo>
```

Reads the branch diff against `pre_push.base_ref`, automatically discovers any
repository PR template (`.github/pull_request_template.md`, etc., or `[pr] template_path`),
and produces a Conventional Commits-compliant title on line 1, then an empty line,
then the populated description (defaulting to `## 摘要` / `## 主要改动` when no
template exists). The full block is also copied to the clipboard — line 1 goes
into the PR title field, the rest into the body. For just the title: `stai pr-title <repo>`.

If `stai pr` fails because `origin/main` (the default `pre_push.base_ref`) does
not exist, override the base ref for this repo by creating a `.stai.toml` file
at the repo root:

```toml
[pre_push]
base_ref = "main"
```

Then rerun `stai pr <repo>`. Tell the user you created `.stai.toml` so they can
commit it if they want the setting to persist. Only add a temporary remote as a
fallback, and remove it immediately after the stai command finishes.

## Behavior notes that affect how you present results

- **Clipboard + system-notification side effects.** On macOS every review also
  fires a system notification and writes PR/gen output to the clipboard. When
  presenting results, tell the user what is on their clipboard so they don't
  get blind-sided by it.
- **Incomplete reviews.** A review can return partial findings plus an error
  (partial groups failed at the provider). The report is then framed with an
  "incomplete" header/footer and exit code is 1. Do not treat partial findings
  as the full result — report the error, show what was found, and suggest a
  rerun (cache means transient failures usually don't re-cost).
- **Language.** Output language comes from config `global.lang` (default
  `zh-CN`). Override per run with `STAI_LANG=en` if the user wants English PR
  text for an English-speaking team.
- **`--strict` vs review config.** `review.strict` / `pre_push.strict` in the
  config make the block behavior permanent; the `--strict` flag enables the
  same blocking for a single run without changing config.
- **Strict blocking is advisory for agents.** Never `git commit` or `git push`
  for the user because stai approved it — the user still decides. Present
  stai's report and the high-severity findings, apply fixes with confirmation.

## Common pitfalls

- **Flag placement.** Go's `flag` parser stops at the first positional argument
  (the `<repo>` path), so pass flags **before** `<repo>` (e.g.,
  `stai review --strict <repo>`, not `stai review <repo> --strict`). Both single
  and double dashes (`-strict` / `--strict`) work.
- **Empty staged diff.** `stai gen` and `stai review` read staged changes only.
  If the user sees exit code 2, tell them to `git add` first.
- **Missing base ref for PR / review-branch.** The default base is `origin/main`.
  If the repo has no `origin/main`, create `.stai.toml` with

  ```toml
  [pre_push]
  base_ref = "main"
  ```

  (or the appropriate branch) and rerun. Do not leave temporary remotes behind.

## Adjacent commands (mention only when relevant)

- `stai mcp` — stdio JSON-RPC server exposing 4 strictly read-only tools: `review_diff`, `generate_commit_message`, `generate_pr_description`, and `explain_file` (each loads the target repo's `.stai.toml` and applies local secret redaction).
- `stai chat [-model <name>] [repo]` — interactive Bubble Tea inline TUI grounded in a git repository (requires a TTY; supports `!git ...` with dangerous-command confirmation, `/model` persistent switching, `/settings`, `/run`, `/diff`, `/show`).
- `stai why [-repo <r>] [-limit <n>] <file>:<start>[,<end>]` — code archaeology via `git log -L`, summarizing why the selected lines were introduced and evolved.
- `stai squash-msg [-base <ref>] [repo]` — summarize a branch's commit log and combined diff into one clean Conventional Commits message for rebase squash / PR squash merge.
- `stai explain -commit=<sha> -repo=<r>` — explain a single historical commit (or `-file=<f>` for a file).
- `stai apply-fixes [repo]` (`--dry-run` supported) — interactively check, preview, and apply adoptable patches from `.git/stai-review-fixes.json` (requires a TTY and explicit `a` confirmation per patch; never run non-interactively to auto-write).
- `stai mergetool --base <B> --local <L> --remote <R> --merged <M>` — interactive per-hunk text conflict resolver wired into `git mergetool` (writes `$MERGED` only after explicit key choices).
- `stai split <repo>` — suggest how to split the staged diff into logical commits.
- `stai stash-msg <repo>` — one-line stash message from the working-tree diff.
- `stai changelog [since]` — categorized changelog since a tag/ref.
- Local secret redaction (`[security] redact_secrets = true` by default) automatically scrubs secrets before LLM calls and flags added secrets as `[HIGH]` in reviews (`STAI_REDACT_SECRETS=0` disables for one run).
