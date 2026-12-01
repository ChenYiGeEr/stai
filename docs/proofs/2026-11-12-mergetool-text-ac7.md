# AC-7 文档实现（不是官方 QA PASS）

这是 2026-11-12 文本冲突 mergetool 切片的 AC-7 文档实现。QA bot 报告第 3 组 AC-5 在 `a8278411cb7ee645a5ae09ef614ce6fb5907a034` 上官方 PASS，按切片解锁顺序写这两份文档。本文不宣布 AC-5、第 3 组或 AC-7 的官方 QA 通过。

| 文件 | blob SHA |
| --- | --- |
| `docs/design.md` | `891445d53f7c0c7fc8ebfb1005152808cf533e51` |
| `SECURITY.md` | `166af5821790739d84966e8845f8a0e3b6c95ddc` |

`docs/design.md` 顶部是该切片（日期 2026-11-12，范围内 / 范围外，以及已批准的后续顺序：审查补丁、`split --apply`、三个 MCP 只读工具、`auto_apply`、非文本冲突处理）。交付顺序不再把冲突合并协助标为暂缓。`SECURITY.md` 不再有不限定范围的「不做自动化代码修复，模型建议始终需要人工审阅」；改为模型建议不得自动写入，只有用户明确选择后才写入，本切片仅在 `a` / `o` / `t` / `e`（或编辑器保存）之后写 `$MERGED`，`auto_apply` 默认关闭且本切片不实现，`apply-fixes` 与 `split --apply` 留待后续切片并仍须用户明确选择。没有改 `.go` 文件，也没有改 mergetool 行为。
