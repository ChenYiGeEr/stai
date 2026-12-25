# stai — SourceTree 的 AI 伴侣工具

[English](README.en.md) | 中文

stai 是一个独立的命令行工具，通过 Git 标准机制（钩子、自定义操作）接入 SourceTree 的工作流，
不是 SourceTree 插件（SourceTree 没有插件机制，原因见 [docs/design.md](docs/design.md)）。

## 界面语言

CLI 文案、系统通知与 AI 产出物（commit message、PR 描述、审查报告等）的语言由 `[global] lang` 控制，
默认为 `zh-CN`（中文）；设为 `en` 则全部切换为英文。环境变量 `STAI_LANG` 可临时覆盖。

提供五类能力：

1. **commit 信息生成** —— 读暂存区 diff，按 Conventional Commits 生成提交信息（已可用）；
2. **提交前 code review** —— 对暂存区做 AI 审查，输出问题清单与可采纳补丁预览，可选严格模式阻断提交，支持 `stai apply-fixes` 逐条确认写入（已可用）；
3. **分支级辅助** —— PR 描述/标题生成、分支 diff review、stash message 生成（已可用）；
4. **代码/提交辅助** —— 解释选中文件、建议 commit 拆分、生成 changelog（已可用）；
5. **冲突合并协助** —— 接管 `git mergetool`，逐文本冲突块给出解释、推荐与预览，按键确认后写入 `$MERGED`（已可用）。

## 状态

| 功能 | 命令 | 状态 |
| --- | --- | --- |
| commit 信息生成 | `stai gen`、`stai hook prepare-commit-msg`、`stai install` | ✅ 可用（M1） |
| 提交前/历史 review | `stai review`、`stai review -rev <sha\|range>`、`stai hook pre-commit` | ✅ 可用（M2） |
| PR 描述生成 | `stai pr`（自动发现并按仓库 PR 模板填充） | ✅ 可用（M3-A） |
| PR 标题生成 | `stai pr-title` | ✅ 可用（M3-C） |
| 分支 review | `stai review-branch`、`stai hook pre-push` | ✅ 可用（M3-B） |
| stash 信息生成 | `stai stash-msg` | ✅ 可用（M3-C） |
| 文件/提交解释 | `stai explain <file>`、`stai explain -commit <sha>` | ✅ 可用（M3-C） |
| 代码考古 | `stai why <file>:<start>[,<end>]` | ✅ 可用 |
| 仓库交互式对话 | `stai chat [-model <name>] [repo]`（TUI + `!git` 执行 + `/model` 记忆 + `/settings`） | ✅ 可用 |
| commit 拆分建议 | `stai split` | ✅ 可用（M3-C） |
| 分支 squash 信息 | `stai squash-msg [-base <ref>]` | ✅ 可用 |
| changelog 生成 | `stai changelog [since]` | ✅ 可用（M3-C） |
| 密钥本地脱敏与告警 | `[security] redact_secrets`（默认开启） | ✅ 可用 |
| MCP 只读服务 | `stai mcp`（4 个只读工具） | ✅ 可用 |
| 审查补丁采纳 | `stai apply-fixes` | ✅ 可用 |
| 配置向导 | `stai config` | ✅ 可用 |
| 安装诊断 | `stai doctor` | ✅ 可用 |
| 冲突合并协助 | `stai mergetool` | ✅ 可用（文本冲突） |

## 前置条件

- macOS（SourceTree 集成依赖 macOS 的 `osascript`、`pbcopy` 与 SourceTree 的 `actions.plist`）；
- SourceTree（核对版本为 4.2.21（macOS））；
- Go 1.24+（仅从源码构建时需要，无 CGO 纯 Go 单静态二进制）；
- 一个 OpenAI 兼容的模型服务，默认为本机 Ollama（`http://localhost:11434/v1`），也可指向 LM Studio 或网关。

## 安装

在仓库根目录执行（全局安装后，任意仓库都可以运行）：

```bash
stai install                  # 首次运行会启动配置向导;写入三个钩子 + 注册 SourceTree 自定义操作
stai install -no-sourcetree   # 只装钩子，不动 SourceTree
stai uninstall                # 移除 install 写入的一切（只删 stai 自己写的）
stai config                   # 重新运行配置向导（旧配置自动备份为 .bak）
stai config --path            # 打印全局配置文件路径
stai doctor                   # 诊断安装与运行环境
stai mcp                      # 以 MCP server (stdio) 暴露 4 个只读工具,供 Claude Code 等 MCP 客户端调用
```

`install` 会做以下几件事：

1. 如果全局配置文件 `~/.config/stai/config.toml` 不存在且运行在交互式终端中，
   会先通过向导让你选择语言、填写 provider 地址/密钥、从 `/models` 接口选择模型，
   并选择要注册的 SourceTree 自定义操作（可全部或部分），最后生成配置文件；
2. 向当前仓库写入 `prepare-commit-msg` 钩子（命令行提交时，若 message 文件去掉注释后仍为空，就把生成说明写入该文件，绝不阻断提交；这与 SourceTree 提交框不是同一条路径，见下文）；
3. 向当前仓库写入 `pre-commit` 钩子（仅在 `review.strict = true` 时审查并阻断高危提交，
   其余情况直接放行）；
