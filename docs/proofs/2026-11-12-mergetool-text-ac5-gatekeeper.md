# AC-5 修正：避开 Gatekeeper 对隔离 `.command` 的拦截

叠在 `dc4b91a` 之上。无 TTY 时父进程仍然不读按键、不写 `$MERGED`，只等 Terminal 会话的退出码 0 或 1。非 macOS 仍然只说明原因并退出 1。

## 现场

所有者的 SourceTree 是 **4.2.21**。在 `dc4b91a` 上从「动作 → 解决冲突 → 启动外部合并工具」启动时：

- 父进程停住，`/usr/bin/open -a Terminal …/stai-mergetool.command` 已在跑。
- SourceTree 显示 Visual Merge: note.txt，并提示要退出合并工具才算完成。
- Terminal 没有可用的冲突块界面。
- 系统弹出 Gatekeeper：「未打开“stai-mergetool.command”」。Apple 无法验证该文件是否含恶意软件。按钮只有「完成」和「移到废纸篓」，没有「仍要打开」。
- 该文件带 `com.apple.quarantine`，值为 `0081;…;Sourcetree;`。
- `$MERGED` 未写入，仓库保持 UU。没有自动化权限提示。

点击该对话框，或让测试者自己执行 `xattr -d`，都不算产品修复。

## 改动

不再把可执行的 `stai-mergetool.command` 交给 Launch Services。

无 TTY 且在 macOS 上时，stai 写一份模式为 `0644` 的 Terminal 窗口设置文件 `stai-mergetool.terminal`。这是 plist，不是可执行脚本。`CommandString` 在用户的 shell 里跑原来的交互命令（含 `STAI_MERGETOOL_TERMINAL=1` 和四个绝对路径），`shellExitAction` 为 2，要求窗口在命令结束后不要关掉。然后执行：

```text
/usr/bin/open -a Terminal <该 .terminal 文件>
```

写完后、打开前，进程对自己刚创建的这个文件去掉 `com.apple.quarantine`：先走 `removexattr`，属性本来就没有算成功；系统调用失败时再由 `/usr/bin/xattr -d` 清一次。清不掉就退出 1，不打开文件，也不写 `$MERGED`。不要求用户去点「仍要打开」或自己删隔离属性。

不回到 `osascript` / `tell application "Terminal"`。那条路径在 SourceTree 作为父进程时已经以 Apple event -1743 失败。也没有伪造签名或公证。

Gatekeeper 拦住的是带 SourceTree 隔离标记的未验证可执行文件。窗口设置 plist 不是那种可执行文档；再去掉我们自己刚写上的隔离属性，Launch Services 不应再弹出「未打开 stai-mergetool.command」这类对话框。会话在 Terminal 里等到按键结束，父进程只读状态文件里的退出码。

## 仍被锁住的行为

```bash
go test ./cmd/stai ./internal/...
```

`mergetool-no-tty-terminal`：全部解决退出 0 且 `$MERGED` 与 AC-2 一致；跳过或退出退出 1 且冲突标记还在；打不开终端则退出 1，字节和 mtime 不变。`./internal/git` 的 `TestBranchDiffDir` 与本组无关。

## 在 Mac 上重测（SourceTree 4.2.21）

1. 用这一提交重新编译 `stai`，确认临时仓库本地的 `mergetool.stai.cmd` 指向这份新二进制。
2. 在文本冲突上，由 SourceTree 4.2.21 自己点「动作 → 解决冲突 → 启动外部合并工具」。
3. 不应再出现「未打开 stai-mergetool.command」或同等的「无法验证恶意软件」对话框。Terminal.app 应留下可操作的冲突块窗口。
4. 全部解决则 git 视为成功（退出 0）。中途 `s` 或 `q` 则冲突标记还在，git 视为失败（退出 1）。

## 截图

2026-12-01 15:57（Asia/Shanghai）在 SourceTree 4.2.21 上，用已编译的 `3574515`，经「动作 → 解决冲突 → 启动外部合并工具」打开 Terminal。画面停在「冲突块 1/2」的按键提示，没有按键解决，也没有 Gatekeeper「未打开」对话框。文件：`docs/proofs/ac5-sourcetree-421-terminal-hunk-ui.png`。这只补上实机截图，不是宣布 AC-5 或第 3 组官方 QA 通过。细节见 `docs/proofs/2026-11-12-mergetool-text-ac5-relative-paths.md`。
