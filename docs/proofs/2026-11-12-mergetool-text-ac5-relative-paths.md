# AC-5 修正：Terminal 重入使用父进程的绝对路径

叠在 `d972b44` 之上。`.terminal` 窗口设置和打开前清除隔离属性保持不变。不回到 `osascript`，也不回到可执行的 `.command`。

## 现场（SourceTree 4.2.21，2026-12-01 15:43 Asia/Shanghai）

Gatekeeper 对话框没有再出现，`0644` 的 `.terminal` 能被 Terminal.app 打开。窗口里没有可操作的冲突块界面，而是立刻打印「本切片不处理删除冲突,未写入解决结果。」然后「[进程已完成]」。`note.txt` 仍是 UU，文本冲突标记还在。

Terminal 执行的命令没有先 `cd` 到仓库，四个参数都是相对路径，例如 `--base './note_BASE_76466.txt'`、`--merged 'note.txt'`。这个 `note.txt` 是普通文本冲突，不是删除冲突。

## 原因

父进程被 SourceTree / git mergetool 拉起时，工作目录是仓库，相对路径在那里有效。这些路径被原样写进 `.terminal` 的 `CommandString`。Terminal.app 打开该文档时的工作目录不是仓库，子进程 `Stat` 不到 `./note_LOCAL_….txt`，于是按 AC-6 把冲突判成删除并退出，不写 `$MERGED`。

## 改动

在写进 Terminal 命令之前，父进程用自己的工作目录把非空路径收成绝对路径。空的 `--base` 保持空（缺少 base 不是删除）。文件本来就不存在时，绝对路径仍然不存在，真实删除冲突继续拒绝。

子进程因此不再依赖 Terminal 的工作目录。正常文本冲突进入 `a/o/t/p/e/s/q`。父进程仍然不读按键、不写 `$MERGED`，只转发退出码。

## 测试

```bash
go test ./cmd/stai ./internal/...
```

新增 `TestNoTTYRelativePathsStayTextConflicts`：父进程在仓库里拿到 `./note_BASE_76466.txt` 这类相对路径；解析之后切到另一个目录再跑会话。输出是冲突块界面，不是删除冲突；按 `q` 退出 1，冲突标记还在。同一仓库里故意缺少 local 文件时，绝对路径之后仍然是删除冲突，退出 1，文件字节和 mtime 不变。

`mergetool-no-tty-terminal` 三道锁仍在：全部解决退出 0；跳过或退出退出 1 且保留冲突标记；打不开终端则退出 1，字节和 mtime 不变。`./internal/git` 的 `TestBranchDiffDir` 与本组无关。

## 在 Mac 上重测（SourceTree 4.2.21）

1. 用这一提交重新编译，确认 `mergetool.stai.cmd` 指向新二进制。
2. 在文本冲突上由 SourceTree 4.2.21 点「动作 → 解决冲突 → 启动外部合并工具」。
3. Terminal 里应出现冲突块和按键提示，而不是「本切片不处理删除冲突」。命令行里的 `--base/--local/--remote/--merged` 应是绝对路径。
4. 全部解决退出 0。中途 `s` 或 `q` 则标记还在，退出 1。

## 截图

2026-12-01 15:57（Asia/Shanghai，文件名时间 155714），隔离 worktree `/Users/lim/code/GitHub/stai-ac5-c85a59a` 已检出并编译 `357451504414a106c1436b9722658b03fd910e99`。临时仓库 `/Users/lim/code/GitHub/stai-ac5-temp-merge` 的 `note.txt` 仍是 UU。打开仓库时的书签对话框已取消，这次没有自动拉起 mergetool。官方路径是选中 `note.txt` 后「动作 → 解决冲突 → 启动外部合并工具」（SourceTree 4.2.21）。

父进程从 SourceTree 收到的仍是相对路径。写入 `.terminal` 并在 Terminal 里执行的 `--base` / `--local` / `--remote` / `--merged` 已是该临时仓库下的绝对路径，例如 `--base '/Users/lim/code/GitHub/stai-ac5-temp-merge/note_BASE_68875.txt'`、`--merged '…/stai-ac5-temp-merge/note.txt'`。

![SourceTree 4.2.21 官方菜单拉起后，Terminal 停在冲突块 1/2 的按键提示](ac5-sourcetree-421-terminal-hunk-ui.png)

截图里 Terminal 显示「冲突块 1/2」、冲突标记、解释与推荐，以及 `[a] 采纳推荐 [o] 保留 ours [t] 保留 theirs [p] 预览 [e] 编辑 [s] 跳过 [q] 退出`。光标停在提示符，没有按键解决。没有 Gatekeeper / 「未打开」对话框，也没有「本切片不处理删除冲突」。

这只补上此前缺失的官方路径实机截图，不是宣布 AC-5 或第 3 组官方 QA 通过。测完后 SourceTree 的 mergetool 已回到 Araxis（`mergeTool=2`，`mergeCmd` / `mergeArgs` 为空，`agreedToUpdateConfig=1`）。`~/.gitconfig` SHA 仍是 `1b735431feab21212f4a4d8770118453833bb690252327cb22f26f8f5f8fabc3`，`actions.plist` SHA 仍是 `35b55bcbb389529472b0770b4ced2118cbefd3d5e6404a5dea44c1ff9fd99001`，主仓库仍在干净的 `main` `2bae6fa`。