4. 向当前仓库写入 `pre-push` 钩子（仅在 `pre_push.strict = true` 时审查分支 diff 并阻断
   push，其余情况直接放行）；
5. 向 SourceTree 的自定义操作存储写入所选条目
   `~/Library/Application Support/SourceTree/actions.plist`：
   - **AI 生成提交信息**，参数 `gen $REPO`，快捷键 **⌥G**；
   - **AI 审查改动**，参数 `review $REPO`，快捷键 **⌥R**；
   - **AI 生成 PR 描述**，参数 `pr $REPO`，快捷键 **⌥P**；
   - **AI 生成 PR 标题**，参数 `pr-title $REPO`，无快捷键；
   - **AI 审查分支**，参数 `review-branch $REPO`，无快捷键；
   - **AI 生成 stash 信息**，参数 `stash-msg $REPO`，无快捷键；
   - **AI 解释选中文件**，参数 `explain -file=$FILE -repo=$REPO`，无快捷键（需选中文件，一次只选一个文件）；
   - **AI 解释选中提交**，参数 `explain -commit=$SHA -repo=$REPO`，无快捷键（日志右键菜单，一次只选一个提交）；
   - **AI 审查选中提交**，参数 `review -no-color -rev=$SHA $REPO`，无快捷键（日志右键菜单，不写入补丁清单）；
   - **AI 拆分 commit 建议**，参数 `split -repo=$REPO`，无快捷键；
   - **AI 生成 changelog**，参数 `changelog -repo=$REPO`，无快捷键。

   （`$REPO` 由 SourceTree 展开为仓库路径；快捷键可在 SourceTree 设置 → 自定义操作中修改。）

`uninstall` 在交互式终端中会询问是否删除全局配置文件，并总是删除诊断日志文件、
钩子和 SourceTree 自定义操作。`install` 与 `uninstall` 都是幂等的：install 替换指向本二进制或同名的旧条目；
uninstall 只删除带 `installed by stai` 标记的钩子和匹配 stai 的动作条目，
其他工具创建的内容原样保留。

> **注意**：重装前先退出 SourceTree。它在运行时会用内存中的动作列表覆盖 `actions.plist`，
> 导致写入丢失。注册后需重启 SourceTree 才会出现菜单项。

`install` 在写入 `actions.plist` 之前，以及 `doctor` 在检查该文件时，用两条大小写敏感的精确进程名判断应用是否在运行：`pgrep -x Sourcetree` 与 `pgrep -x SourceTree`。已核实的进程名是 `Sourcetree`。`SourceTree` 只保留为精确名兼容，并不表示已核实仍有版本使用这个拼写。任一名字在运行时，命令把下面这句打到 stderr（交互式 `install` 会把这句单独成段）或诊断报告，然后继续写入或检查，退出码不因此失败：

> 正在运行的 SourceTree 可能用内存中的动作列表覆盖刚才写入的文件，请先退出再装、装完再打开。

两个名字都不在运行时，不发这句。检测不看窗口标题、plist 锁文件或 bundle 路径，也不做大小写不敏感或子串匹配。

## 使用方式

### 自定义操作（SourceTree 4.2.21 macOS）

在 SourceTree 4.2.21（macOS）里暂存改动，然后按 **⌥G**（**动作 → 自定义操作 → AI 生成提交信息**）。主路径是 **⌥G → 通知 → 提交框 Cmd+V**：

1. 生成的说明复制到剪贴板，并用系统通知展示全文。通知不抢焦点。SourceTree 会丢弃自定义操作的标准输出，不看通知就看不到内容；
2. 光标点在提交框中，按 Cmd+V 粘贴；
3. 在提交框中审阅、修改后提交。

打开提交框不会运行 `prepare-commit-msg`。全程不改变窗口焦点，不会未经确认就写入提交框，也不会覆盖你已写的草稿。

提交框为空就点提交时，SourceTree 4.2.21（macOS）会先弹出系统警告「Empty Commit Message / 你没有填写提交说明」。用户确认之后，git 才运行 `prepare-commit-msg`。钩子此时写入的是 message 文件，生成的说明不会出现在提交框里。

以上 SourceTree 行为仅限 4.2.21（macOS）。Windows 与更早版本不在本说明的核对范围内。其他未验证版本同样不在核对范围内。

等价命令行：`stai gen`；`stai gen --edit` 会先弹出可编辑对话框，确认后再复制。

### 命令行空信息提交（钩子写入 message 文件）

本节只说明命令行 `git commit`。钩子处理的是 git 的 message 文件。

message 文件去掉注释后仍为空时，`prepare-commit-msg` 生成说明并写入该文件。写入成功后发一条不抢焦点的通知，告知这次提交用了生成的说明。已有文案、merge、squash、amend（`source == "commit"`）、无暂存、`STAI_DISABLE` 时不写文件，也不发这条通知。

生成失败时可以用同一通知通道报错，退出码仍为 0，提交不会被阻断。若用户确认空提交且钩子生成失败，仍可能留下空提交；这一策略保持不变。钩子内部有 120 秒超时。

### 提交前审查（M2）

在 SourceTree 中暂存改动，执行 **动作 → 自定义操作 → AI 审查改动**（或按 ⌥R）：

