# stai 设计说明

本文记录 stai 的定位、接入方式与关键决策。使用方法见仓库根目录的 [README.md](../README.md)。已批准切片放在本文顶部；下文原有设计说明保持不变，只更新交付顺序里已被本切片取代的那一行。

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
| 交付顺序 | M1 commit 信息生成 → M2 提交前 review → M3-A/B/C 分支级辅助（PR 描述/标题、分支 review、stash 信息、文件解释、commit 拆分建议、changelog）→ 2026-11-12 文本冲突 mergetool → 2026-12-01 审查补丁（本切片，见文首）→ `split --apply` → 三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`）→ `auto_apply` → 非文本冲突处理 |
| AI 辅助输出交互 | 统一「生成并复制到剪贴板 + 系统通知」：commit、PR 描述/标题、stash 信息、文件解释、拆分建议、changelog 均通过剪贴板交付，不切换窗口焦点 |
| review 增强 | 可选 `review.suggest_fixes` 为每条问题请求修改建议；strict 模式仍只阻断 high，AI 故障永不阻断 |
| PR 描述与标题 | `stai pr` 一次模型调用同时产出标题+描述（F1 契约：剪贴板=标题行+正文整块，通知副标题=标题行，标题按 Conventional Commits 校验不合规重试）；`stai pr-title` 保留专用标题提示词，服务只需一行的场景（squash merge、PR 模板仓库） |
| 分支 review 阻断策略 | 复用 M2：默认建议，pre-push 严格模式用独立 `pre_push.strict`，默认关 |
| 冲突合并中 AI 角色 | 解说员加逐冲突块解释、推荐和预览。模型建议不得自动写入；只有用户明确选择（`a` / `o` / `t` / `e`，或编辑器保存）后才写 `$MERGED`。`auto_apply` 默认关闭，2026-11-12 切片不实现；配置里若出现该键则忽略 |
| review 阻断策略 | 先建议后阻断：默认不拦截，严格模式（pre-commit 返回非零）用配置开关，默认关 |
| 配置作用域 | 双层：全局 `~/.config/stai/config.toml` + 仓库级 `.stai.toml`（可提交，团队共享约定） |
| 界面与输出语言 | `[global] lang`（严格 `zh-CN`/`en`，默认 `zh-CN`，`STAI_LANG` 可覆盖）统一驱动 CLI 文案、通知与全部 AI 提示词；替代早期的 `commit.language`（已移除）。severity 标签与 `OK` 保持英文作为解析契约，`parseReview` 双语兼容 `> 建议修改:` / `> Suggested fix:` |
