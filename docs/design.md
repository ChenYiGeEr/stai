# stai 设计说明

本文记录 stai 的定位、接入方式与关键决策。使用方法见仓库根目录的 [README.md](../README.md)。已批准切片放在本文顶部；下文原有设计说明保持不变，只更新交付顺序里已被本切片取代的那一行。

## 绑定切片 2026-12-22：review agent 工具调用（第一阶段）

- 产品：stai（`stai review` / `stai review-branch` / `stai review -rev` 与 MCP `review_diff` 的多轮只读工具审查）
- 日期：2026-12-22（亚洲/上海）
- 状态：已于 2026-12-22 由所有者确认切片，实现完成。
- 替代：无。本切片不替代、不修改既有 SourceTree、mergetool、审查补丁、chat TUI 切片。中途加范围必须再出一份注明日期的新切片。
- 背景：stai 的 review 自 2026-10-09 起借鉴 alibaba/open-code-review 的分组、智能分块、精确优先于召回与压缩语言清单；当时对照版本约为 v1.12.13。当前上游为 v1.14.17。本切片只吸收其中适合 stai 的 review agent 能力，不把 `ocr` CLI 变成运行依赖，也不在本阶段同步亲和分组、plan、结果过滤、重定位、`--analysis`、SARIF 或 `ocr scan`。

在支持 OpenAI 兼容 `tools` / `tool_calls` 的模型上，交互式审查与符合条件的 MCP 审查默认进入多轮只读工具循环，使模型在给出非局部结论前可以读取选定快照中的文件、查看本次 diff 片段、按路径查找并检索代码。最终 findings 仍走 stai 现有 JSON / 文本契约。钩子严格模式保持单轮审查。provider 明确拒绝 tools 时回退到现在的单轮 diff 审查。AI 故障不阻断提交或推送。工具全部只读，不写工作区、暂存区或补丁清单。

### 成功标准

配置了支持 tool calling 的模型（例如当前可用的 Kimi OpenAI 兼容接口）时，`stai review` 能在审查过程中调用只读工具，并继续输出既有严重度报告。`review.agent = false`、provider 不支持 tools、MCP 调用方自带 `diff` 文本、或严格模式钩子运行时，行为回到本切片之前的单轮审查。现有命令、退出码、finding 字段、MCP 只读、`apply-fixes` 与 SourceTree 动作参数保持不变。

### 范围内

- **引擎边界**：在 stai 现有 Go review 引擎内实现 agent 循环与工具执行。`internal/*` 继续只使用标准库。不调用、不捆绑、不要求安装 `ocr`。
- **默认开启与关闭**：新增 `[review] agent`，默认 `true`。`agent = false` 时走现在的单轮审查。新增 `[review] max_tool_rounds`，默认 `16`。
- **启用入口**：`stai review`、`stai review-branch`、`stai review -rev` 默认走 agent。MCP `review_diff` 仅在未传入自定义 `diff`、且由工具自己从目标仓库取出 staged diff 或 `base_ref` 分支 diff 时走 agent。
- **回退**：第一次带 `tools` 的请求若被 provider 明确拒绝 tools / `tool_calls`，整次 review 回退到现在的单轮审查，并写一条日志。不做单独的能力探测请求。其他 provider 错误仍按现有失败路径处理。
- **钩子**：`pre-commit` / `pre-push` 严格模式继续使用现在的单轮审查。钩子总超时仍为 `hook.timeout_seconds`。AI 或解析失败不阻断提交或推送。钩子不调用工具写文件，也不调用 `apply-fixes`。
- **工具集**：只实现四个只读工具：`file_read`、`file_read_diff`、`file_find`、`code_search`。不引入写文件、任意命令执行、OCR 的 `code_comment` / `task_done` 提交协议，也不新增 MCP 工具。
- **快照**：
  - 暂存审查读取 **index**，不读取可能含未暂存改动的工作区；index 中不存在的路径视为读取失败。
  - `stai review-branch` 与 MCP `base_ref` 分支审查读取 **HEAD**。
  - `stai review -rev`：单提交读取该提交的树，区间读取区间终点的树。读不到对应对象时该次工具调用失败，不改去读工作区。
- **MCP 自定义 diff**：调用方传入 `diff` 文本时，即使同时提供 `repo_dir`，也回退单轮审查。
- **可读范围**：在已选定快照上，工具可访问该快照中的任意仓库内文件，不限于本次 diff 或当前审查组。越权路径一律拒绝。
- **`file_read`**：读取选定快照中的整个 UTF-8 普通文件，允许可选 `start_line` / `end_line`。超过 2 MiB 直接失败，不做静默截断。
- **`file_read_diff`**：只返回当前这次审查 diff 里该路径的 unified diff 片段。该路径不在本次 diff 中则返回明确错误，不改去读整文件。
- **`file_find`**：按仓库内 slash 路径做 glob 匹配，最多返回 50 条路径；超出则截断并注明。只返回路径列表。不跟随越界符号链接。
- **`code_search`**：在选定快照上执行只读 `git grep`，查询串按 `git grep` 默认模式解释，最多返回 50 条 `路径:行号:文本`。空查询失败。不经过 shell，不执行任意命令。
- **安全**：四个工具一律只读、限制在仓库根内、拒绝越界符号链接、只接受普通 UTF-8 文本。工具结果按不可信数据回灌，并做密钥脱敏。单次工具结果写入下一轮上下文前封顶 32 KiB，超长截断并注明。
- **失败与多调用**：单次工具失败（路径不存在、越权、超限、非 UTF-8）把错误信息作为该次 tool result 回给模型，审查继续。同一轮多个 `tool_calls` 按模型给出的顺序全部执行后再进入下一轮。只有 provider 失败、超时或整组无法收束时，才按现有 review 失败路径处理。
- **预算与并发**：每组超时仍等于 `provider.timeout_seconds`，按组独立计时。工具轮数触顶后，要求模型基于已收集上下文给出最终 findings，不把整次 review 仅因触顶判失败。并发继续使用 `review.concurrency`（默认 4），每组各自跑自己的多轮循环。
- **缓存与续审**：缓存键纳入 agent 开关与工具协议版本。完整成功的 agent 审查结果仍可缓存。`--no-cache` / `STAI_NO_CACHE=1` 仍强制重审。`-resume` 仍按组续审；某一组完整结束后才记入 session；组内多轮中断后该组整组重跑。
- **提示词**：第一阶段只更新审查提示词，明确允许并要求在非局部结论前使用上述工具。现有压缩版语言清单保持不动，不把 OCR 完整 `rule_docs` 灌进提示词。发往模型的仓库文本继续使用 `<untrusted_*>` 定界。
- **契约**：`stai review` / `review-branch` 的命令与退出码、finding 的 `severity` / `location` / `message` / `suggested_fix` / `patch`、JSON 输出字段、通知与报告路径、SourceTree 动作参数均保持不变。可新增配置键，但不改这些既有契约。
- **文档与验证**：实现时同步更新 `README.md`、`README.en.md`、`SECURITY.md` 与配置说明。完成后执行 `gofmt -l cmd internal`、`go vet ./...`、`go test -race -count=1 ./...`。

### 范围外

- 把 `ocr` 作为 `stai review` 的运行时后端，或要求用户安装 open-code-review。
- OCR 亲和分组、LLM 语义分组、plan 阶段、LLM 结果过滤、重定位 / 反思模块、`--analysis`、SARIF、`ocr scan`。
- 改动现有 `review.bundle` / `review.group_max_lines` 分组算法。
- 给 `stai chat` 增加读文件、搜代码或多轮工具。
- 让 `pre-commit` / `pre-push` 走 agent。
- 新增 MCP 工具，或让任何 MCP 工具变为可写。
- 工具写工作区、改暂存区、执行任意 shell、跟随越界符号链接。
- 本阶段替换或扩写现有压缩语言清单为 OCR 完整规则库。
- `split --apply`、`auto_apply`、非文本冲突处理。
- 修改 mergetool、`apply-fixes`、SourceTree 动作矩阵或生成类命令的剪贴板 / 通知主路径。

### 验收标准

AC-1 默认 agent 与关闭开关  
Proof: 单测证明 `review.agent` 默认 `true`，`agent = false` 时请求不携带 tools，审查仍返回既有 findings 契约。  
QA: pass if 默认配置走工具循环；关闭后行为与本切片前的单轮审查一致。

AC-2 工具与快照  
Proof: 单测覆盖 index / `HEAD` / 指定 rev 三种快照；暂存审查读不到未暂存工作区内容；`review-branch` 读不到脏工作区内容；`-rev` 不回退到工作区。  
QA: pass if 三种入口读到的是约定快照，而不是当前工作区的漂移内容。