- 审查报告直接打印（命令行）或通过系统通知展示（SourceTree）；
- 长文类动作（`AI 审查改动`、`AI 审查分支`、`AI 解释选中文件`、`AI 生成 PR 描述`、`AI 拆分 commit 建议`、`AI 生成 changelog`）默认开启「Show Full Output」，SourceTree 会在动作完成后弹出输出窗口完整显示全文；短文类动作（`AI 生成提交信息`、`AI 生成 PR 标题`、`AI 生成 stash 信息`）保持关闭；
- 输出中严重度标签为大写 `[HIGH]` / `[MEDIUM]` / `[LOW]`；
- 开启 `review.suggest_fixes`（默认 `true`）时，每条问题下方会追加一行
  `> 建议修改: ...`，给出具体修改思路；该建议会出现在 stdout 和报告文件中，
  通知仍保持简洁摘要。模型若再附上一段能解析的统一 diff，建议下方会展示补丁预览，
  并统计「可采纳 n 条」；只有单行思路、没有合法 diff 的条目不可自动采纳，审查不因此失败。
  至少有一条可采纳补丁时，清单写入 `.git/stai-review-fixes.json`（不提交）。
  `suggest_fixes = false` 时不出现补丁块，也不写该清单；
- **SourceTree 动作默认带 `-no-color`**，输出窗口里是无色的纯文本；
  终端手动执行 `stai review` / `stai review-branch` 仍带颜色；
- 通知与报告文件保持纯文本。
- 变更行数超过 `review.group_max_lines`（默认 100）时，diff 按文件分组、
  逐组调用模型审查后合并排序（high → low）。小模型面对整份大 diff 会
  稀释注意力漏报问题，逐文件审查能显著缓解（借鉴 alibaba/open-code-review
  的分组设计）；
- 默认开启 `review.deterministic = true`：stai 会基于 diff 与配置生成确定性
  `seed`，每组使用 base seed + 组索引，让同样代码+同样配置尽量得到一致结果；
  同时把结果缓存到 `.git/stai-review-cache.jsonl`，重复执行相同 review 时直接
  返回缓存结果，避免重复调用模型；
- 如需强制重新审查（忽略缓存），可传 `--no-cache` 或设置 `STAI_NO_CACHE=1`；
- 若 provider 在审查中途超时/报错（如 6 个 group 中 1 个失败），stai 会
  先把已成功 group 发现的 findings 展示出来，再打印错误信息，退出码为 1；
  不会因为最后一个 group 超时而让前面已经发现的问题消失。
- 若 provider 不支持 `seed`（如部分本地模型），日志会给出一次性警告，此时可
  通过 `review.seed = false` 关闭 seed 发送，或整体关闭 `review.deterministic = false`；
- 审查提示词内置两条核心原则（精确优先于召回、不报 gofmt/go vet 能查的
  静态问题）和一份精简 Go 专项清单（diff 含 `.go` 文件时注入），
  `review.rules` 可追加项目自定义规则；
- 问题条数超过 `review.notify_max_findings`（默认 5）时，通知只显示各严重度
  （high / medium / low）的摘要，完整报告写入 `review.report_path`
  （默认 `.git/stai-review.md`），通知中附有文件路径；
- 无问题时通知显示「OK 未发现问题」；
- review 可用 `review.base_url` / `review.model` 单独指定更强的模型
  （gen 继续用本地快模型），见配置表。

等价命令行：`stai review`；`stai review -strict` 本次运行按严格模式处理
（发现高危问题退出码为 1，可用于脚本）。

`stai review` 还支持：

- `-format json [-output result.json]`：输出结构化结果 `{"complete":bool,"error":string,"findings":[...]}`，供 CI / MCP / 脚本消费；finding 可带可选 `patch`，原有 `complete` / `error` / `severity` / `location` / `message` / `suggested_fix` 仍在。指定 `-output` 时文件存 JSON、stdout 只打印一行摘要；
- `-rev <sha|range>`：审查指定历史提交（兼容根提交）或提交区间（如 `HEAD~3..HEAD`），不覆盖 `.git/stai-review-fixes.json`；
- `-resume <id>`：group 失败中断后，会话进度会记录在 `.git/stai-review-sessions.jsonl`（7 天 TTL），失败提示会给出 8 位短 ID，重跑时只审查剩余分组；
- `-no-cache`、`-no-validate-locations`：单次跳过缓存 / 定位校验；
- **本地密钥扫描与脱敏**：默认开启 `[security] redact_secrets = true`，发往 LLM 前本地脱敏 AWS/GitHub/OpenAI/Slack/私钥/数据库凭证等常见敏感串，并在审查 diff 新增行命中时直接产出确定性 `[HIGH]` 告警（无需依赖模型）。
- **只读工具多轮审查**：默认 `review.agent = true`。`stai review` / `review-branch` / `review -rev` 在支持 OpenAI 兼容 `tools` 的模型上可调用 `file_read`、`file_read_diff`、`file_find`、`code_search`。暂存审查读 index，分支审查读 HEAD，`-rev` 读对应提交树，不回退到可能含未暂存改动的工作区。`review.agent = false` 或 provider 拒绝 tools 时回退单轮审查。`pre-commit` / `pre-push` 钩子始终单轮。

