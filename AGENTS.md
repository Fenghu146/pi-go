# AGENTS.md

给后续 agent 的工程约定。改代码前先读完本文档，以及 [docs/isolation.md](docs/isolation.md)。

## 0. 这个项目是什么

在 Android 真机上跑一份可重建的 Linux 用户态（PRoot），把 CLI agent 装进去。`api/` 是 Go 控制面，`app/` 是 Android 前端，`sandbox/overlay/` 是打进 rootfs 的层内容。

**PRoot 不是安全沙箱。** 隔离边界只有两条：文件系统级隔离（挂载白名单 + 唯一可写区 `/workspace`）与可重建（rootfs 是产物，随时整体丢弃重建）。不要把项目描述成"沙箱化"、"隔离运行"或"多租户安全"，那会误导使用者。

## 1. 实测事实（硬约束，不许改、不许猜）

以下均为目标机实测结果。不得用"我认为"或"通常情况"覆盖它们。

### 1.1 目标机

- vivo V2453A，Android 16（SDK 36），arm64
- 骁龙 8 核 3.216 GHz
- 内存标称 10 GiB，**实测约 4 GiB available**；**swap 已用 4.2 GB**
- 存储 459 GB，**225 GB 空闲**

内存是瓶颈，不是存储。不要做整块缓冲大文件、不要假设能并发跑多个重负载 agent。

### 1.2 虚拟化：没有

- **没有 `/dev/kvm`**
- `ro.virtualization.supported` 为空
- `init.svc.virtualizationservice=stopped`

→ v1 **只做 PRoot 后端**；chroot 仅作为"若 `su` 可用"的可选后端留接口；VM 后端只留空接口、不实现。

### 1.3 PRoot 能力

- Amp CLI 的 linux-arm64 二进制在 proot Ubuntu 24.04 下正常：149 MiB 单文件，`amp version` 0.50 s，`amp --no-tui` 能注册成 runner 并执行命令。
- `amp` 的 TUI 会探测终端能力（DA1、OSC 10/11/12、Kitty 图形、`2026`/`2027`/`1016`/`2031`、XTGETTCAP），伪终端必须应答，启动写约 1.7 MB。
  → 终端固定用 **tmux + xterm.js（WebView）**，**不要自写 pty 转发**。
- proot 的 root 是假的：`id` 显示 uid=0，但仍在 Android 附加组（`1079`/`3003`/`9997`/`20431`/`50431`）；SELinux 按应用真实身份判定；`cat /proc/sys/kernel/osrelease` 会 Permission denied。
  → 涉及 `/proc/sys`、`/sys`、sysctl、真 CAP 的功能不要设计。

### 1.4 隔离模型

- 只 bind 七个字符设备：`/dev/null`、`zero`、`random`、`urandom`、`tty`、`ptmx`、`pts`。
- **绝不 bind 整个 `/dev`**：`/dev/socket` 里的 `dnsproxyd`、binder 系列能绕过断网或把数据带出去。
- 只读 bind `/system`、`/apex`。
- **不 bind `/sdcard`、`/storage`、`/data`**。
- 沙箱唯一可写区是 `/workspace`。
- 外部文件只走"用户授权 → 流式复制到 `/workspace/inbox/`"。

### 1.5 进程管理

- 不用 systemd（proot 起不来）。用 s6 或 tini + supervisor。
- `amp` 会自我更新（约每小时检查、12 小时内在无线程时重启），supervisor 必须接住这种主动重启。

## 2. 目录职责

| 路径 | 职责 | 注意 |
| --- | --- | --- |
| `app/` | Android 前端 | 终端用 tmux + xterm.js WebView，不自写 pty |
| `api/` | Go 控制面 | 沙箱生命周期、`agents.d` 解析、文件导入 |
| `sandbox/overlay/` | rootfs 层内容 | 只放会被打进 rootfs 的文件，见该目录 README |
| `docs/` | 设计与实测记录 | 改动结论前先在目标机重新实测 |
| `.github/workflows/` | CI | 当前是空壳，不要当真实构建用 |

## 3. 工程约定

