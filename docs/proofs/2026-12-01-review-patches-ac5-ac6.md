# AC-5 / AC-6 Proof：钩子不应用，无 TTY 不写，JSON/MCP 不暴露写入

切片：`stai 绑定切片 2026-12-01：审查补丁`。本文件只记录 AC-5 和 AC-6 的实现证明。第 1 组和 AC-1 的官方 PASS 是别处的解锁，不是这份记录的结论。AC-5、AC-6 和整份切片没有官方 QA PASS。

## 怎么跑

```bash
go test ./cmd/stai/ ./internal/applyfixes/ ./internal/ai/ ./internal/i18n/ -count=1
```

本环境用 Go 1.26.11 跑过上述包，以及 `internal/config` 和 `internal/mergetool`，结果为通过。模块声明仍是 Go 1.23。

## AC-5 `hook-never-apply-fixes`

`cmd/stai/testdata/hook-never-apply-fixes/sequence.txt` 列出 16 次调用：`pre-commit` 与 `pre-push`，`suggest_fixes` 开或关，`strict` 开或关，回复为 high、medium 或 AI 故障。

每次调用之后，`keep.txt` 与 `staged.txt` 的工作区字节、index 文件字节都与调用前相同，没有 `APPLIED-BY-HOOK`，也没有 `.git/stai-review-fixes.json`。`apply-fixes` 入口计数不变。`strict` 关闭时不请求模型，退出 0。`strict` 打开时只有 high 退出 1；medium 退出 0。模型返回 500 时退出 0，stderr 含 `as-is`。配置里的 `auto_apply = true` 不改变这些结果。

## AC-5 `apply-fixes-no-tty`

清单里有一条可应用补丁，按键是 `a`。stdin 不是 TTY。退出码 1，stdout 说明不是终端。工作区和 index 字节不变，没有 `APPLIED-NOT-TTY`。替身 Terminal 启动函数没有被调用。`--dry-run` 在同样无 TTY 时也退出 1，不写 index。

## AC-5 `apply-fixes-missing-manifest`

模拟有 TTY，避免先被无 TTY 拦下。三种情况都退出 1，且 `keep.txt` 与 index 不变：

| 情况 | 说明 |
| --- | --- |
| 没有清单文件 | 找不到 `.git/stai-review-fixes.json` |
| `entries` 为空 | 没有可采纳补丁 |
| `patch` 只是一句话 | 没有可采纳补丁 |

## AC-6 `review-json-compat`

`stai review -format json` 的正文含 `patch`。只用 `complete`、`error`、`severity`、`location`、`message`、`suggested_fix` 的旧结构仍能解析。两条 finding 的旧字段都在，包括 `ONLY-ONE-LINE` 和 `ADOPT-ME`。

## AC-6 `mcp-tools-no-write`

`tools/list` 只有 `review_diff`。名称和描述里没有 `apply-fixes`、`split --apply`、`mergetool`。`tools/call` `review_diff` 审查临时仓库后，`keep.txt` 与 index 不变，也不写 `.git/stai-review-fixes.json`。返回文本用上面的旧 JSON 结构仍能解析。

## 没做

- 不改钩子「只有 high 才非零退出、AI 故障放行」的规则。
- 不为 apply-fixes 打开 Terminal。
- 不改 `docs/design.md`、`SECURITY.md`、README，不改 mergetool。
- 不实现 `--all`、`--yes`、`auto_apply`、`split --apply`。