### 分支级辅助（M3-A/B/C）

#### PR 描述生成（M3-A）

执行 **动作 → 自定义操作 → AI 生成 PR 描述**（或按 ⌥P）：

- 读取当前分支相对于 `pre_push.base_ref`（默认 `origin/main`）的 diff；
- 自动查找仓库的 PR 模板（`.github/pull_request_template.md`、`.gitlab/merge_request_templates/Default.md` 等，也可在 `[pr] template_path` 显式指定），若存在则保留模板小节标题与检查项并按改动填充，未找到模板时使用默认的 `## 摘要` / `## 主要改动` 结构；
- **一次模型调用**同时产出 PR 标题与描述：剪贴板放入"标题行 + 空行 + 描述正文"整块，系统通知副标题即标题行；
- 标题按 Conventional Commits 校验（不合规自动重试），贴到 GitHub/GitLab 时第一行剪进标题栏、其余粘进正文即可。

等价命令行：`stai pr`。只想要一行标题时用 `stai pr-title`。

#### 分支审查（M3-B）

执行 **动作 → 自定义操作 → AI 审查分支**（菜单触发，无默认快捷键）：

- 审查范围是当前分支相对于 `pre_push.base_ref` 的全部 diff；
- 其他行为与 `stai review` 一致：报告、通知、报告文件、严重度汇总。

等价命令行：`stai review-branch`；`stai review-branch -strict` 本次严格模式。
补丁清单与 `stai review` 共用 `.git/stai-review-fixes.json`；来源为 `review-branch` 时，
`apply-fixes` 只改工作区，不自动 `git add`。

`pre_push.strict = true` 时，`git push` 会自动触发分支审查：发现 **high**
级问题则阻断 push，其余情况放行。默认关闭；AI 故障或解析失败绝不阻断 push。
绕过方式：`STAI_DISABLE=1 git push ...` 或 `git push --no-verify`。

#### 采纳审查补丁

有 TTY 时，在审查之后运行 `stai apply-fixes`（可加仓库路径；`stai apply-fixes --dry-run` 只检查和预览）：

- `a` 采纳当前条：来源是 `review` 时写入工作区并 `git add` 受影响路径；来源是 `review-branch` 时只改工作区；
- `s` 跳过当前条；`p` 再看一次预览，不写文件；`q` 结束，已按 `a` 采纳的保留；
- 没有 TTY 时不静默写入，打印原因并退出 1。本切片不为 `apply-fixes` 打开 Terminal，也不注册新的 SourceTree 动作。没有 `--all` / `--yes`。

#### stash 信息生成（M3-C）

执行 **动作 → 自定义操作 → AI 生成 stash 信息**（菜单触发）：

- 读取工作树相对于 HEAD 的改动（staged + unstaged 的已跟踪文件），生成一行简短描述；
- 复制到剪贴板，贴到 SourceTree 的 Stash 弹窗消息框即可。

等价命令行：`stai stash-msg`。

#### PR 标题生成（M3-C）

执行 **动作 → 自定义操作 → AI 生成 PR 标题**：

- 读取当前分支相对于 `pre_push.base_ref` 的 diff；
- 生成一行 Conventional Commits 风格的 PR 标题，复制到剪贴板；
- 贴到 GitHub/GitLab PR 标题栏即可。

等价命令行：`stai pr-title`。

#### 文件与历史提交解释（M3-C）

在 SourceTree 中选中一个文件（一次只选一个文件），执行 **动作 → 自定义操作 → AI 解释选中文件**，或在提交日志中右键一个提交执行 **AI 解释选中提交**：

- 解释文件：读取选中文件内容，用 2-5 句话解释其职责、关键结构和注意事项；
- 解释提交：读取指定提交的元数据与 diff，概括改动意图、主要变更点与潜在影响；
- 结果复制到剪贴板，终端交互运行时支持流式输出。

等价命令行：`stai explain <file>`、`stai explain -commit <sha>`。

#### 代码考古（`stai why`）

```bash
stai why internal/ai/review.go:120,160
stai why -limit 15 cmd/stai/mcp.go:40
```

- 基于 `git log -L` 追踪目标文件行号范围的演化历史，总结最初引入原因、关键演进节点与当前实现背后的上下文；
- 结果支持流式输出并复制到剪贴板。

#### 仓库交互式 AI 对话（`stai` / `stai chat`）

```bash
stai                        # 默认命令：对当前 git 仓库直接进入交互对话
stai /path/to/repo          # 指定本机 git 仓库路径（非 git 仓库将直接报错退出）
stai -model gpt-5.4 -effort high  # 单次覆盖对话模型与思考强度
stai --help                 # 查看全部子命令、示例与配置说明
```

