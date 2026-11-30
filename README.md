# pi-go

**PRoot 不是安全沙箱。** Pi-go 把一个普通 Android 手机变成长期开着的 Linux 终端，用来跑 Amp CLI runner 和 Pi coding agent。它靠 PRoot 做路径重映射（fake root），**不提供内核级隔离**：SELinux 仍按 App 的真实身份判定，网络也没有单独命名空间。它能挡住"误碰宿主文件"，挡不住"恶意代码"。

pi-go 的隔离边界只有两条，不多不少：

- **文件系统级**：沙箱只能看到被显式 bind 的少数路径——App 私有目录、只读的 `/system` 与 `/apex`、7 个字符设备（`null` `zero` `random` `urandom` `tty` `ptmx` `pts`）以及 `/workspace`。不 bind `/dev` 整体，不 bind `/sdcard` `/storage` `/data`。沙箱内部的 `bash` 一旦被授予，就能在**这个沙箱可见的范围内**做任何事；真正的边界是"沙箱里没有的东西"。
- **可重建**：rootfs 是不可变产物（两层 tar.zst + manifest 里的 sha256），`/workspace` 之外的一切都能丢弃重建。出问题不需要"修复沙箱"，直接重建。

权限档（readonly / workspace / full）只是缩小工具面，不是强制边界。

目标机 vivo V2453A（Android 16 / SDK 36 / arm64）没有 `/dev/kvm`，AVF 也是 `stopped`，所以 v1 只有 PRoot 后端；`chroot`（需 su）与 VM 后端只留接口，未实现。详细威胁模型与 bind 白名单见 [docs/isolation.md](docs/isolation.md)。

## 形态

- 主界面：**会话列表 → 聊天页**（每个会话 = 一个独立工作目录 + 独立 git 仓库）。
- 第二入口：终端页（tmux + xterm.js，WebView）。
- 另有日志页、设置页（含首次向导占位）。
- 聊天传输不写死在 UI 里：控制面有 `AgentAdapter` 三份实现（`PiRPCAdapter` 首选、`HeadlessAdapter`、`PtyAdapter` 兜底），App 只消费归一化事件流。Pi 走 `pi --mode rpc` 长命子进程（JSONL）。
- 插件只做三件事：来源安装（`npm:` / `git:` / `https://`）、更新、启用/停用。没有自建插件市场，也没有插件运行时。

## 组成

| 部分 | 位置 | 状态 |
| --- | --- | --- |
| Android 薄壳 | `app/` | 骨架：可编译；debug APK 8.05 MiB（UI 移进控制面后，从 30.81 MiB 降下来） |
| Go 控制面（静态单二进制） | `api/` | 状态、服务控制、日志、exec、tmux 终端、会话、Pi RPC、插件开关 |
| rootfs 构建（Ubuntu 24.04 arm64，两层） | `sandbox/` | 脚本完成；arm64 chroot 构建跑通；制品见 [docs/rootfs-layers.md](docs/rootfs-layers.md) |
| 文档 | `docs/` | isolation / build / install / agents / toolchain / rootfs-layers |
| CI | `.github/workflows/` | rootfs（`ubuntu-24.04-arm`）+ debug APK（JDK 17） |

## 目录

```
app/                Android 前端
api/                Go 控制面
sandbox/            rootfs 构建脚本与 overlay
sandbox/overlay/    打进 rootfs 的文件（直接映射到 rootfs 根）
scripts/            构建入口与本地脚本
docs/               设计文档
.github/workflows/  CI
```

## 文档

- [docs/isolation.md](docs/isolation.md) — 目标机实测数据与隔离设计约束。**改代码前必读。**
- [docs/build.md](docs/build.md) — 版本矩阵、构建命令、常见失败对照。
- [docs/rootfs-layers.md](docs/rootfs-layers.md) — rootfs 两层结构与体积/顺序契约。
- [docs/install.md](docs/install.md) — 真机安装与 rootfs 下载。
- [docs/agents.md](docs/agents.md) — `agents.d` manifest 与三份聊天适配器。
- [docs/toolchain.md](docs/toolchain.md) — 本机工具链实测版本。
- [AGENTS.md](AGENTS.md) — 给后续 agent 的工程约定。

## 开发命令

```bash
# 控制面：测试 + 本地运行
cd api && go test ./... && go build ./...

# rootfs（需要 root；x86_64 上需 qemu-user-static 的 arm64 binfmt）
sudo sandbox/build-rootfs.sh --out dist/rootfs

# APK（Gradle 8.14.3 wrapper，JDK 17+，compileSdk 36）
./gradlew assembleDebug
```

rootfs 产物不进 APK：首启下载 `core` + `extra` 两层的 tar.zst 并校验 sha256（`manifest.json` 里带 `pi_version` / `node_version` / 两份 sha256）。

## 许可

Apache-2.0，见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。