AC-3 四个只读工具  
Proof: 单测覆盖 `file_read`（含行号范围与 2 MiB 上限）、`file_read_diff`（仅本次 diff 路径）、`file_find`（glob，最多 50 条）、`code_search`（`git grep`，最多 50 条，空查询失败）。  
QA: pass if 四工具语义符合范围内条款，且实现不经过 shell。

AC-4 安全红线  
Proof: 单测覆盖仓库外路径、越界符号链接、非 UTF-8、非普通文件、结果脱敏与 32 KiB 回灌截断。  
QA: pass if 越权读取失败，秘密不回灌给模型，超长结果被截断并注明。

AC-5 回退与钩子  
Proof: 单测覆盖 provider 拒绝 tools 时回退单轮并记日志；`pre-commit` / `pre-push` 严格模式仍走单轮；AI 失败不阻断。  
QA: pass if 钩子路径不发起 tool calling，失败放行策略未改。

AC-6 MCP  
Proof: 单测覆盖 MCP 自取 staged / `base_ref` diff 时可走 agent；调用方传入自定义 `diff`（无论是否带 `repo_dir`）时回退单轮；四个 MCP 工具仍只读。  
QA: pass if 自定义 diff 不触发仓库检索，MCP 零写入不变量保持。

AC-7 缓存、续审与预算  
Proof: 单测覆盖缓存键包含 agent 标志；`-resume` 只承认已完成组；`max_tool_rounds` 触顶后仍产出最终 findings；每组超时仍独立。  
QA: pass if 旧缓存不会在 agent 开关变化后被误用，半组 tool trace 不可恢复。

AC-8 契约与文档  
Proof: 现有 review JSON / 文本解析测试继续通过；`README.md`、`README.en.md`、`SECURITY.md` 写明 agent 开关、工具边界与钩子仍单轮。  
QA: pass if 既有 finding 字段与退出码未改，中英文文档与安全说明已同步。

AC-9 工程验证  
Proof: `gofmt -l cmd internal` 无输出，`go vet ./...` 通过，`go test -race -count=1 ./...` 通过。  
QA: pass if 上述三条命令全部成功。

### 后续切片（本切片不开始）

亲和分组、LLM 语义分组、plan、结果过滤、重定位、`--analysis`、SARIF、`ocr scan`、完整语言规则库、`stai chat` 工具化。既有规划中的 `split --apply` → `auto_apply` → 非文本冲突处理仍留在本切片之后，顺序另定。

## 绑定切片 2026-12-05-B：交互式仓库对话 TUI（`stai chat`）与 Bubble Tea 升级

- 产品：stai（默认命令 `stai` / `stai chat` 全屏 TUI、Charm Bubble Tea 引导向导、`--help` 富文本升级）
- 日期：2026-12-05（亚洲/上海）
- 状态：已完成交付。

### 关键架构决策

- **依赖边界**：在 `cmd/stai` 层引入纯 Go、零 CGO 的 Charm TUI 生态（`bubbletea`、`bubbles`、`lipgloss`），保持单静态二进制跨 macOS / Linux / Windows；所有 `internal/*` 核心业务包继续保持**零第三方依赖**。
- **全屏对话与交互（`cmd/stai/chat_*.go`）**：无参 `stai` 默认进入全屏 `AltScreen` 仓库对话（带 3D 渐变 Banner、通栏三色上下分割线、消息头时间戳/耗时/token 元数据与轻量纯 Go Markdown 渲染）；常驻鼠标滚轮并内置支持中文双宽字符与 ANSI 色彩的视口左键拖选自动复制（配 `/copy` 剪贴板指令）；输入 `/` 弹出按跨会话使用频率排序的指令面板，输入 `/run ` 弹出带编号的建议命令选择器。
- **模型、思考强度与配置热改**：`/model [name] [effort]` 支持两步联动与 `/effort` 独立调节（透传 OpenAI `reasoning_effort`，`off` 省略字段），持久化在 `~/.config/stai/chat-state.json`（`0600`）；`/settings` 保留注释与行尾注释并校验后原子写回 `~/.config/stai/config.toml`（`0600`），全部 18 项附双语用途说明。
- **安全 `!git` 执行**：直接解析 argv 不经 `sh -c`，阻断 shell 串联/重定向符；对高危 git 子命令以及 `-c`/`--config-env`/`-C`/`--git-dir`/`--work-tree` 全局覆盖强制 `[y/N]` 二次确认；交互子命令通过 `tea.ExecProcess` 移交 TTY；512 KiB 捕获上限 + 脱敏截断回灌。
- **引导向导与 `--help`**：`stai install` / `stai config` 在 TTY 下升级为 Bubble Tea 分步向导（非 TTY 回退行式向导）；`stai --help` 升级为带 3D Banner、快速开始与分组对齐的富文本输出（写向 `stdout`）。

## 绑定切片 2026-12-05：安全脱敏、历史分析与只读 MCP 工具集

- 产品：stai（本地密钥脱敏、PR 模板自动填充、历史提交分析、代码考古、`squash-msg` 与 4 个只读 MCP 工具）
- 日期：2026-12-05（亚洲/上海）
- 状态：已完成交付。

### 已交付范围

- **本地密钥扫描与脱敏（`internal/redact`）**：发往 LLM 前默认脱敏硬编码密钥/私钥（`[security] redact_secrets = true`，支持 `allow_patterns` 与 `STAI_REDACT_SECRETS`），并在 review 新增行命中时产出确定性 `[HIGH]` 告警；发往模型的仓库文本统一使用 `<untrusted_*>` 定界符与防 Prompt Injection 系统提示词隔离。
- **PR 模板自动发现（`internal/git/template.go`）**：`stai pr` 自动查找并按仓库 PR 模板填充（支持 `[pr] template_path` 与仓库符号链接边界校验）；`stai gen` 坚持严格 Conventional Commits 模板，避免受不规范历史提交影响。
- **历史提交审查/解释与 SourceTree `$SHA` 菜单**：`stai review -rev <sha|range>`（兼容根提交、不写补丁清单）、`stai explain -commit <sha>`，并在 SourceTree 自定义操作中新增对应两条 `$SHA` 日志右键菜单（总计 11 项）。
- **代码考古与合入前整理**：新增 `stai why <file>:<start>[,<end>]`（`git log -L` 演进总结）与 `stai squash-msg [-base <ref>]`（汇总分支提交与总 diff 生成单条 squash 提交信息）。
- **四个只读 MCP 工具（`stai mcp`）**：在 `review_diff` 外新增 `generate_commit_message`、`generate_pr_description`、`explain_file`，严格保持零写入工具不变量。

## 绑定切片 2026-12-01：审查补丁

- 产品：stai（CLI 审查报告与 `stai apply-fixes`）
- 日期：2026-12-01（亚洲/上海）
- 状态：已于 2026-12-01 17:22（Asia/Shanghai）由所有者批准。
- 替代：无。本切片不替代、不修改「绑定切片 2026-11-12：文本冲突 mergetool」，也不替代 SourceTree 交互线各切片。中途加范围必须再出一份注明日期的新切片。

用户跑完 `stai review` 或 `stai review-branch` 后，能在报告里预览可采纳的统一 diff；随后在有 TTY 的终端里运行 `stai apply-fixes`，对每一条先检查再预览，只有按 `a` 之后才写入该条。来自 `stai review` 的补丁同时 `git add` 受影响路径；来自 `stai review-branch` 的补丁只改工作区。跳过、退出、dry-run、检查失败或不在 TTY 时，不写入对应改动。钩子只建议，绝不应用补丁。AI 故障不阻断提交或推送。生成类结果仍走剪贴板加通知。不改 mergetool 行为。

### 范围内

