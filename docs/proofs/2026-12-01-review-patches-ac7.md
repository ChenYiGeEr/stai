# AC-7 Proof：文档

切片：`stai 绑定切片 2026-12-01：审查补丁`。本文件只记录 AC-7 的文档 blob。这不是 AC-7 或整份切片的官方 QA PASS。

`docs/design.md` 顶部是 2026-12-01 审查补丁切片（日期、范围内、范围外）。后续顺序是 `split --apply`、三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`）、`auto_apply`、非文本冲突处理。2026-11-12 mergetool 切片正文仍在其下，未改写，冲突合并协助也没有退回「暂缓」。

`SECURITY.md` 写明 `apply-fixes` 已实现，且只有用户在 `stai apply-fixes` 里对某一条按 `a` 之后才写入该条。`auto_apply` 仍默认关且本切片不实现。`split --apply` 仍留待后续切片。钩子仍不得自动改文件，也不得调用 `apply-fixes`。

`README.md` 与 `README.en.md` 补充了 `stai apply-fixes` 的用法和按键 `a` `s` `p` `q`，并写明没有 TTY 时不静默写入，本切片不注册新的 SourceTree 动作。

blob SHA（`git hash-object`，与提交进本 PR 的 blob 相同）：

| 文件 | blob SHA |
| --- | --- |
| `docs/design.md` | `690d01e427ee94e7bb4d796f7da1ee49a6b756aa` |
| `SECURITY.md` | `24495c74ad2b3e70df4aa520555a43f338d10b56` |
| `README.md` | `55393ca4859d6669d815b7643992fc2a0f1c7f8d` |
| `README.en.md` | `c40ca516c518f0f96e1fed13b5275f415b5c9066` |
