# 2026-12-03 Proof：SourceTree 4.2.21 交互线 AC-4～AC-7 收尾

切片：`stai 绑定切片 2026-12-03：SourceTree 4.2.21 上下文矩阵与 AC-4～AC-7 收尾`（已于 2026-12-03 由所有者批准）。

## 现场安全前置核查

- 进程核查：`pgrep -x Sourcetree` 与 `pgrep -x SourceTree` 均无运行进程。
- `actions.plist` 备份一致：`~/Library/Application Support/SourceTree/actions.plist` 与 `actions.plist.bak-20261114-093258` SHA-256 均为 `35b55bcbb389529472b0770b4ced2118cbefd3d5e6404a5dea44c1ff9fd99001`。本切片测试使用独立临时 plist，未改动机主 `actions.plist`。

## SourceTree 4.2.21（build 326）二进制核实依据

核对 `/Applications/Sourcetree.app/Contents/MacOS/Sourcetree`（arm64，4.2.21 build 326）：

1. `STPreferencesWindowController -updateCustomActionDictionaryFromSheet:`（`0x100087d1c`–`0x100087e54`）与参数正则推导（`0x100088c84`–`0x100088cdc`）：
   - 偏好设置弹窗无「文件 / 日志 / 仓库」复选框；
   - SourceTree 以正则 `\s*\$REPO\s*`、`\s*\$FILE\s*`、`\s*\$SHA\s*` 自动计算 `customActionHasRepoParam` / `customActionHasFileParam` / `customActionHasSHAParam`；
   - `repoAction`、`fileAction`、`logAction`、`separateWindow`、`showFullOutput` 全部通过 `[NSNumber numberWithBool:]`（`CFBoolean`）写入 `actions.plist`。
2. `validateMenuItem:`（`0x1000b940c`–`0x1000b9560`）与 `rebuildCustomActionsMenu`（`0x1000df050`、`0x100160fb0`、`0x100185760`）：
   - `fileAction == true` 且未选中文件时，顶部菜单项与快捷键会被置灰禁用，且该动作不会出现在工作副本/历史的仓库级菜单；
   - `logAction == true` 时在文件状态视图置灰；
   - 书签/仓库浏览器右键菜单过滤条件为 `[repoAction boolValue] == true`。

因此批准的 4.2.21 原生矩阵为：8 个仓库级动作 `repoAction=true, fileAction=false, logAction=false`，`explain` 为 `repoAction=true, fileAction=true, logAction=false`，全部 `separateWindow=false`，全部 5 个开关均为 `NSNumber BOOL`。

## 自动化验证与 Fixtures

运行：

```bash
go test ./...
```

结果：**8 个包、273 个测试全部通过（macOS 4.2.21 环境）**。

| AC | 证明文件 / 测试 | 覆盖内容 |
| --- | --- | --- |
| AC-4 | `cmd/stai/testdata/fixtures/install-context-matrix.json`、`TestAC4_InstallContextMatrixAndBoolTypes`、`TestAC4_ExplainSingleFileMessages` | 9 条动作矩阵字段与快捷键；真实 JXA `NSKeyedArchiver` 写入临时 `actions.plist` 并用 `CFGetTypeID == CFBooleanGetTypeID()` 回读校验全为真布尔类型；无 `$SHA`、`separateWindow` 全关；`explain` 未选文件/多选文件均提示「一次只选一个文件」/ `"one file at a time"` |
| AC-5 | `cmd/stai/testdata/fixtures/actions-show-full-output.json`、`TestAC5_ShowFullOutputFixture`、`TestShowFullOutputMatrix` | `review` / `review-branch` / `explain` / `pr` / `split` / `changelog` 为 `true`；`gen` / `pr-title` / `stash-msg` 为 `false` |
| AC-6 | `TestInstallDoctorProcessNameFixtures`（`install-doctor-process-name-sourcetree` / `legacy-SourceTree` / `quit`） | `pgrep -x Sourcetree` 与 `pgrep -x SourceTree` 精确匹配，警告并继续写入 |
| AC-7 | `cmd/stai/testdata/fixtures/doctor-matrix-ok.json`、`doctor-matrix-mismatch.json`、`TestAC7_DoctorMatrixOKAndMismatch` | 矩阵一致时输出「SourceTree 自定义操作矩阵核对通过」；开关值或非 BOOL 类型不符时逐条指出动作名与字段；中英文均输出「自定义操作是全局的（一次安装对所有仓库生效），Git 钩子需要在每个仓库各自安装」 |