- 基于 Charm Bubble Tea 全屏 TUI（3D 渐变 `STAI` Banner、通栏蓝/紫/黄三色上下分割线、底部固定无框输入区与常驻状态栏）：同时支持鼠标滚轮滚动与左键拖选自动复制（兼容中文双宽字符与 ANSI 色彩），启动时自动加载仓库实时状态快照（当前分支、ahead/behind、`status`、最近 20 条提交、分支、stash 与 `reflog`）；
- 消息头展示完整元数据：`you` 靠右带发送时间、`stai` 靠左带模型/思考强度/响应时间/耗时/token 数、`!git` 靠右带执行时间/耗时/状态；AI 回复附带 `[1]`、`[2]` 可执行命令编号清单；
- 输入 `/` 弹出按使用频率持久排序的双语指令补全面板，输入 `/run ` 弹出带编号的建议命令选择器；
- `/model [name] [effort]` 支持交互两步切换模型与思考强度并跨会话记忆（存 `~/.config/stai/chat-state.json`，不改动 `config.toml` 默认模型；`/effort` 可单独调思考强度，`off` 不发送 `reasoning_effort` 字段）；
- `/settings`（别名 `/config`）交互查看/修改 `~/.config/stai/config.toml`（每项附带中文/英文用途说明、保留全部注释与行尾注释、原子写入 `0600` 权限并立即生效）；
- `!git <args...>` 在目标仓库直接执行 git 命令（不经过 shell 防注入；高危命令强制 `[y/N]` 二次确认；交互式子命令如 `commit`/`commit -e`/`rebase -i`/`add -p` 自动移交 TTY；执行输出限幅脱敏后回灌对话并刷新快照）；
- 常用斜杠指令支持习惯别名：`/run`（`/exec`、`/execute`）、`/copy`（`/cp`、`/yank` 一键复制最近回复/第 n 条命令/git 输出）、`/effort`（`/think`、`/reasoning`）、`/diff`（`/changes`）、`/show <sha>`、`/refresh`（`/reload`）、`/clear`（`/reset`）、`/help`（`/?`）、`/exit`（`/quit`、`/q`）。

#### 分支 squash 信息生成（`stai squash-msg`）

```bash
stai squash-msg                  # 对比 pre_push.base_ref（默认 origin/main）
stai squash-msg -base main       # 指定对比基线
```

- 读取当前分支相对基准分支的所有提交记录与合并总 diff，生成一条符合 Conventional Commits 规范的干净提交信息，适用于合入前的 `git rebase -i` / PR Squash Merge；
- 复制到剪贴板，不修改 git 历史。

#### commit 拆分建议（M3-C）

执行 **动作 → 自定义操作 → AI 拆分 commit 建议**：

- 读取暂存区 diff，给出拆分为多个逻辑 commit 的建议；
- 每个建议 commit 包含文件列表，复制到剪贴板。

等价命令行：`stai split`。

#### changelog 生成（M3-C）

执行 **动作 → 自定义操作 → AI 生成 changelog**：

- 默认读取最近标签（`git describe --tags --abbrev=0`）到 HEAD 的提交历史；
- 生成分类 markdown changelog，复制到剪贴板；
- 手动指定范围：`stai changelog v1.0.0`。

`review.strict = true`（全局或仓库配置）时，每次 `git commit` 前都会审查暂存区：

- 发现 **high** 级问题 → 提交被阻断，报告显示在提交输出里；
- 无高危问题、模型调用失败或输出无法解析 → 一律放行（AI 故障绝不阻断提交）；
- 绕过方式：`STAI_DISABLE=1 git commit ...` 或 `git commit --no-verify`。

默认关闭。建议先用建议模式（⌥R / `stai review`）观察一段时间，确认模型在你
的项目上误报率可接受后再开启。

> 提示：审查质量取决于模型能力。建议 gen 用本地小模型（秒级），review 用
> `review.model` 指向更强的模型；纯本地小模型时把 `review.group_max_lines`
> 调小（如 50）可进一步提高召回，代价是串行调用次数变多、耗时变长。
> review-branch 同样继承 `review.*` 的模型与阈值配置。

临时禁用钩子（不卸载）：`STAI_DISABLE=1 git commit ...` 或 `STAI_DISABLE=1 git push ...`

## 配置

配置按以下顺序合并，后者覆盖前者：

1. 内置默认值
2. 全局配置 `~/.config/stai/config.toml`
3. 仓库配置 `.stai.toml`（位于仓库根目录，可提交进库，用于团队共享约定）
4. 环境变量（最高优先级，可用于临时覆盖）

全局配置 `~/.config/stai/config.toml` 中的每一项都有默认值，未写出的项使用下表的默认值。
可以直接复制以下示例作为起点：

