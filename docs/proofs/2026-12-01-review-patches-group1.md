# 第 1 组 Proof：审查补丁 apply-fixes

切片：`stai 绑定切片 2026-12-01：审查补丁`。所有者于 2026-12-01 17:22（Asia/Shanghai）批准。本文件记录解锁顺序第 1 组：AC-2、AC-3、AC-4。AC-1 在同一分支的后续提交里实现，见 `docs/proofs/2026-12-01-review-patches-ac1.md`。这仍不是整份切片的官方 QA PASS。

命令：`stai apply-fixes [repo]` 与 `stai apply-fixes --dry-run`。按键为 `a` `s` `p` `q`。清单路径是仓库内 `.git/stai-review-fixes.json`（测试写到临时仓库的 git 目录，不提交这个路径）。`a` 才写入当前条。来源 `review` 写入工作区并 `git add` 受影响路径。来源 `review-branch` 只改工作区。`s`、`q`、`--dry-run` 不写当前条。`q` 之前已经按 `a` 的保留。`git apply --check` 失败、路径在仓库外、或不在本次审查 diff 中：跳过该条，打印原因，后面的条目继续，不留半应用的文件。

AC-1 不在本组。`stai review` / `stai review-branch` 还不会写清单。下面每个 fixture 自己写入一份符合切片的清单来驱动 `apply-fixes`。配置里的 `auto_apply` 不读取。没有 `--all` / `--yes`。stdin 不是 TTY 时打印原因并退出 1，不写仓库，也不打开 Terminal.app。钩子、MCP、`install` 和 mergetool 都不调用本命令。

这不是本组或本切片的官方 QA PASS。

## 怎么跑

```bash
go test ./internal/applyfixes/ ./cmd/stai/ ./internal/i18n/
```

本环境用 Go 1.26.11 跑过上述命令，结果为通过（模块声明仍是 Go 1.23；本机没有可下载的 1.23 工具链）。fixture 在 `internal/applyfixes`，断言工作区字节、index 字节或 blob、退出码和界面原因。下面的 SHA-256 是期望工作区文件的摘要。测试失败会在字节不一致时停下。

`go test ./internal/git` 里的 `TestBranchDiffDir` 在本环境失败：`git init` 的默认分支是 `master`，该测试假定存在 `main`。`internal/git` 不在这次改动里。

## AC-2 `apply-fixes-accept-from-review`、`apply-fixes-accept-from-review-branch`

两条可应用补丁。按键 `as`（`keys.txt`）。退出码 0。仓库里的 `.stai.toml` 含 `auto_apply = true`，不改变行为：第二条没有按 `a`，保持原字节，也没有被 `git add`。

| fixture | 来源 | 按 `a` | 工作区 | index |
| --- | --- | --- | --- | --- |
| `apply-fixes-accept-from-review` | `review` | `keep.txt` → `ACCEPTED-FROM-REVIEW` | `other.txt` 仍是 `before-other` | 只有 `keep.txt` 被 `git add`；`other.txt` 与 HEAD 相同 |
| `apply-fixes-accept-from-review-branch` | `review-branch` | `keep.txt` → `ACCEPTED-FROM-BRANCH` | `other.txt` 仍是 `before-other` | index 文件与运行前字节相同，没有 `git add` |

`keep.txt` 期望 SHA-256：

| fixture | SHA-256 |
| --- | --- |
| `apply-fixes-accept-from-review` | `94757638bb4f85a7b34f5859b224e5c8f04d9e9b896a625970f66dc0321bce03` |
| `apply-fixes-accept-from-review-branch` | `f24c2f8f42f3dd3ffcefff577d6df06935631557d4230e83519d6d6885d5f8b7` |

未采纳的 `other.txt` 两边都是 `8c0989f29e227271378c1c6d3a0e7d23b72b0837cf45ad6e474cc63ab2f6ed11`，与初始文件相同。

## AC-3 `apply-fixes-dry-run`、`apply-fixes-skip`、`apply-fixes-quit`