- 审查仍只报告：`stai review`、`stai review-branch` 以及 `pre-commit` / `pre-push` 钩子的现有报告、通知、严格模式（仅阻断 high）与 AI 故障放行保持不变。钩子永远不调用 `apply-fixes`，也绝不把补丁写入工作区或暂存区。
- `review.suggest_fixes = true`（默认仍为 true）时，保留单行 `> 建议修改:` / `> Suggested fix:`（JSON 字段 `suggested_fix`）。能解析为统一 diff 的条目标为可采纳，在 stdout 与报告文件中于建议下方展示补丁预览，并统计「可采纳 n 条」。只有单行思路、没有合法统一 diff 的条目不可自动采纳；审查不因此失败。
- `review.suggest_fixes = false` 时，不出现补丁块，不写补丁清单。
- `stai review -format json`、`stai review-branch -format json` 与现有 MCP `review_diff` 的 finding 可带可选 `patch`。`complete`、`error`、`severity`、`location`、`message`、`suggested_fix` 保持兼容。
- `suggest_fixes` 打开且本轮至少有一条可采纳补丁时，把清单写入仓库内 `.git/stai-review-fixes.json`（不提交）。清单记录来源 `review` 或 `review-branch`、可采纳补丁及其 `patch`，以及 `apply-fixes` 按来源决定是否 `git add` 所需的信息。两次命令写同一路径，后一次有效写入覆盖前一次。没有可采纳补丁时不写该文件，已有旧文件不得冒充本轮结果。
- `stai apply-fixes [repo]`（`repo` 可省略）：只处理可采纳条目。每条先 `git apply --check`，通过后预览并询问。按键：`a` 采纳（`review` 来源同时 `git add` 受影响路径；`review-branch` 来源只改工作区）；`s` 跳过；`p` 再看预览，不写文件；`q` 结束，已采纳的保留。文案跟随 `[global] lang` / `STAI_LANG`（`zh-CN` 或 `en`）。
- `stai apply-fixes --dry-run` 只预览和 check，不写工作区，不 `git add`。
- 上下文不匹配、check 失败、路径在仓库外，或不在本次审查 diff 中：该条不写入，打印原因，继续下一条，不留半应用文件。
- 找不到清单、清单不可用，或没有可采纳补丁可开始处理：退出 1 并说明，不改仓库。有可处理条目时跳过全部或中途 `q`：退出 0。
- 无 TTY 时不打开 Terminal，不静默写入，打印原因，退出 1。
- 采纳结束后可用一句话提示再跑 `stai review`，不得自动复审。
- 通知只给严重度摘要，可附可采纳条数和报告路径；通知正文不得包含补丁 diff。超过 `review.notify_max_findings` 时仍只给摘要和报告路径。
- 生成类结果仍走剪贴板加通知。钩子只建议，绝不自动改文件或拆分提交。AI 故障不阻断提交或推送。`auto_apply` 默认关且本切片不实现；配置里若出现该键，必须忽略。

### 范围外

- `stai split --apply`、三个 MCP 只读新工具（`generate_commit_message`、`generate_pr_description`、`explain_file`）、`auto_apply`、非文本冲突处理。
- 为 `apply-fixes` 做无 TTY 打开 Terminal；新增 SourceTree 自定义操作；改 `actions.plist` 或全局 gitconfig。
- 把 mergetool、`apply-fixes`、`split --apply` 暴露给 MCP；改现有 MCP `review_diff` 以外的工具集。
- `apply-fixes --all` / `--yes`，或任何一次确认后批量自动写入。钩子或审查命令在未经 `stai apply-fixes` 且未经按 `a` 时改文件。
- amend、rebase、push；钩子调用写入命令。用本切片改生成类命令的剪贴板或通知主路径。改 mergetool 行为。

### 后续切片（已批准顺序）

`split --apply`，三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`），`auto_apply`，非文本冲突处理。

本切片不开始上列各项。冲突合并协助已由 2026-11-12 文本冲突 mergetool 切片交付，不退回「暂缓」。

## 绑定切片 2026-11-12：文本冲突 mergetool

- 产品：stai（CLI + Git mergetool + SourceTree 经 git mergetool）
- 日期：2026-11-12（亚洲/上海）
- 状态：已于 2026-11-14 10:02（Asia/Shanghai）由所有者批准。
- 替代：无（本产品第一份绑定切片）。中途加范围必须再出一份注明日期的新切片，禁止用聊天改范围。

在文本合并冲突上，用户通过 `git mergetool`（工具名为 `stai`）或 SourceTree 触发的 mergetool，逐冲突块看到解释、推荐和预览；按键做出选择后，全部解决则写入 `$MERGED` 且进程退出 0，跳过或中途退出则保留冲突标记且退出 1。SourceTree 无 TTY 时打开 Terminal，不在后台静默写入。AI 故障时仍可用 ours / theirs / 外部编辑器，绝不擅自填入猜测。

### 范围内

- 只处理文本冲突（`$MERGED` 中带标准冲突标记的文本文件；三路输入为 `--base` / `--local` / `--remote` / `--merged`）。一次调用只处理一个文件。
- `stai install` 注册 `mergetool.stai`：`cmd` 把 `$BASE` `$LOCAL` `$REMOTE` `$MERGED` 传到 `stai mergetool --base --local --remote --merged`；`mergetool.stai.trustExitCode=true`。`merge.tool` 未设置或已是 `stai` 时设为 `stai`。已被其他工具占用时先询问，只有用户明确同意才改；拒绝或非交互不覆盖 `merge.tool`，但仍注册 `mergetool.stai`。
- 无 TTY（含 SourceTree 调用）时打开 Terminal，在该会话里跑同一套交互，把退出码 0 或 1 回传给 `git mergetool`。禁止在后台、无按键时写入 `$MERGED`。本切片只要求 macOS Terminal.app；其他系统若无法打开终端：不静默写入，打印原因，退出 1。
- 逐冲突块展示解释、推荐和预览。按键：`a` 采纳当前块推荐（无推荐时不可用，改用 `o` / `t` / `e`）；`o` 保留 ours（`--local`）；`t` 保留 theirs（`--remote`）；`p` 在同一会话预览，不写文件；`e` 打开 `$GIT_EDITOR`，否则 `$VISUAL`，否则 `$EDITOR`，返回后重扫 `$MERGED`；`s` 跳过当前块；`q` 结束本文件。
- 全部冲突块解决后写入 `$MERGED`，无冲突标记，退出 0。跳过、`q` 或用户中断：保留冲突标记，退出 1，不得把推荐解法写进被跳过或未处理的块。启动时若已无冲突标记：不改写 `$MERGED`，退出 0。
- AI 失败时仍提供 `o` / `t` / `e` / `s` / `q`，绝不把模型猜测写入 `$MERGED`。界面文案跟随 `[global] lang` / `STAI_LANG`（`zh-CN` 或 `en`）。
- `stai uninstall` 删除 `mergetool.stai.cmd` 与 `mergetool.stai.trustExitCode`。若 stai 曾把 `merge.tool` 设为 `stai`，恢复安装前的值；原本没有则取消该设置。若 `merge.tool` 是其他工具，不得改动。
- 生成仍走剪贴板加通知。钩子只建议，绝不自动改文件或拆分提交。AI 故障不阻断提交或推送。本切片不把 mergetool 接到任何钩子上。

### 范围外

- `auto_apply`：默认关，本切片不实现；若配置里出现该键，必须忽略。
- 二进制、删除、重命名、子模块，以及其他非文本内容冲突：本切片不提供解决流程（见拒绝行为）。
- `stai apply-fixes`、审查补丁 JSON、`stai split --apply`，以及三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`）。政策已批准「用户明确选择后写入」，实现留待后续切片。
- 为 `apply-fixes` / `split --apply` 做无 TTY 打开 Terminal。amend、rebase、push；钩子调用写入命令。把 mergetool、apply-fixes、split --apply 暴露给 MCP。扩到非 macOS 的「打开终端」实现（无 TTY 时的安全退出除外）。用本切片改生成类命令的剪贴板或通知行为。

### 后续切片（已批准顺序）

