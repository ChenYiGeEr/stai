# stai 设计说明

本文记录 stai 的定位、接入方式与关键决策。使用方法见仓库根目录的 [README.md](../README.md)。已批准切片放在本文顶部；下文原有设计说明保持不变，只更新交付顺序里已被本切片取代的那一行。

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
| 交付顺序 | M1 commit 信息生成 → M2 提交前 review → M3-A/B/C 分支级辅助（PR 描述/标题、分支 review、stash 信息、文件解释、commit 拆分建议、changelog）→ 2026-11-12 文本冲突 mergetool（本切片，见文首）→ 审查补丁 → `split --apply` → 三个 MCP 只读工具（`generate_commit_message`、`generate_pr_description`、`explain_file`）→ `auto_apply` → 非文本冲突处理 |
| AI 辅助输出交互 | 统一「生成并复制到剪贴板 + 系统通知」：commit、PR 描述/标题、stash 信息、文件解释、拆分建议、changelog 均通过剪贴板交付，不切换窗口焦点 |
| review 增强 | 可选 `review.suggest_fixes` 为每条问题请求修改建议；strict 模式仍只阻断 high，AI 故障永不阻断 |
| PR 描述与标题 | `stai pr` 一次模型调用同时产出标题+描述（F1 契约：剪贴板=标题行+正文整块，通知副标题=标题行，标题按 Conventional Commits 校验不合规重试）；`stai pr-title` 保留专用标题提示词，服务只需一行的场景（squash merge、PR 模板仓库） |
| 分支 review 阻断策略 | 复用 M2：默认建议，pre-push 严格模式用独立 `pre_push.strict`，默认关 |
| 冲突合并中 AI 角色 | 解说员加逐冲突块解释、推荐和预览。模型建议不得自动写入；只有用户明确选择（`a` / `o` / `t` / `e`，或编辑器保存）后才写 `$MERGED`。`auto_apply` 默认关闭，2026-11-12 切片不实现；配置里若出现该键则忽略 |
| review 阻断策略 | 先建议后阻断：默认不拦截，严格模式（pre-commit 返回非零）用配置开关，默认关 |
| 配置作用域 | 双层：全局 `~/.config/stai/config.toml` + 仓库级 `.stai.toml`（可提交，团队共享约定） |
| 界面与输出语言 | `[global] lang`（严格 `zh-CN`/`en`，默认 `zh-CN`，`STAI_LANG` 可覆盖）统一驱动 CLI 文案、通知与全部 AI 提示词；替代早期的 `commit.language`（已移除）。severity 标签与 `OK` 保持英文作为解析契约，`parseReview` 双语兼容 `> 建议修改:` / `> Suggested fix:` |