- **先读 `docs/isolation.md` 再写挂载相关代码。** 挂载白名单是安全边界，不是可调参数。
- 新增"把外部路径带进沙箱"的能力 = 安全边界变更。必须走 `/workspace/inbox/` 拷贝路径，不接受直接 bind 外部目录的改动。
- 不要在沙箱里假设 root 权限有效（见 1.3）。不要写"用 root 改内核参数"的分支。
- 不要在 Go 侧整块读入文件再写入沙箱，用流式复制（内存约束见 1.1）。
- 新增 agent 走 `agents.d` manifest，不要为单个 agent 写特例分支。字段与接入步骤见 [docs/agents.md](docs/agents.md)。
- 构建产物、rootfs 镜像、模型文件、签名密钥不提交（见 `.gitignore`）。
- 文档里的实测数据必须标注来源机器与采集方式；无法复测的结论标为假设。
- **所有 `.ps1` 一律保存为 UTF-8 with BOM。** Windows PowerShell 5.1 会把无 BOM 的 UTF-8 当 ANSI(GBK) 读，中文会切断字符串并造成语法错误（已踩过）。
- **版本矩阵以 [docs/build.md](docs/build.md) 为准**（Gradle 8.14.3 + AGP 8.11.x + JDK 17 + compileSdk 36，不用 NDK）。AGP 提示需要更高 Gradle 时**升 Gradle**，不要为了迁就 Gradle 降 AGP——降 AGP 不认 compileSdk 36。
- `gradle/wrapper/gradle-wrapper.jar` 与 `gradle-wrapper.properties` 以骨架提交的为准，不要自行生成或覆盖。
- **Android 侧禁止引入需要 native 库的 JVM 依赖**（`zstd-jni`、`sqlite-jdbc`、`netty-tcnative` 之类），除非确认有 arm64 Android 的预编译 `.so`。桌面 JVM 能跑不代表 bionic 能跑——本项目已经踩过：`zstd-jni` 在桌面解压正常，真机上 `ZstdInputStream` 构造即抛 `UnsatisfiedLinkError: libzstd-jni-*.so not found`，把导入炸在解包第一行。加依赖前先在 APK 里确认 `lib/<abi>/` 是否真的有对应 `.so`（`./gradlew scanNativeLibs` 会列出依赖里的 `.so`）。
- **验证"App 能否做某件事"必须在 App 进程里做，不能用 `run-as` 代劳。** `run-as` 改 uid 不改 SELinux 域：`run-as` 落在 `runas_app`，App 在 `untrusted_app`（或降到 targetSdk 28 后的 `untrusted_app_27`），结论会反向。本项目就因此误判过一次：adb 侧探针 `EXIT=42`，App 内实际 `EACCES`。判定一律看 `files/.runtime-probe` 这类由 App 自己写下的记录。
- **从 Windows 提交的可执行文件必须在索引里是 `100755`。** git for Windows 不会保留执行位，`gradlew` 和所有 `.sh` 进仓库后是 `100644`，CI 上 `./gradlew` 直接 exit 126（Permission denied）。提交后务必用 `git ls-files -s <file>` 确认是 `100755`；发现不是就 `git update-index --chmod=+x <file>` 再提交。本项目 CI 曾连续多次红在这个原因上，而且被误判为"账号账单"。
- **传 release 资产前先把本地文件改成规范文件名。** `gh 2.103.2` 会**忽略** `path#name` 重命名语法，资产直接用本地文件名；本仓库踩过一次（资产变成 `4647d62c-…` 前缀），只能删掉整个 release 重来。
- **git 全局代理指向一个没在监听的端口时，push 会卡约 21 秒后报 `Could not connect to server`，而不是直接告诉你代理不可用。** 先 `Test-NetConnection 127.0.0.1 <port>` 判断代理是否活着，再用 `git -c http.proxy= push` 直连。
- **git 走不通而 `api.github.com` 通时，可以用 `gh api` 提交**：建 blob → tree（`base_tree` 取远端 HEAD 的 tree）→ commit → `PATCH refs/heads/main`。用 `git cat-file commit <sha>` 取出原始 message 与 author/committer 时间戳一并传给 API，能复现出**完全相同**的 SHA（本仓库 a3e9884 已实测），不会造成本地与远端分叉。

## 4. 验证

- 涉及挂载与文件系统的改动：在真机上实际跑，确认 `/dev/socket`、`/sdcard`、`/data` 不可见，并记录实际 mount 输出。
- 涉及终端的改动：在 xterm.js 里实际跑 `amp`，确认 TUI 正常渲染与重连。
- 涉及内存的改动：在 4 GiB available 的机器上看峰值，不要只在本机开发机看。