审查补丁，`split --apply`，三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`），`auto_apply`，非文本冲突处理。

第 1–3 组交付之后才写本文。不得开始上列后续切片。

## 已落地的 SourceTree 交互切片（2026-11-13 / 2026-11-14 / 2026-12-03）

下列切片正文保持批准时的原文，放在后批准的 2026-12-01 审查补丁与 2026-11-12 mergetool 之下。后两份切片已经交付，不以这里「不得开始 mergetool」覆盖它们。

2026-12-03 修订切片已于 2026-12-03 由所有者批准并完成 AC-4、AC-5、AC-6、AC-7 全部收尾：核对版本更新至 SourceTree 4.2.21（macOS，build 326），上下文矩阵与底层类型改为与 SourceTree 4.2.21 原生实现字节级一致（全 `NSNumber BOOL`），Show Full Output 静态开关矩阵落地，`doctor` 增加矩阵字段核对与安装范围提示。

# stai 绑定切片 2026-12-03：SourceTree 4.2.21 上下文矩阵与 AC-4～AC-7 收尾

- 产品：stai（CLI + SourceTree 4.2.21 macOS 自定义操作与 Git 钩子）
- 日期：2026-12-03（亚洲/上海）
- 状态：已于 2026-12-03 由所有者批准并交付。
- 与既有切片的关系：本切片是对 2026-11-13 / 2026-11-14 SourceTree 交互切片的最终修订，保留历史上已通过的 AC-1/2/3/8/9 与正文不改写，仅按本机 SourceTree 4.2.21（build 326，`/Applications/Sourcetree.app`）核实到的三项新证据修订核对版本与 AC-4 矩阵，并收尾 AC-4/5/6/7：
  1. 本机 SourceTree 已升级至 **4.2.21（build 326）**；
  2. 核实 `STPreferencesWindowController`（`0x100087d1c`、`0x100088c84`–`0x100088cdc`）与弹窗 UI：偏好设置中不存在「文件 / 日志 / 仓库」复选框，SourceTree 通过正则 `\s*\$REPO\s*`、`\s*\$FILE\s*`、`\s*\$SHA\s*` 从 `params` 自动推导 `repoAction`、`fileAction`、`logAction`，且连同 `separateWindow`、`showFullOutput` 全部使用 `[NSNumber numberWithBool:]`（`CFBoolean`）写入 `actions.plist`；
  3. 核实 `validateMenuItem:`（`0x1000b940c`–`0x1000b9560`）与各 `rebuildCustomActionsMenu`：只要 `fileAction = true`，未选中文件时顶部菜单与快捷键（如 ⌥G / ⌥R）会被置灰禁用，且该动作不会出现在工作副本/历史的仓库级菜单；只要 `logAction = true`，在文件状态视图直接置灰。
- 批准后的 4.2.21 原生矩阵（全部开关字段均为 `NSNumber BOOL`，参数字符串不变，不接 `$SHA`，全部 `separateWindow = false`，不新增默认快捷键）：

  | 操作 | 参数（不变） | `fileAction` | `logAction` | `repoAction` | `separateWindow` | `showFullOutput` |
  | --- | --- | --- | --- | --- | --- | --- |
  | 审查改动 | `review -no-color $REPO` | `false` | `false` | `true` | `false` | `true` |
  | 生成提交信息 | `gen $REPO` | `false` | `false` | `true` | `false` | `false` |
  | PR 描述 | `pr $REPO` | `false` | `false` | `true` | `false` | `true` |
  | PR 标题 | `pr-title $REPO` | `false` | `false` | `true` | `false` | `false` |
  | 审查分支 | `review-branch -no-color $REPO` | `false` | `false` | `true` | `false` | `true` |
  | stash 信息 | `stash-msg $REPO` | `false` | `false` | `true` | `false` | `false` |
  | 解释选中文件 | `explain -file=$FILE -repo=$REPO` | `true` | `false` | `true` | `false` | `true` |
  | 拆分建议 | `split -repo=$REPO` | `false` | `false` | `true` | `false` | `true` |
  | changelog | `changelog -repo=$REPO` | `false` | `false` | `true` | `false` | `true` |

- 其余 AC 落地点：
  - **AC-4**：按上表写入 `NSNumber BOOL`，`explain` 文案与未选/多选报错明确写出「一次只选一个文件」；
  - **AC-5**：`pr` / `split` / `changelog` 打开 `showFullOutput`，`review` / `review-branch` / `explain` 保持开，`gen` / `pr-title` / `stash-msg` 保持关；
  - **AC-6**：`install` / `doctor` 在 4.2.21 上继续按 `pgrep -x Sourcetree` 与 `pgrep -x SourceTree` 精确检测并警告继续；
  - **AC-7**：`doctor` 核对已注册 stai 动作的上下文开关（含 BOOL 类型校验）与 `showFullOutput` / `separateWindow` 是否与矩阵一致，不一致时警告并列出动作名与字段；输出中明确写出「自定义操作是全局的（一次安装对所有仓库生效），Git 钩子需要在每个仓库各自安装」。

---

# stai 绑定切片 2026-11-14：install/doctor 进程名改为匹配 Sourcetree

Decision needed: approve this cut | reject a listed out item.

- 产品：stai（CLI + SourceTree 4.2.20 macOS 自定义操作与 Git 钩子）
- 日期：2026-11-14（亚洲/上海）
- 状态：已批准。日期：2026-11-14（亚洲/上海）。
- 与既有切片的关系：本切片是对已批准的「stai 绑定切片 2026-11-14：SourceTree 核对版本改为 4.2.20」的中途范围变更，同时修订其继承自 2026-11-13 的 AC-6 进程名检测锁。原因：机主已批准 2026-11-14 后，在本机核对 SourceTree 4.2.20（build 324，`/Applications/Sourcetree.app`）时发现，CFBundleExecutable、Unix 进程名和 System Events 进程名都是 `Sourcetree`（小写 t）；`pgrep -x SourceTree` 匹配不到，`pgrep -x Sourcetree` 可以（观察当时 PID 89391，该 PID 只作现场记录，不作验收条件）。这与 2026-11-13/2026-11-14 锁死的「只匹配进程名 `SourceTree`」不符。2026-11-14 写明若 4.2.20 进程名不同，须停止并报告，不得改检测方式、不得软通过；机主已要求另出本切片。本切片不替代 2026-11-13 或 2026-11-14 全文；这两份的范围内/范围外与 AC 仍有效，仅「进程名检测」与 AC-6 中与检测相关的条款以本切片为准。禁止用聊天修改已批准的 2026-11-13 或 2026-11-14 正文，或用聊天改本切片范围。本切片不替代、不修改、不推进「stai 绑定切片 2026-11-12：文本冲突 mergetool」。
- 活文档：仓库内 `docs/design.md`（本切片与 2026-11-13、2026-11-14 一并作为 PM 结论优先）；批准后将本切片置于该文档顶部（或所有者指定的切片路径），并保留 2026-11-13 与 2026-11-14 切片，勿改写其正文。
- 现场状态（批准前仍不得采集、不得改 plist）：已做备份 `~/Library/Application Support/SourceTree/actions.plist.bak-20261114-093258`（以及 `/Users/lim/code/GitHub/stai-qa-proofs-7d6c140/sourcetree-4220-sample/` 下的同名副本），校验和与当时原文件一致。曾打开过 SourceTree，但尚未添加临时动作、尚未采集样本。随后本机连接断开，未能确认应用已退出，也未能确认已用备份覆盖回去。上述恢复与退出状态在本切片批准前不得用改 plist 或采集的方式去核实。

## 成功标准

Decision needed: approve this cut.

`install` / `doctor` 在 SourceTree 4.2.20（macOS）仍在运行时能发出警告并继续写入：检测须能匹配已核实的进程名 `Sourcetree`，同时也精确兼容 `SourceTree`。未批准前不采集、不改机主 `actions.plist`。不得软通过。不自动改工作区或提交框，AI 故障不阻断提交或推送。

## 范围内

Decision needed: approve this in-list.

- 进程名检测改为：只按进程名做大小写敏感的精确匹配，匹配到 `Sourcetree` 或 `SourceTree` 任一即视为正在运行（例如 `pgrep -x Sourcetree` 或 `pgrep -x SourceTree`，或只匹配这两个精确进程名的同等检查）。4.2.20 已核实的进程名是 `Sourcetree`，必须能匹配到；保留对 `SourceTree` 的精确匹配，是为了在其他版本若仍使用该精确名时同样警告并继续，并不声称当前已核实任何版本仍使用 `SourceTree`。
- 若这两个精确名之一在跑：`install` 与 `doctor` 发出警告并继续写入，不拒绝安装；警告必须出现在 stdout 或 stderr；交互式 `install` 里须显眼（不得只写进日志）；退出码不因这条警告变为失败。警告须说明：正在运行的 SourceTree 可能用内存中的动作列表覆盖刚才写入的文件，请先退出再装、装完再打开。两个精确名都不在跑时，不发这条警告。Mac App Store 版与直装版只要进程名是这两个精确名之一，都要警告。
- 文档、注释与 `doctor`/`install` 相关说明中，凡把检测写成只匹配 `SourceTree` 或只写 `pgrep -x SourceTree` 作为唯一检查的，须改为上述两条精确名。用户可见警告仍可称呼产品为 SourceTree，但检测不得只查 `SourceTree`。
- 批准之后、开始任何 `actions.plist` 采集或写入之前，须先确认：没有正在运行的 `Sourcetree` 或 `SourceTree` 进程；并且当前 `~/Library/Application Support/SourceTree/actions.plist` 与备份 `actions.plist.bak-20261114-093258` 校验和一致，若不一致或无法确认，则先用该备份（若缺失则用 `stai-qa-proofs-7d6c140/sourcetree-4220-sample/` 下的同名副本）覆盖回去再继续。这是现场安全前置条件，不是新功能。
- 2026-11-14 其余锁死点不变：核对版本仍是 4.2.20（macOS，build 324）；第 1 组 AC-2/AC-3 PASS 保留；AC-8 文档版本表述、AC-4 须用 4.2.20 界面保存样本做字节级对照、矩阵与 Show Full Output 静态开关、changelog 只开日志、不接 `$SHA`、`separateWindow` 全关，均仍按 2026-11-14 执行。

## 范围外

Decision needed: reject a listed out item, or approve the out-list as written.

- 在本切片批准前采集类型样本、改机主 `actions.plist`、开始写入，或用改 plist / 采集的方式去核实应用是否已退出、备份是否已恢复。
- 用窗口标题、plist 锁文件、仅用 bundle 路径、大小写不敏感或子串匹配（例如误匹配 helper 进程）来判定 SourceTree 是否在跑。
- 把检测改回只匹配 `SourceTree`，或把「4.2.20 进程名不同」软通过。
- 在无新证据时改冻结矩阵、打开 `separateWindow`、接 `$SHA`、把 changelog 开到仓库或文件、或改 Show Full Output 的静态开关策略。
- mergetool、apply-fixes、split --apply、新 MCP 工具，以及任何对「stai 绑定切片 2026-11-12：文本冲突 mergetool」的范围改动或推进。
- 重开或重跑已 PASS 的 AC-2、AC-3，或回改 SHA `7d6c140` / PR #1 的第 1 组历史证明。
- 2026-11-13 / 2026-11-14 范围外已列明的其余项仍为范围外。

## 验收标准

Decision needed: approve these ACs and the unlock order below.

AC-9 `install` / `doctor` 按 `Sourcetree` 或 `SourceTree` 精确检测  
Proof: SHA（检测实现与被改到的文档/注释）+ fixture id `install-doctor-process-name-sourcetree`（4.2.20 运行中：实际进程名、`pgrep -x Sourcetree` 与 `pgrep -x SourceTree` 的结果、检测所用命令、完整警告原文、退出码；并证明仅用 `pgrep -x SourceTree` 会漏检）+ fixture id `install-doctor-process-name-legacy-SourceTree`（用名为 `SourceTree` 的夹具进程或同等受控进程，证明也能警告并继续；不要求安装旧版 SourceTree）+ fixture id `install-doctor-process-name-quit`（两个精确名都不在跑时不发这条警告）。  
QA: pass if 进程名为 `Sourcetree` 时 `install` 与 `doctor` 都在 stdout 或 stderr 发出警告，交互式 install 中该警告显眼，警告后仍继续写入且退出码不因此变为失败；进程名为 `SourceTree` 时同样警告并继续；两个精确名都不在跑时不发这条警告；检测只按这两个大小写敏感的精确进程名；文档不再把唯一检查写成只匹配 `SourceTree`。

AC-6 SourceTree 正在运行时警告并继续（修订检测名）  
Proof: fixture id `install-doctor-sourcetree-running`、`install-doctor-sourcetree-quit`（检测所用进程名须包含已核实的 `Sourcetree`、完整警告原文、退出码）+ screenshot（在 4.2.20 进程 `Sourcetree` 仍运行时，交互式 install 的显眼警告）。  
QA: pass if 在 4.2.20 上，进程名为 `Sourcetree` 的进程在跑时，`install` 与 `doctor` 都警告并继续写入；未在跑且无 `SourceTree` 进程时不发这条警告；检测符合本切片 AC-9；不得按「只匹配 `SourceTree`」判过。

2026-11-14 的 AC-8、AC-4、AC-5、AC-7 仍按那份切片验收，本切片不重开。AC-6 以本切片为准。AC-2、AC-3 仍不重开。

## 解锁顺序

Decision needed: approve this unlock order.

本切片批准前：不得采集、不得改机主 `actions.plist`、不得开始写入，不得打开 Cloud Agent，也不得用改 plist 或采集去核实现场恢复状态。

1. 批准之后、任何 `actions.plist` 采集或写入之前：先确认无 `Sourcetree` / `SourceTree` 进程在跑，并确认当前 plist 与备份校验和一致或已从备份恢复。
2. AC-9（进程名检测与相关文档）须在任何会写入 `actions.plist` 的 `install` 之前 PASS，以免 AC-4 写入时警告仍漏检。
3. 然后继续 2026-11-14 顺序：AC-8（文档版本表述；可与 AC-9 的文档改动一并提交，但版本表述与进程名表述都要各自可判），再 AC-4（先 4.2.20 样本后写入）→ AC-5，然后修订后的 AC-6 → AC-7。

AC-9、AC-8 与 AC-4/5/6/7 全部 PASS 之前，本切片与 2026-11-14 切片都不算完成，不得把未完成项软通过。本切片不解锁、不开始 mergetool 或任何范围外工作。若再出现与锁死点不符的新证据，停止并回到所有者出新的注明日期切片，禁止用聊天改范围。

## 交接

Decision needed: approve this handoff. Eng/QA 角色尚未命名。

- **Eng：** 切片路径为仓库外草案 `/workspace/stai-prd-cuts/2026-11-14-sourcetree-process-name.md`；批准后写入 `docs/design.md` 顶部或所有者指定的切片路径，并保留 2026-11-13 与 2026-11-14 切片正文不改写。日期 2026-11-14。按解锁顺序：先完成现场 plist 前置条件，再 AC-9，然后 AC-8 → AC-4（先样本后写入）→ AC-5 → AC-6 → AC-7。证明按各 AC 的 Proof 提交。批准前不要打开 Cloud Agent，不要采集样本，不要改机主 `actions.plist`，不要开始写入。
- **QA：** 只按本切片与仍有效的 2026-11-13、2026-11-14 条款改写验收包；AC-6 以本切片为准；禁止软通过；使用同一 Proof 表。
- 所有者：批准后，hand this cut to your Eng when ready。2026-11-12 mergetool 切片仍为草案、仍暂停，不随本切片一起交给工程，除非所有者另决并先批准那一份。

---

# stai 绑定切片 2026-11-14：SourceTree 核对版本改为 4.2.20

Decision needed: approve this cut | reject a listed out item.

- 产品：stai（CLI + SourceTree 4.2.20 macOS 自定义操作与 Git 钩子）
- 日期：2026-11-14（亚洲/上海）
- 状态：已批准。日期：2026-11-14（亚洲/上海）。
- 与既有切片的关系：本切片是对已批准的「stai 绑定切片 2026-11-13：SourceTree 现有交互（摆放、反馈、说法）」的中途范围变更。原因：机主本机 SourceTree 已更新到 4.2.20（build 324，路径 `/Applications/Sourcetree.app`，机主已确认），而 2026-11-13 切片把核对版本锁在 4.2.19。本切片不替代 2026-11-13 全文；2026-11-13 的范围内/范围外与 AC 仍有效，仅下列条款以本切片为准：（1）核对与验收版本改为 4.2.20（macOS）；（2）AC-4 类型对照样本改在 4.2.20 界面手动勾选并保存后采集；（3）文档中将行为或支持范围锁在 4.2.19 的表述改为 4.2.20。禁止用聊天修改已批准的 2026-11-13 正文，或用聊天改本切片范围。本切片不替代、不修改、不推进「stai 绑定切片 2026-11-12：文本冲突 mergetool」。
- 活文档：仓库内 `docs/design.md`（本切片与 2026-11-13 一并作为 PM 结论优先）；批准后将本切片置于该文档顶部（或所有者指定的切片路径），并保留 2026-11-13 切片，勿改写其正文。
- 既有进度（本切片的前提，不在本切片里重做第 1 组行为验收）：第 1 组 AC-1/2/3 已由 QA 在 SHA `7d6c140ab0cc7a41b197074f8768eacca4623e30`、[PR #1](https://github.com/ChenYiGeEr/stai/pull/1) 上全部 PASS；当时文档与截图按 4.2.19 表述。第 2 组（AC-4/AC-5）此前已批准开工，但停在 AC-4 解锁门槛。

## 成功标准

Decision needed: approve this cut.

在机主本机 SourceTree 4.2.20（macOS，build 324）上完成 2026-11-13 第 2、3 组验收：上下文矩阵与类型写入与 4.2.20 界面保存样本字节级一致；长文可在已有 Show Full Output 窗口读完；`install` / `doctor` 按原锁检查。产品文档将本工作的核对版本写为 4.2.20（macOS），不再写成仅限或锁定 4.2.19。第 1 组已 PASS 的行为结论保留。不自动改工作区或提交框，AI 故障不阻断提交或推送。

## 范围内

Decision needed: approve this in-list.

- 核对版本改为 SourceTree 4.2.20（macOS）。文档、注释、i18n 以及本工作相关说明中，凡把 SourceTree 行为或支持/核对范围写成「仅限 4.2.19」「限定为 4.2.19」或同等表述的，改为 4.2.20（macOS）。仍不得推广到未验证的 Windows 或未验证的其他版本。2026-11-13 写明的主路径与警告保留：⌥G → 通知 → 提交框 Cmd+V；打开提交框不跑 `prepare-commit-msg`；空框点提交先出「Empty Commit Message / 你没有填写提交说明」；CLI 钩子兜底分节另述。上述界面行为在无新证据表明 4.2.20 不同的前提下仍作为本切片的指定行为；若验收时 4.2.20 的实际文案或时序不同，停止并报告，不得软通过，也不得用聊天改切片。
- 第 1 组处理：AC-2、AC-3 的 PASS 结论保留，不因版本号变更而重跑或补审。AC-1 中除版本表述外的文案结论（不再出现「填入提交框」或 “fills in the commit box” 同类表述，主路径与警告、CLI 分节）保留，不重跑第 1 组行为验收。PR #1 / SHA `7d6c140` 上按 4.2.19 表述的文档与截图作为第 1 组历史证明保留，不必回改那次提交。第 2 组（AC-4/AC-5）与第 3 组（AC-6/AC-7）起，采集与验收一律在 4.2.20（macOS）上进行。
- AC-4 类型对照样本改为：在 SourceTree 4.2.20 偏好设置中手动勾选对应上下文并保存后，采集写入的 `actions.plist` 条目（含字段类型）。不得用 4.2.20 样本冒充 4.2.19 样本，也不得用旧的 4.2.19 样本冒充 4.2.20 样本，不得猜测类型。
- 以下锁死点在无新证据表明 4.2.20 行为不同的前提下保持不变，但仍须用 4.2.20 样本做字节级对照后再写入：2026-11-13 冻结的九条上下文矩阵；changelog 只开日志，不开仓库、也不开文件上下文；Show Full Output 为静态开关（`pr` / `split` / `changelog` 打开，`review` / `review-branch` / `explain` 保持开，`gen` / `pr-title` / `stash-msg` 保持关；不能按成功/失败切换）；不接 `$SHA`；全部动作 `separateWindow` 保持关；参数字符串不变；已有默认快捷键不变；explain 一次只选一个文件。若 4.2.20 样本显示类型或行为与预期冲突，停止并报告，不得猜、不得改矩阵、不得软通过。
- `install` / `doctor` 的进程检测、警告并继续、doctor 核对矩阵、以及「动作全局、钩子按仓库安装」那一句，仍按 2026-11-13 锁死规则执行，并在 4.2.20 上验收。本切片不因安装路径为 `/Applications/Sourcetree.app` 而改进程名检测；仍只匹配进程名 `SourceTree`。若 4.2.20 的进程名不同，停止并报告，不得改检测方式、不得软通过。

## 范围外

Decision needed: reject a listed out item, or approve the out-list as written.

- 重开或重跑已 PASS 的 AC-2、AC-3，或回改 SHA `7d6c140` / PR #1 的第 1 组历史证明。
- 用 4.2.20 样本冒充 4.2.19，或在无 4.2.20 对照样本时猜测 `repoAction` / `fileAction` / `logAction` 类型并写入。
- 在本切片批准前采集类型样本、改机主 `actions.plist`、或开始写入文档/安装逻辑。
- 在无新证据时改冻结矩阵、打开 `separateWindow`、接 `$SHA`、把 changelog 开到仓库或文件、或改 Show Full Output 的静态开关策略。
- mergetool、apply-fixes、split --apply、新 MCP 工具，以及任何对「stai 绑定切片 2026-11-12：文本冲突 mergetool」的范围改动或推进。
- 2026-11-13 范围外已列明的其余项（提交模板、`sourcetree://`、默认 `gen --edit`、后六项默认快捷键、钩子自动改工作区或自动拆分、AI 故障阻断提交、禁止空提交、多文件 explain、新的失败弹窗通道、改成功路径的剪贴板/通知）仍为范围外。