```toml
[global]
lang = "zh-CN"            # 界面与 AI 输出语言："zh-CN" 或 "en"
ignore_patterns = [       # diff 默认排除的噪声文件；设为 [] 可关闭默认排除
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
concurrency = 4                                  # 多组审查的并发数；远端 provider 有效，本地单 GPU 会排队，1 = 串行
suggest_fixes = true                             # 为每条问题请求模型给出修改建议
deterministic = true                             # 基于 diff+配置生成确定性 seed 并启用结果缓存
seed = true                                      # 在请求中发送 seed（需 provider 支持）
cache = true                                     # 启用 .git/stai-review-cache.jsonl 本地结果缓存
# rules = ["所有新函数的错误必须 logf 或向上返回"]  # 项目附加审查规则
# base_url = "" / api_key = "" / model = ""        # review 专用模型，留空继承 [provider]
# temperature = 1                                  # 模型只接受 temperature=1 时设置（如部分推理模型），缺省继承 [provider]

[hook]
timeout_seconds = 120

[chat]
# model = ""              # stai chat 专用默认模型（留空继承 provider.model；/model 切换记忆在 chat-state.json）
# temperature = 0.2       # 留空继承 provider.temperature
# max_history = 20        # 对话历史最大保留轮数

[pre_push]
base_ref = "origin/main"  # PR 描述、分支 review、pre-push hook 的比较基线
strict = false            # true 时 git push 前审查分支 diff，发现 high 则阻断

[pr]
# template_path = ""      # 自定义 PR 模板路径（相对仓库根）；留空自动查找 .github/pull_request_template.md 等

[security]
redact_secrets = true     # 发往 LLM 前本地扫描并脱敏密钥/私钥，并在 review 中报 [HIGH]
# allow_patterns = []     # 放行的测试/占位密钥正则列表

[notify]
title    = "stai"
subtitle = ""  # 留空则随 lang 自动选择中英文默认文案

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

各项说明：

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `global.lang` | `zh-CN` | 界面文案、通知与 AI 产出的语言，严格只支持 `zh-CN` 或 `en`；非法值回退 `zh-CN` 并告警一次 |
| `provider.base_url` | `http://localhost:11434/v1` | OpenAI 兼容接口地址（Ollama、LM Studio、网关均可） |
| `provider.api_key` | `""` | 接口密钥，本地模型留空 |
| `provider.model` | `qwen2.5-coder:7b` | 模型名称 |
| `provider.timeout_seconds` | `120` | 单次模型请求/每个 review group 的超时（秒）；review 的每个 group 独立计时，多个 group 不会共享一个全局倒计时 |
| `provider.temperature` | `0` | 请求 temperature，`0` 为确定性输出；个别模型只接受 `1` |
| `commit.style` | `conventional` | 目前只支持 `conventional`，其他值会报错 |
| `commit.types` | `feat` … `ci`（共 10 种） | 允许的 type；不在列表中的输出会被重试，仍不合规则报错 |
| `commit.subject_max` | `50` | 概要字数上限（提示给模型） |
| `commit.body_min_lines` | `100` | 改动行数超过该值时才写 body |
| `commit.body_min_files` | `3` | 涉及文件数超过该值时才写 body |
| `commit.body_max_items` | `5` | body 最多条目数 |
| `commit.max_diff_chars` | `60000` | 超过该长度的 diff 会被截断后再发送 |
| `commit.retries` | `1` | 输出不合规时的重试次数 |
| `review.strict` | `false` | `true` 时 pre-commit 发现高危问题才阻断（详见「严格模式」） |
| `review.notify_max_findings` | `5` | 问题条数超过该值时，通知只给摘要，全文写入报告文件 |
| `review.report_path` | `.git/stai-review.md` | 完整报告文件路径（相对仓库根目录） |
| `review.group_max_lines` | `100` | 变更行数超过该值时按文件分组审查后合并（借鉴 open-code-review 的分组阈值） |
| `review.concurrency` | `4` | 多组审查的并发数；远端 provider 按并发数缩短墙钟时间，本地单 GPU 会排队，`1` = 串行 |
| `review.suggest_fixes` | `true` | `true` 时请求模型为每条问题给出具体修改建议，显示在 stdout 与报告文件中；通知仍只显示摘要，避免过长 |
| `review.deterministic` | `true` | `true` 时基于 diff+配置生成确定性 seed 并启用结果缓存，让重复 review 结果一致 |
| `review.seed` | `true` | `true` 时在请求中发送 `seed`；provider 不支持时可设为 `false` |
| `review.cache` | `true` | `true` 时启用 `.git/stai-review-cache.jsonl` 本地结果缓存 |
| `review.validate_locations` | `true` | 校验 findings 的文件/行号确实出现在本次 diff 中，丢弃漂移的 location；单次关闭用 `stai review -no-validate-locations` |
| `review.bundle` | `true` | 智能分块：同目录、本地化后缀（`_en`/`_zh`）、测试/平台后缀的相关文件优先分到同一审查组（借鉴 open-code-review 的 smart bundling） |
| `review.agent` | `true` | 交互式审查启用只读工具多轮循环；`false` 时回到单轮 diff 审查。钩子不受此开关影响，始终单轮 |
| `review.max_tool_rounds` | `16` | 每组审查最多工具轮数；触顶后要求模型基于已收集上下文给出最终 findings |
| `review.rules` | `[]` | 项目附加审查规则，原样注入审查提示词 |
| `[[review.rule]]` | （无） | 按路径追加规则：`include`/`exclude` 为 glob（无 `/` 时同时匹配文件名），命中的文件在全局 rules 之外额外收到该组 rules |
| `review.base_url` / `review.api_key` / `review.model` | 继承 `[provider]` | review 专用模型覆盖，留空继承全局；可让 review 用大模型、gen 用本地快模型 |
| `review.temperature` | 继承 `provider.temperature` | 仅当 review 模型对 temperature 有限制时设置（如只接受 `1` 的推理模型） |
| `hook.timeout_seconds` | `120` | 钩子的总超时（秒），对 `prepare-commit-msg`、`pre-commit`、`pre-push` 都生效 |
| `chat.model` | 继承 `provider.model` | `stai chat` 的默认模型（优先级低于 `-model`、`STAI_MODEL` 与 `chat-state.json` 上次记忆） |
| `chat.temperature` | 继承 `provider.temperature` | `stai chat` 独立采样温度 |
| `chat.max_history` | `20` | `stai chat` 滑动保留的最大对话轮数 |
| `pre_push.base_ref` | `"origin/main"` | PR 描述、分支 review、squash-msg、pre-push hook 的比较基线 |
| `pre_push.strict` | `false` | `true` 时 `git push` 前自动审查分支 diff，发现 high 则阻断 push |
| `pr.template_path` | `""` | 显式指定 PR 模板路径（相对仓库根，强制校验不越出仓库）；留空则自动探测常见 GitHub/GitLab 模板 |
| `security.redact_secrets` | `true` | 发往 LLM 前本地扫描并脱敏硬编码密钥/私钥，并在 review 新增行命中时直接产出 `[HIGH]` 告警 |
| `security.allow_patterns` | `[]` | 放行的测试/占位密钥正则列表（加载配置时预校验合法性） |
| `notify.title` | `stai` | 系统通知标题 |
| `notify.subtitle` | `""`（空 = 随 `lang` 自动选择中英文默认文案） | 生成提交信息的通知副标题 |
| `sourcetree.action_caption` | `AI 生成提交信息` | 生成提交信息动作的菜单名，修改后需重新执行 `stai install` |
| `sourcetree.shortcut_key_code` | `5` | 快捷键键码，`5` 为 G |
| `sourcetree.shortcut_modifiers` | `524288` | 修饰键，`524288` 为 Option (⌥) |
| `sourcetree.shortcut_display` | `⌥G` | 快捷键显示文本 |
| `sourcetree.review_action_caption` | `AI 审查改动` | 审查动作的菜单名，修改后需重新执行 `stai install` |
| `sourcetree.review_shortcut_key_code` | `15` | 审查快捷键键码，`15` 为 R |
| `sourcetree.review_shortcut_modifiers` | `524288` | 修饰键，`524288` 为 Option (⌥) |
| `sourcetree.review_shortcut_display` | `⌥R` | 审查快捷键显示文本 |
| `sourcetree.pr_action_caption` | `AI 生成 PR 描述` | PR 描述动作的菜单名 |
| `sourcetree.pr_shortcut_key_code` | `35` | PR 快捷键键码，`35` 为 P |
| `sourcetree.pr_shortcut_modifiers` | `524288` | 修饰键，`524288` 为 Option (⌥) |
| `sourcetree.pr_shortcut_display` | `⌥P` | PR 快捷键显示文本 |
| `sourcetree.review_branch_action_caption` | `AI 审查分支` | 分支审查动作的菜单名 |
| `sourcetree.stash_msg_action_caption` | `AI 生成 stash 信息` | stash 信息动作的菜单名 |
| `sourcetree.pr_title_action_caption` | `AI 生成 PR 标题` | PR 标题动作的菜单名 |
| `sourcetree.explain_action_caption` | `AI 解释选中文件` | 文件解释动作的菜单名 |
| `sourcetree.explain_commit_action_caption` | `AI 解释选中提交` | 历史提交解释动作（日志右键 `$SHA`）的菜单名 |
| `sourcetree.review_commit_action_caption` | `AI 审查选中提交` | 历史提交审查动作（日志右键 `$SHA`）的菜单名 |
| `sourcetree.split_action_caption` | `AI 拆分 commit 建议` | commit 拆分建议动作的菜单名 |
| `sourcetree.changelog_action_caption` | `AI 生成 changelog` | changelog 动作的菜单名 |
| `log.path` | `~/Library/Logs/stai.log` | 诊断日志路径，记录每次 `gen` / `review` / `pr` / 钩子的运行情况和剪贴板结果 |
仓库级 `.stai.toml` 使用相同结构，只写需要覆盖的字段即可。

