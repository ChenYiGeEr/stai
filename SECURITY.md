# stai 安全说明 / Security Notes

stai 是一个本地 git 工作流的 AI 伴侣工具。设计上坚持“最小权限、失败安全、默认安全”。
stai is a local git-workflow companion. It follows least-privilege, fail-safe defaults and secure-by-default settings.

## 威胁模型 / Threat model

| 边界 / Boundary | 描述 / Description | 缓解 / Mitigation |
|---|---|---|
| Git → stai | diff 内容可能包含恶意文本 | 不执行 diff 内容；只解析为文本后发送给模型 |
| stai → LLM API | 通过 HTTPS 调用外部模型 | 强制 TLS；不跳过证书校验；API key 不落日志 |
| 模型 → stai | LLM 返回的 location/file 路径可能越权 | 定位校验只接受在仓库根目录内、且出现在本次 diff 中的文件（见 review 定位校验） |
| 配置文件 | 含有 API key | 写入时强制 `0600`；读时若权限过宽则告警，并建议 `chmod 600` |
| 外部命令 | 只允许调用 `git`，且使用固定子命令和 `--` 分隔，避免 flag injection |

## 已实现的加固 / Implemented hardening

- 全局配置文件写入和备份时强制 `chmod 0600`。
- 读配置时若权限过宽，在 `stai doctor` 和普通命令输出中告警。
- 与 provider 通信使用 HTTPS，`net/http` 默认 TLS 1.2+，不设置 `InsecureSkipVerify`。
- API key 支持 `STAI_API_KEY` 环境变量，避免写入文件；若写入文件则文件权限为 `0600`。
- 诊断日志不会记录 API key 或完整 Authorization header。
- review 定位校验会拒绝指向仓库外或不在本次 diff 中的文件路径。

## 未实现 / Not implemented

- 未引入依赖漏洞扫描（govulncheck、Dependabot）。
- 未提供本地 web viewer，因此没有相关 HTTP 安全边界（Host allowlist、CSP 等）。
- 模型建议不得自动写入；只有用户明确选择后才写入。2026-11-12 文本冲突 mergetool 切片仅在 `a` / `o` / `t` / `e`（或编辑器保存）之后写 `$MERGED`。`apply-fixes` 已实现：只有用户在 `stai apply-fixes` 里对某一条按 `a` 之后才写入该条。`auto_apply` 仍默认关闭，2026-12-01 审查补丁切片不实现；若配置里出现该键，必须忽略。`split --apply` 仍留待后续切片，仍须用户明确选择。
- Model suggestions are not written automatically; they are written only after an explicit user choice. The 2026-11-12 text-conflict mergetool slice writes `$MERGED` only after `a`, `o`, `t`, or `e` (or an editor save). `apply-fixes` is implemented: a patch is written only after the user presses `a` for that entry in `stai apply-fixes`. `auto_apply` stays off by default and is not implemented in the 2026-12-01 review-patches slice; if the key appears in config it is ignored. `split --apply` remains for a later slice and still requires an explicit user choice.
- 生成类结果仍走剪贴板加通知。钩子只建议，绝不自动改文件或拆分提交，也不得调用 `apply-fixes`。AI 故障不阻断提交或推送。2026-11-12 切片不把 mergetool 接到任何钩子上。
- Generated results still go to the clipboard plus a notification. Hooks only advise: they never change files or split commits on their own, and they must not call `apply-fixes`. An AI failure does not block commit or push. The 2026-11-12 slice does not hook mergetool into any git hook.

## 报告问题 / Reporting issues

请在 GitHub Issues 中报告安全问题，避免在公开 issue 里粘贴 API key 或完整日志。
Please report security issues via GitHub Issues and avoid pasting API keys or full logs publicly.