## 验收标准

Decision needed: approve these ACs and the unlock order below.

AC-8 文档核对版本改为 4.2.20（macOS）  
Proof: SHA（改动后的 `README.md`、`README.en.md` 及被改到的注释/i18n/`docs/design.md`）+ screenshot（文档中写明核对或支持版本为 4.2.20 的表述）。  
QA: pass if 本工作相关文档不再把 SourceTree 行为或支持/核对范围锁在 4.2.19，而是写为 4.2.20（macOS）；AC-1 已通过的文案结论未回退（无「填入提交框」或 “fills in the commit box” 同类表述；主路径、打开提交框不跑钩子、Empty Commit Message、CLI 分节仍在）；未推广到未验证的 Windows 或其他版本；未改写 PR #1 / SHA `7d6c140` 上的第 1 组历史证明。

AC-4 上下文矩阵与 4.2.20 类型样本（修订 2026-11-13 的样本来源）  
Proof: fixture id `sourcetree-4220-context-type-sample`（4.2.20 偏好设置中手动勾选文件/日志/仓库上下文并保存后的 `actions.plist` 条目摘录，含字段类型）+ fixture id `install-context-matrix`（安装后九条动作的 fileAction / logAction / repoAction / separateWindow / params）+ screenshot（文件状态、文件右键、日志右键、仓库右键中出现的 stai 项与矩阵一致）。  
QA: pass if changelog 只开日志、仓库与文件均为关；其余八条与 2026-11-13 范围内表格一致；全部 `separateWindow` 为关；params 不含 `$SHA`；写入类型与本切片的 4.2.20 对照样本字节级一致；explain 文案写清一次只选一个文件；未新增默认快捷键；样本明确来自 4.2.20，不是 4.2.19 样本的重贴。

