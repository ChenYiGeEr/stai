# AC-1 Proof：审查产出补丁预览、JSON 与清单

切片：`stai 绑定切片 2026-12-01：审查补丁`。本组只做 AC-1。QA 对第 1 组（AC-2、AC-3、AC-4）的官方 PASS 是解锁条件，不是本文件的结论。AC-1 与整份切片都还没有官方 QA PASS。

`review.suggest_fixes = true`（默认仍为 true）时，单行 `> 建议修改:` / `> Suggested fix:` 保留。紧跟在它后面的、能解析成统一 diff 的块记在 finding 的 `patch` 上，并在 stdout 和报告文件里印在建议下方。统计行是 `可采纳 n 条`（英文是 `adoptable n`）。只有单行建议、没有合法统一 diff 的条目不算可采纳，审查因此仍退出 0。`suggest_fixes = false` 时不出现补丁预览、不统计可采纳条数、不留下清单。

清单路径是仓库内 `.git/stai-review-fixes.json`，不提交。来源字段是 `review` 或 `review-branch`。后一次有效写入覆盖前一次。本轮没有可采纳补丁时删除已有文件，避免旧清单冒充本轮结果。钩子、`review-loop-gen` 和 MCP 不写这份清单，也不调用 `apply-fixes`。MCP `review_diff` 仍走同一份 JSON，因此 finding 可以带可选 `patch`。通知可以带可采纳条数和报告路径，正文不含 diff。

## 怎么跑

```bash
go test ./internal/ai/ ./cmd/stai/ -count=1 -run 'TestParseReviewAttachesUnifiedDiff|TestFixture_review_'
```

本环境用 Go 1.26.11 跑过 `go test ./internal/ai/ ./internal/applyfixes/ ./internal/i18n/ ./internal/config/ ./internal/mergetool/ ./cmd/stai/`，结果为通过。模块声明仍是 Go 1.23。

## `review-patch-preview`

模型回复里一条只有 `ONLY-ONE-LINE`，另一条在 `ADOPT-ME` 下面带 `diff --git`。stdout 与 `.git/stai-review.md` 都在 `ADOPT-ME` 下方给出补丁预览，并有 `可采纳 1 条`。`ONLY-ONE-LINE` 没有预览。通知含 `可采纳 1 条` 和报告路径，不含 `diff --git` 或 `+after`。`STAI_LANG=en` 时预览标题是 `Patch preview:`，统计是 `adoptable 1`。

## `review-patch-json`

`stai review -format json` 与 `stai review-branch -format json` 的顶层都有 `complete: true`，没有 `error`。每条 finding 都有 `severity`、`location`、`message`、`suggested_fix`。带统一 diff 的那条有 `patch`，只有单行建议的那条省略 `patch`。

## `review-fixes-manifest`

`stai review` 写出 `.git/stai-review-fixes.json`：`version` 为 1，`source` 为 `review`，`files` 含 `keep.txt`，唯一条目的 `patch` 含 `+after`，`suggested_fix` 为 `ADOPT-ME`。随后 `stai review-branch` 覆盖同一路径，`source` 变为 `review-branch`，条目换成 `+branch-after`。再跑一轮只有单行建议的 `stai review` 后，该文件不存在。

## `review-suggest-fixes-off`

`.stai.toml` 里 `suggest_fixes = false`。回复只有 `> 建议修改: OFF-STILL-SUGGESTS`。stdout 有这行建议，没有补丁预览、没有可采纳统计、没有 `diff --git`。事先放好的旧清单被删掉。审查退出 0。

## 这一提交没做

- 不把 AC-1 或整份切片标成官方 QA PASS。
- 不改 AC-2/AC-3/AC-4 的按键写入行为。
- 不改钩子退出码，不增加 MCP 工具，不打开 Terminal。
- 不改 `docs/design.md`、`SECURITY.md`、README，不改 mergetool。
- 不实现 `--all`、`--yes`、`split --apply`、`auto_apply`。