### 环境变量

| 变量 | 作用 |
| --- | --- |
| `STAI_BASE_URL` | 覆盖 `provider.base_url` |
| `STAI_API_KEY` | 覆盖 `provider.api_key` |
| `STAI_MODEL` | 覆盖 `provider.model` |
| `STAI_LANG` | 覆盖 `global.lang`（`zh-CN` 或 `en`） |
| `STAI_REDACT_SECRETS` | 覆盖 `security.redact_secrets`（`0`/`false` 可单次关闭密钥脱敏） |
| `STAI_DISABLE` | 非空时钩子直接放行，不生成信息 |
| `NO_COLOR` | 非空时关闭 usage、wizard、doctor 的 ANSI 颜色 |


## 开发

```bash
go build ./...                 # 构建
go test ./...                  # 测试
go run ./cmd/stai help         # 查看命令帮助
```

## 目录结构

```
cmd/stai/            CLI 入口与子命令（gen / hook / review / review-branch / apply-fixes / pr / pr-title / stash-msg / explain / why / split / squash-msg / changelog / mergetool / install / uninstall / config / doctor / mcp）
internal/ai          OpenAI 兼容接口客户端、提交信息/PR 描述/PR 标题/stash 信息/文件与提交解释/代码考古/拆分建议/squash 信息/changelog 生成、提交前/分支/历史审查、冲突块建议、review 缓存与会话
internal/applyfixes  审查补丁解析、路径安全校验、清单管理与交互式逐条采纳
internal/config      分层配置加载
internal/git         git 命令封装（暂存区/分支/工作树/历史区间 diff、PR 模板自动发现、git show、git log -L、标签、钩子路径）
internal/i18n        CLI 文案中英对照表与语言切换
internal/mergetool   文本冲突解析、非文本冲突分类拦截与逐块交互会话
internal/redact      发往 LLM 前的本地密钥扫描、脱敏替换与 diff 新增行确定性检测
docs/                设计说明（design.md）与切片验收记录（proofs/）
```