| fixture | 按键 | 退出码 | 写入 | 不写入 |
| --- | --- | --- | --- | --- |
| `apply-fixes-dry-run` | `aa` | 0 | 无。界面有预览和 dry-run 说明；按 `a` 也不写 | `one.txt` `795122f7bf185c2e6f5c7d6cfe6e39c0cc9de8a62e8a823b4cd4cee3828db400`，`two.txt` `3c98c4695dae3429c0d03a7413bf018e2aeb0a3cb61f428910eafd34f736e549`。index 字节与运行前相同 |
| `apply-fixes-skip` | `sa` | 0 | `take-me.txt` → `SKIP-ACCEPTED`，并 `git add`。SHA-256 `b20d2cc10475352f6825d937bb827149250ccb621e00bfa14b2605a857bb3ca3` | `skip-me.txt` 仍是 `skip-before`，SHA-256 `8c0ce3e7af8440e6851728bb7ac1236f2dcc59808cdab0d2ccbea7cd96c5bd4f`，未暂存 |
| `apply-fixes-quit` | `aq` | 0 | `first.txt` → `QUIT-ACCEPTED`，并 `git add`。SHA-256 `0940156c4cf98000d9de11dff9f8dd8491b06bfc46ebe031025e090926a57371` | `second.txt` 在预览后按 `q`，仍是 `quit-later`，SHA-256 `9395293c794faa79e0b7ae4551efa965d38e10bf70cf2c842997f1131636fccd`，未暂存 |

`STAI_LANG=en` 时，dry-run 的横幅、预览和按键提示为英文。`p` 再打印一次预览，不写文件。

## AC-4 `apply-fixes-check-fail`、`apply-fixes-reject-escape-path`

退出码都是 0。坏条目不进入按键询问；后面的可应用条目仍按 `a` 写入。

`apply-fixes-check-fail` 的前两条 `git apply --check` 失败，界面打印原因。`half.txt` 的第一块本来能套上，第二块上下文不匹配；文件仍是初始四行，没有 `CHANGED-HUNK1`。SHA-256 `9a1fd5560147da610cde03a9e0cf1db3d4f93b53f46ac67e754cb42fb7fb911a`。`pair.txt` 与 `pair-bad.txt` 在同一条补丁里，后者上下文不匹配，两条都不变（`pair.txt` `bff52ec1df214b4d303bd1aa8af3af59a3517ec1b36f52c411dfaafb996020ca`，`pair-bad.txt` `3b7c559510e185bf5a9bd433159f3a6db039f20195b4c2ef046d49de52ead25f`）。`later.txt` 随后按 `a` 变成 `LATER-ACCEPTED` 并 `git add`。SHA-256 `fae7cedd8ef8d55661c05a672624a4cc2469068855ade882d230ac473306c2d6`。

`apply-fixes-reject-escape-path` 在调用 `git apply` 之前拒绝：

| 条目 | 原因 | 结果 |
| --- | --- | --- |
| `../escaped-outside.txt` | 路径在仓库外 | 父目录下不创建该文件 |
| `not-in-review.txt` | 不在本次审查 `files` 里 | 仍为 `ORIGINAL-NOT-IN-REVIEW`，SHA-256 `5ae185d467fae29d91d91dffed634c36c1044ddd7aae36ab006fae5065270df6`，未暂存 |
| 绝对路径 `+++ /…/abs-escaped.txt` | 路径在仓库外 | 不创建该文件，也不把 `keep.txt` 删成半截重命名 |
| `leak/pwned.txt`（`leak` 是指向仓库外的符号链接，且列在审查路径里） | 解析后离开仓库 | 仓库外目录仍为空，`leak` 仍是符号链接 |
| `keep.txt` | 检查通过后按 `a` | `ESCAPE-ACCEPTED` 并 `git add`。SHA-256 `beb8f7a7808ae5f06d838c7ad35ca709a9d7f03d03f0f1a73f83497a1cfd9c12` |

被拒绝条目的 `PWNED-` 正文没有写入工作区或仓库外。

## 这一组故意没做

- AC-1：不让 `stai review` / `stai review-branch` 产出补丁预览、JSON `patch` 或清单，也不实现 `suggest_fixes=false` 的新行为。
- AC-5、AC-6：不把「钩子不调用、无 TTY、无清单」标成完成，不改钩子退出码，不改 MCP 工具列表。命令本身在无 TTY、无清单或没有可采纳补丁时退出 1 且不改仓库，避免静默写入。
- AC-7：不改 `docs/design.md`、`SECURITY.md`、README。不改写 2026-11-12 mergetool 切片正文，也不改 mergetool 行为。
- 不实现 `--all`、`--yes`、`split --apply`、`auto_apply`、三个新的 MCP 只读工具、非文本冲突处理。
- 不为 apply-fixes 打开 Terminal.app，不改 `actions.plist`，不改全局 gitconfig，不新增 SourceTree 自定义操作。
- 不把提交写入 PR https://github.com/ChenYiGeEr/stai/pull/1，也不写回已合并的 PR https://github.com/ChenYiGeEr/stai/pull/2 或其分支 `cursor/mergetool-text-group1-e9a6`。