AC-5 长文打开 Show Full Output，短文成功仍无窗  
Proof: fixture id `actions-show-full-output`（九条动作的 showFullOutput 值）+ screenshot（在 4.2.20 上：`pr` / `split` / `changelog` 成功后出现输出窗口且含全文；`gen` / `pr-title` / `stash-msg` 成功后无该窗口）。  
QA: pass if 与 2026-11-13 AC-5 相同的开/关矩阵成立；短文成功无窗；未按退出码切换该开关；验收在 4.2.20 上进行。

AC-6 SourceTree 正在运行时警告并继续  
Proof: fixture id `install-doctor-sourcetree-running`、`install-doctor-sourcetree-quit`（检测所用进程名、完整警告原文、退出码）+ screenshot（在 4.2.20 仍运行时，交互式 install 的显眼警告）。  
QA: pass if 与 2026-11-13 AC-6 相同：进程名为 `SourceTree` 的进程在跑时警告并继续写入；未在跑时不发这条警告；检测只按进程名 `SourceTree`；验收在 4.2.20 上进行。

AC-7 doctor 核对矩阵并说明安装范围  
Proof: fixture id `doctor-matrix-ok`、`doctor-matrix-mismatch`（故意改错一条开关后的 doctor 输出）+ screenshot 或完整 doctor 输出文本。  
QA: pass if 与 2026-11-13 AC-7 相同，且矩阵对照的是本切片修订后的写入结果；验收在 4.2.20 上进行。