## 安全

安全设计与加固说明（配置文件权限、路径校验、威胁模型）见 [SECURITY.md](SECURITY.md)。

## MCP Server

`stai mcp` 以 stdio JSON-RPC 暴露 4 个严格**只读**工具（绝不修改工作区、暂存区或补丁清单，均自动加载目标仓库的 `.stai.toml` 并执行本地密钥脱敏），供 Claude Code、Cursor 等 MCP 客户端调用：

- `review_diff`：审查 `diff` 文本或 `repo_dir`（暂存区或 `base_ref` 分支 diff），支持 `no_cache`、`no_validate_locations`，返回 `{complete, error, findings[]}`。仅当工具自己从仓库取出 staged / `base_ref` diff 时才可能走只读工具循环；调用方传入自定义 `diff` 时保持单轮；
- `generate_commit_message`：从 `diff` 或 `repo_dir` 暂存改动生成 Conventional Commits 提交信息，返回 `{message}`；
- `generate_pr_description`：从 `diff` 或 `repo_dir` 相对 `base_ref` 的分支改动生成 PR 标题与正文（自动按仓库 PR 模板填充），返回 `{title, body, template_path?}`；
- `explain_file`：解释仓库内的单个文件（强制校验路径与符号链接不越出仓库根目录），返回 `{file, explanation}`。

> 提示：CLI 模式下 `review` / `review-branch` 支持 `-stats` 在 stderr 输出请求次数、token 消耗与耗时，并在交互终端自动显示分组进度；`explain` / `why` / `split` / `changelog` 在交互终端支持 SSE 流式输出；剪贴板与通知已支持 macOS / Linux / Windows；`./install.sh` 优先下载预编译二进制并校验 SHA-256（加 `--from-source` 可强制走 `go install`）。

## 路线图

- **M1 — commit 信息生成**（已完成）：`stai gen`（生成并复制）、`stai hook prepare-commit-msg`（命令行空 message 文件兜底）、`stai install`。
  验收标准：在 SourceTree 中全流程跑通，不离开 GUI。
- **M2 — 提交前 review**（已完成）：`stai review`（自定义操作 ⌥R，建议模式）+
  `stai hook pre-commit`（严格模式开关 `review.strict`）+ `stai uninstall`。
  验收标准：SourceTree 中 ⌥R 出报告；strict 模式下高危问题阻断提交，AI 故障不阻断。
- **M3-A/B/C — 分支级辅助**（已完成）：`stai pr`（PR 描述）、`stai pr-title`（PR 标题）、`stai review-branch` /
  `stai hook pre-push`（分支 review）、`stai stash-msg`（stash 信息）、`stai explain`（文件解释）、
  `stai split`（commit 拆分建议）、`stai changelog`（changelog 生成）。
  验收标准：SourceTree 中 ⌥P 生成 PR 描述；review-branch 动作/钩子在分支 diff 上复用 M2 的审查能力；
  新增动作均通过剪贴板交付结果，不切换窗口焦点。
- **文本冲突合并协助**（已完成）：`stai mergetool` 接入 `git config mergetool`，
  逐文本冲突块提供「解释 + 推荐 + 预览 + 按键选择后写入」的交互界面，macOS 无 TTY 时通过 Terminal.app 回传退出码。
- **审查补丁采纳**（已完成）：`stai review` / `stai review-branch` 产出可采纳统一 diff 预览与清单，
  `stai apply-fixes` 逐条检查与预览，仅在按 `a` 后写入工作区。
- **安全、历史分析与只读 MCP 工具**（已完成）：发往 LLM 前的本地密钥脱敏与 review 确定性告警（`internal/redact`）、`stai pr` 仓库 PR 模板自动填充、`stai review -rev` / `stai explain -commit`（含 SourceTree 日志 `$SHA` 右键菜单）、`stai why` 代码考古、`stai squash-msg` 合入前 squash 信息生成，以及 4 个只读 MCP 工具（`review_diff`、`generate_commit_message`、`generate_pr_description`、`explain_file`）。
- **review agent 工具调用（第一阶段）**（已完成）：交互式审查与符合条件的 MCP `review_diff` 默认启用四个只读工具的多轮循环；钩子仍单轮。
- **后续切片**（规划顺序见 [docs/design.md](docs/design.md)）：`split --apply` → `auto_apply` → 非文本冲突处理。

## 变更记录与贡献

- 变更日志见 [CHANGELOG.md](CHANGELOG.md)；
- 开发约定、测试与安全红线见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
