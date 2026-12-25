# stai 安全说明 / Security Notes

stai 是一个本地 git 工作流的 AI 伴侣工具。设计上坚持“最小权限、失败安全、默认安全”。
stai is a local git-workflow companion. It follows least-privilege, fail-safe defaults and secure-by-default settings.

## 威胁模型 / Threat model

| 边界 / Boundary | 描述 / Description | 缓解 / Mitigation |
|---|---|---|
| Git → stai | diff 内容可能包含恶意文本 | 不执行 diff 内容；只解析为文本并在发送给模型前用 `<untrusted_*>` 数据定界符隔离、附加防 Prompt Injection 系统约束 |
| stai → LLM API | 通过 HTTPS 调用外部模型 | 强制 TLS；不跳过证书校验；API key 不落日志；默认开启本地密钥扫描与脱敏（`[security] redact_secrets = true`），避免硬编码凭据外泄 |
| 模型 → stai | LLM 返回的 location/file 路径可能越权 | 定位校验只接受在仓库根目录内、且出现在本次 diff 中的文件（见 review 定位校验） |
| 配置文件 | 含有 API key | 写入时强制 `0600`；读时若权限过宽则告警，并建议 `chmod 600` |
| 外部命令 | 参数注入或越权读取 | 只允许调用 `git` 等固定子命令并用 `--` 分隔，拒绝以 `-` 开头的 ref/文件路径；`stai chat` 的 `!git` 不经 shell 解析（拒绝 `; \| && > < $()`），对破坏性操作（`reset --hard`、`push -f`、`clean -f`、`branch -D`、`checkout --/-f`、`switch --discard-changes/-f`、`restore`、`rebase`）以及全局覆盖参数（`-c`/`--config-env`/`-C`/`--git-dir`/`--work-tree`）强制 `[y/N]` 二次确认；PR 模板与 `explain`/`why`/`explain_file` 均强制仓库内路径与符号链接校验 |

## 已实现的加固 / Implemented hardening

- 全局配置文件写入和备份时强制 `chmod 0600`。
- 读配置时若权限过宽，在 `stai doctor` 和普通命令输出中告警。
- 与 provider 通信使用 HTTPS，`net/http` 默认 TLS 1.2+，不设置 `InsecureSkipVerify`。
- API key 支持 `STAI_API_KEY` 环境变量，避免写入文件；若写入文件则文件权限为 `0600`。
- 诊断日志不会记录 API key 或完整 Authorization header。
- review 定位校验会拒绝指向仓库外或不在本次 diff 中的文件路径。
- 交互式 review agent 的四个工具（`file_read`、`file_read_diff`、`file_find`、`code_search`）全部只读，限制在选定 git 快照与仓库根内，拒绝越界路径、符号链接、非普通文件与非 UTF-8 内容；单文件上限 2 MiB，工具结果回灌前脱敏并封顶 32 KiB。钩子审查不启用这些工具。
- Interactive review-agent tools (`file_read`, `file_read_diff`, `file_find`, `code_search`) are read-only, confined to the selected git snapshot and repository root, and reject escaping paths, symlinks, non-regular files, and non-UTF-8 content. Files larger than 2 MiB fail. Tool results are redacted and capped at 32 KiB before reinjection. Hook reviews do not enable these tools.
- 发往 LLM 前默认执行本地密钥扫描与脱敏（AWS/GitHub/GitLab/OpenAI/Slack/Stripe/私钥/数据库凭证等），并在 review diff 新增行命中时直接产出确定性 `[HIGH]` 告警（`internal/redact`）。
- 所有发往 LLM 的仓库内容（diff、文件、提交历史、PR 模板）均用 `<untrusted_*>` 定界符包裹（并转义闭合标签），配合系统提示词防 Prompt Injection 规则。
- `stai mcp` 暴露的 4 个工具（`review_diff`、`generate_commit_message`、`generate_pr_description`、`explain_file`）全部严格只读；`explain_file` 额外校验普通文件（防 FIFO/设备阻塞）、2MiB 读取上限与 UTF-8 合法性，以及符号链接仓库包含性。`review_diff` 在自取 staged / `base_ref` diff 时可走只读 review 工具循环；调用方传入自定义 `diff` 时不检索仓库。
- review 缓存与断点续审会话文件采用仓库独立密钥的 HMAC-SHA256 验签，防止本地篡改。
- `stai chat` 的 `/model`、`/effort` 与指令频率记忆存储在 `~/.config/stai/chat-state.json`（强制 `0600` 原子写入），与 `config.toml` 解耦；`/settings` 仅更新本机全局 `~/.config/stai/config.toml`（保留注释与行尾注释、校验合法性后原子替换、保持 `0600` 权限），绝不修改团队共享的 `.stai.toml`。
- `!git` 捕获输出设有 512 KiB 内存上限，回灌给模型前再按 4000 字节截断并执行本地密钥脱敏。
- GitHub Actions CI 已集成 `govulncheck` 漏洞扫描与 `staticcheck` 静态检查。

## 未实现 / Not implemented

- 未提供本地 web viewer，因此没有相关 HTTP 安全边界（Host allowlist、CSP 等）。
- 模型建议不得自动写入；只有用户明确选择后才写入。2026-11-12 文本冲突 mergetool 切片仅在 `a` / `o` / `t` / `e`（或编辑器保存）之后写 `$MERGED`。`apply-fixes` 已实现：只有用户在 `stai apply-fixes` 里对某一条按 `a` 之后才写入该条。`auto_apply` 仍默认关闭，2026-12-01 审查补丁切片不实现；若配置里出现该键，必须忽略。`split --apply` 仍留待后续切片，仍须用户明确选择。
- Model suggestions are not written automatically; they are written only after an explicit user choice. The 2026-11-12 text-conflict mergetool slice writes `$MERGED` only after `a`, `o`, `t`, or `e` (or an editor save). `apply-fixes` is implemented: a patch is written only after the user presses `a` for that entry in `stai apply-fixes`. `auto_apply` stays off by default and is not implemented in the 2026-12-01 review-patches slice; if the key appears in config it is ignored. `split --apply` remains for a later slice and still requires an explicit user choice.
- 生成类结果仍走剪贴板加通知。钩子只建议，绝不自动改文件或拆分提交，也不得调用 `apply-fixes`。AI 故障不阻断提交或推送。2026-11-12 切片不把 mergetool 接到任何钩子上。
- Generated results still go to the clipboard plus a notification. Hooks only advise: they never change files or split commits on their own, and they must not call `apply-fixes`. An AI failure does not block commit or push. The 2026-11-12 slice does not hook mergetool into any git hook.

## 报告问题 / Reporting issues

请在 GitHub Issues 中报告安全问题，避免在公开 issue 里粘贴 API key 或完整日志。
Please report security issues via GitHub Issues and avoid pasting API keys or full logs publicly.