AC-2、AC-3 不在本切片重开。第 1 组 PASS 记录：SHA `7d6c140ab0cc7a41b197074f8768eacca4623e30`，[PR #1](https://github.com/ChenYiGeEr/stai/pull/1)。

## 解锁顺序

Decision needed: approve this unlock order.

本切片批准前：不得采集、不得改机主 `actions.plist`、不得开始写入，不得打开 Cloud Agent。

1. AC-8（文档版本表述）可在批准后立即开始；不重开 AC-2/AC-3。AC-8 须 PASS，本切片才算文档部分完成。
2. 然后继续 2026-11-13 第 2 组：先完成 AC-4 的 4.2.20 类型对照样本，再按矩阵写入；随后 AC-5。不得在样本完成前写入矩阵。
3. 然后第 3 组：AC-6、AC-7。

AC-8 与 AC-4/5/6/7 全部 PASS 之前，本切片不算完成，不得把未完成项软通过。本切片不解锁、不开始 mergetool 或任何范围外工作。若 4.2.20 出现与锁死点不符的新证据，停止并回到所有者出新的注明日期切片，禁止用聊天改范围。

## 交接

Decision needed: approve this handoff. Eng/QA 角色尚未命名。

- **Eng：** 切片路径为仓库外草案 `/workspace/stai-prd-cuts/2026-11-14-sourcetree-4220.md`；批准后写入 `docs/design.md` 顶部或所有者指定的切片路径，并保留 2026-11-13 切片正文不改写。日期 2026-11-14。按解锁顺序实现 AC-8，然后 AC-4（先样本后写入）→ AC-5，然后 AC-6 → AC-7。证明按各 AC 的 Proof 提交。批准前不要打开 Cloud Agent，不要采集样本，不要改机主 `actions.plist`，不要开始写入。
- **QA：** 只按本切片与仍有效的 2026-11-13 条款改写验收包；第 1 组 AC-2/AC-3 不重跑；AC-8 与修订后的 AC-4/5/6/7 按本切片验收；禁止软通过；使用同一 Proof 表。
- 所有者：批准后，hand this cut to your Eng when ready。2026-11-12 mergetool 切片仍为草案、仍暂停，不随本切片一起交给工程，除非所有者另决并先批准那一份。

---

# stai 绑定切片 2026-11-13：SourceTree 现有交互（摆放、反馈、说法）

Decision needed: approve this cut | reject a listed out item.

- 产品：stai（CLI + SourceTree 4.2.19 macOS 自定义操作与 Git 钩子）
- 日期：2026-11-13（亚洲/上海）
- 状态：已批准。日期：2026-11-13（亚洲/上海）。
- 替代：无。本切片不替代、不修改「stai 绑定切片 2026-11-12：文本冲突 mergetool」。两条谁先做由所有者之后另决。中途加范围必须再出一份注明日期的新切片，禁止用聊天改本切片或 2026-11-12 切片的范围。
- 活文档：仓库内 `docs/design.md`（本切片的 PM 审阅结论优先）；批准后将本切片置于该文档顶部（或所有者指定的切片路径）。依据审阅：`/workspace/stai-prd-cuts/2026-11-13-sourcetree-interaction-review.md`（所有者已确认，含写切片前锁死的 5 点）。

## 成功标准

Decision needed: approve this cut.

在 SourceTree 4.2.19（macOS）里，生成提交信息的主路径是 ⌥G → 通知 → 提交框 Cmd+V；文档不再写成「填入提交框」。已注册的自定义操作出现在它所服务的右键菜单里；长文（PR 描述、拆分建议、changelog）可在已有的 Show Full Output 窗口读完；自定义操作失败和钩子实际写入的提交说明都会走现有通知通道、不抢焦点。`install` / `doctor` 在 SourceTree 仍在运行时发出警告并继续，并写明动作全局、钩子按仓库安装。不自动改工作区或提交框，AI 故障不阻断提交或推送。

## 范围内

Decision needed: approve this in-list.

- 只调整已交付能力的摆放、反馈和说法。不增加命令、写入路径或功能。
- 文案：修改 `README.md`、`README.en.md`、相关钩子/命令注释与 i18n 中所有「填入提交框」及同类表述（含英文 “fills in” 等）。SourceTree 4.2.19（macOS）主路径写成 ⌥G → 通知 → 提交框 Cmd+V；写明打开提交框不会跑 `prepare-commit-msg`；空框点提交会先出系统警告「Empty Commit Message / 你没有填写提交说明」。命令行空信息提交时钩子写入 message 文件的兜底行为可如实分节保留，不得与 SourceTree 提交流程写成同一种体验。文档须写明：若用户确认空提交且钩子生成失败，仍可能留下空提交（本切片不改变该策略）。SourceTree 行为的表述限定为 4.2.19（macOS），不推广到未验证的 Windows 或旧版。
- 自定义操作失败时，通过已有通知通道（`osascript display notification`，无按钮、不抢焦点）发出已有错误句（例如暂存区为空）。成功路径不改通知通道。`gen` / `pr-title` / `stash-msg` 成功时仍无窗；失败也只用通知，不打开、不改动 Show Full Output。不得为「失败弹窗、成功不弹」增加新通道。Show Full Output 是 `actions.plist` 里每条动作的静态开关，不能按成功/失败切换。
- `prepare-commit-msg`：仅在钩子确实把生成文案写入了 message 文件之后，发一条不抢焦点的事后通知，告知「这次提交用了生成的说明」（文案随 `[global] lang` / `STAI_LANG`）。跳过时不发通知：已有文案、merge、squash、amend（`source == "commit"`）、无暂存、`STAI_DISABLE`。钩子失败可用同一通道报错，退出码仍为 0；不得在本切片里禁止空提交，也不得因 AI 故障阻断提交。
- 冻结上下文矩阵（只改已有字段；参数字符串不变；不接 `$SHA`；全部动作 `separateWindow` 保持关）。changelog **只开日志，不开仓库，也不开文件上下文**（changelog 默认是标签到 HEAD 的历史，本切片不传 `$SHA`，开仓库或文件菜单只会拉长菜单、不会给出可绑定的范围）。

  | 操作 | 参数（不变） | 文件状态/文件（fileAction） | 日志（logAction） | 仓库（repoAction） | Show Full Output |
  | --- | --- | --- | --- | --- | --- |
  | 生成提交信息 | `gen $REPO` | 开 | 关 | 开 | 关（保持） |
  | 审查改动 | `review -no-color $REPO` | 开 | 关 | 开 | 开（保持） |
  | stash 信息 | `stash-msg $REPO` | 开 | 关 | 开 | 关（保持） |
  | 拆分建议 | `split -repo=$REPO` | 开 | 关 | 开 | 开（本切片打开） |
  | 解释选中文件 | `explain -file=$FILE -repo=$REPO` | 开 | 关 | 关 | 开（保持） |
  | 审查分支 | `review-branch -no-color $REPO` | 关 | 关 | 开 | 开（保持） |
  | PR 描述 | `pr $REPO` | 关 | 关 | 开 | 开（本切片打开） |
  | PR 标题 | `pr-title $REPO` | 关 | 关 | 开 | 关（保持） |
  | changelog | `changelog -repo=$REPO` | 关 | 开 | 关 | 开（本切片打开） |

- 开/关的底层类型必须以 SourceTree 4.2.19 在偏好设置里手动勾选对应上下文并保存后写入 `actions.plist` 的样本为准，安装写入与该样本字节级一致。不得猜测 `repoAction` / `fileAction` / `logAction` 的类型（当前安装脚本把 `repoAction` 写成 Int(0)、`fileAction` / `logAction` 写成 Bool(false)，打开前必须先留下对照样本）。
- 解释选中文件：动作说明与未选中/多选时的错误提示须写清「一次只选一个文件」。不扩展为多文件。
- 已有默认快捷键不变（⌥G / ⌥R / ⌥P）；不为其余六项新增默认快捷键。向导仍可只注册部分操作；凡被注册的动作，上下文与 Show Full Output 必须符合上表。
- `install` / `doctor` 在写入或检查 `actions.plist` 时，若存在进程名为 `SourceTree` 的正在运行进程（即 SourceTree.app 的进程名；可用 `pgrep -x SourceTree` 或只匹配该进程名的同等检查，不要靠窗口标题或 plist 锁文件），则发出警告并继续写入，不拒绝安装。警告必须出现在 stdout 或 stderr；交互式 `install` 里须显眼（不得只写进日志）。进程未在跑时，不发这条警告。警告须说明：正在运行的 SourceTree 可能用内存中的动作列表覆盖刚才写入的文件，请先退出再装、装完再打开。Mac App Store 版与直装版只要进程名同为 `SourceTree`，都要警告。
- `doctor` 除原有钩子条数与动作条数外，再检查已注册 stai 动作的上下文开关与 Show Full Output 是否与上表一致；不一致须警告并列出哪一条哪一字段不符。`doctor` 输出里用一句话说清：自定义操作是全局的（一次安装对所有仓库），钩子要在每个仓库各自安装。

## 范围外

Decision needed: reject a listed out item, or approve the out-list as written.

- mergetool、apply-fixes、split --apply、新 MCP 工具，以及任何对「stai 绑定切片 2026-11-12：文本冲突 mergetool」的范围改动。
- 给 changelog / split 接 `$SHA`；写入 SourceTree 提交模板；使用 `sourcetree://`。
- 把 `gen --edit` 设成 SourceTree 默认；为后六项加默认快捷键。
- 钩子自动改工作区或自动拆分；AI 故障时阻断提交或推送；在本切片里禁止钩子失败后的空提交。
- 把 explain 做成多文件；为「失败弹窗、成功不弹」增加新通道或新窗口控制。
- 改生成类成功时的剪贴板/通知主路径；打开 `separateWindow`。

## 验收标准

Decision needed: approve these ACs and the unlock order below.

AC-1 文案与 SourceTree 4.2.19（macOS）提交流程一致  
Proof: SHA（改动后的 `README.md`、`README.en.md` 及被改到的注释/i18n）+ screenshot（文档中主路径与警告表述）。  
QA: pass if 中英文均不再出现「填入提交框」或 “fills in the commit box” 同类表述；SourceTree 节写明 ⌥G → 通知 → 提交框 Cmd+V、打开提交框不跑钩子、空框点提交先出 Empty Commit Message 警告；CLI 钩子兜底分节另述；写明确认空提交且钩子失败时可能留下空提交；未把该行为写成适用于未验证的 Windows 或旧版。

AC-2 自定义操作失败通知  
Proof: fixture id `action-fail-notify-empty-index`、`action-fail-notify-model-error`（命令、退出码、通知标题/正文、stderr 原文）；screenshot（失败通知出现且未抢焦点）。  
QA: pass if 失败时现有通知通道发出已有错误句（可被识别为同一句，例如「暂存区为空」）；`gen` / `pr-title` / `stash-msg` 失败后仍无输出窗口；成功路径通知行为与本切片前一致；未新增通知或弹窗通道。

AC-3 钩子写入后的事后通知  
Proof: fixture id `hook-notify-written`、`hook-notify-skip-existing`、`hook-notify-skip-merge`、`hook-notify-skip-amend`、`hook-notify-skip-empty-index`、`hook-notify-skip-disabled`、`hook-notify-fail-exit0`。  
QA: pass if 仅在 message 文件确实被写入生成文案后发出事后通知；所列跳过条件均不发通知；失败可发通知但进程退出 0，提交不被阻断，空提交策略未改。

AC-4 上下文矩阵与类型样本  
Proof: fixture id `sourcetree-4219-context-type-sample`（4.2.19 偏好设置中手动勾选文件/日志/仓库上下文并保存后的 `actions.plist` 条目摘录，含字段类型）+ fixture id `install-context-matrix`（安装后九条动作的 fileAction / logAction / repoAction / separateWindow / params）+ screenshot（文件状态、文件右键、日志右键、仓库右键中出现的 stai 项与矩阵一致）。  
QA: pass if changelog 只开日志、仓库与文件均为关；其余八条与范围内表格一致；全部 `separateWindow` 为关；params 不含 `$SHA`；写入类型与对照样本字节级一致；explain 文案写清一次只选一个文件；未新增默认快捷键。

AC-5 长文打开 Show Full Output，短文成功仍无窗  
Proof: fixture id `actions-show-full-output`（九条动作的 showFullOutput 值）+ screenshot（`pr` / `split` / `changelog` 成功后出现输出窗口且含全文；`gen` / `pr-title` / `stash-msg` 成功后无该窗口）。  
QA: pass if `pr` / `split` / `changelog` 为开，`review` / `review-branch` / `explain` 保持开，`gen` / `pr-title` / `stash-msg` 保持关；短文成功无窗；未按退出码切换该开关。

AC-6 SourceTree 正在运行时警告并继续  
Proof: fixture id `install-doctor-sourcetree-running`、`install-doctor-sourcetree-quit`（检测所用进程名、完整警告原文、退出码）+ screenshot（交互式 install 在 SourceTree 运行时的显眼警告）。  
QA: pass if 进程名为 `SourceTree` 的进程在跑时，`install` 与 `doctor` 都在 stdout 或 stderr 发出警告，且交互式 install 中该警告显眼；警告后安装仍继续写入，退出码不因此变为失败；进程未在跑时不发这条警告；检测只按进程名 `SourceTree`。

AC-7 doctor 核对矩阵并说明安装范围  
Proof: fixture id `doctor-matrix-ok`、`doctor-matrix-mismatch`（故意改错一条开关后的 doctor 输出）+ screenshot 或完整 doctor 输出文本。  
QA: pass if 与矩阵一致时通过或仅报告既有无关项；不一致时警告并指出动作名与字段；输出中有一句明确写出：动作是全局的，钩子要在每个仓库各自安装。

## 解锁顺序

Decision needed: approve this unlock order.

1. AC-1、AC-2、AC-3（说法与失败/钩子通知）全部 PASS 后，才能开始第 2 组。
2. AC-4、AC-5（上下文矩阵与长文输出窗口）。AC-4 的类型对照样本必须在按矩阵写入之前完成。
3. AC-6、AC-7（doctor / install 检查）。

第 1–3 组全部 PASS 之前，本切片不算完成，不得把未完成项软通过。本切片不解锁、不开始 mergetool 或任何范围外工作。

## 交接

Decision needed: approve this handoff. Eng/QA 角色尚未命名。

- **Eng：** 切片路径为仓库外草案 `/workspace/stai-prd-cuts/2026-11-13-sourcetree-interaction.md`；批准后写入 `docs/design.md` 顶部或所有者指定的切片路径。日期 2026-11-13。按解锁顺序实现 AC-1 → AC-2 → AC-3，然后 AC-4 → AC-5，然后 AC-6 → AC-7。证明按各 AC 的 Proof 提交。批准前不要打开 Cloud Agent。
- **QA：** 只按本切片改写验收包；禁止软通过；使用同一 Proof 表。
- 所有者：批准后，hand this cut to your Eng when ready。2026-11-12 mergetool 切片仍为草案、仍暂停，不随本切片一起交给工程，除非所有者另决并先批准那一份。

---

## 为什么不是插件

关键事实（已在安装于本机的 Sourcetree 4.2.19 上验证）：

- SourceTree **没有任何插件机制**——自带 framework 只有 Sparkle（自动更新）和
  CocoaLumberjack（日志），二进制中没有插件加载点；
- 它的可扩展面是 Git 本身外加三个官方口子：
  1. **Git 钩子**（SourceTree 走系统 git，`prepare-commit-msg` / `pre-commit` 等均生效）；
  2. **「动作 → 自定义操作」**（菜单注册外部命令，自动传入仓库路径、选中文件）；
  3. **mergetool / difftool 包装**（可配置外部合并工具，附 Araxis 等包装脚本先例）；
  4. `sourcetree://` URL scheme（备用通道）。

因此 stai 的定位是 **Git 侧伴侣**：所有功能都建立在 git 标准机制上，
SourceTree 升级几乎不会影响我们；换用其他 Git GUI（Tower、Fork、命令行）同样可用。

## 设计决策

| 决策点 | 结论 |
| --- | --- |
| 接入形态 | 外部伴侣工具：git 钩子 + SourceTree 自定义操作 + mergetool 包装 |
| 交付顺序 | M1 commit 信息生成 → M2 提交前 review → M3-A/B/C 分支级辅助（PR 描述/标题、分支 review、stash 信息、文件解释、commit 拆分建议、changelog）→ 2026-11-12 文本冲突 mergetool → 2026-12-01 审查补丁 → 2026-12-05 安全脱敏、历史分析（`review -rev`/`explain -commit`/`why`/`squash-msg`）、PR 模板与三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`）→ 2026-12-22 review agent 工具调用第一阶段（均已交付）→ 后续：`split --apply` → `auto_apply` → 非文本冲突处理 |
| AI 辅助输出交互 | 统一「生成并复制到剪贴板 + 系统通知」：commit、PR 描述/标题、stash 信息、文件解释、拆分建议、changelog 均通过剪贴板交付，不切换窗口焦点 |
| review 增强 | 可选 `review.suggest_fixes` 为每条问题请求修改建议；strict 模式仍只阻断 high，AI 故障永不阻断 |
| PR 描述与标题 | `stai pr` 一次模型调用同时产出标题+描述（F1 契约：剪贴板=标题行+正文整块，通知副标题=标题行，标题按 Conventional Commits 校验不合规重试）；`stai pr-title` 保留专用标题提示词，服务只需一行的场景（squash merge、PR 模板仓库） |
| 分支 review 阻断策略 | 复用 M2：默认建议，pre-push 严格模式用独立 `pre_push.strict`，默认关 |
| 冲突合并中 AI 角色 | 解说员加逐冲突块解释、推荐和预览。模型建议不得自动写入；只有用户明确选择（`a` / `o` / `t` / `e`，或编辑器保存）后才写 `$MERGED`。`auto_apply` 默认关闭，2026-11-12 切片不实现；配置里若出现该键则忽略 |
| review 阻断策略 | 先建议后阻断：默认不拦截，严格模式（pre-commit 返回非零）用配置开关，默认关 |
| 配置作用域 | 双层：全局 `~/.config/stai/config.toml` + 仓库级 `.stai.toml`（可提交，团队共享约定） |
| 界面与输出语言 | `[global] lang`（严格 `zh-CN`/`en`，默认 `zh-CN`，`STAI_LANG` 可覆盖）统一驱动 CLI 文案、通知与全部 AI 提示词；替代早期的 `commit.language`（已移除）。severity 标签与 `OK` 保持英文作为解析契约，`parseReview` 双语兼容 `> 建议修改:` / `> Suggested fix:` |
