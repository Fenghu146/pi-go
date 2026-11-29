# pi-go

在 Android 手机上跑一套可重建的 Linux 用户态（PRoot），把 CLI agent 装进去，让手机成为一台随时能推倒重建的计算节点。由一个 Go 控制面（`api/`）驱动 Android 前端（`app/`），沙箱本体是一份打包好的 rootfs。

---

## PRoot 不是安全沙箱

这一节是项目前提，不是免责声明。请先读完再读其它文档。

pi-go 的隔离边界是**文件系统级隔离 + 可重建**，仅此而已：

- **文件系统级**：沙箱进程只能看到被显式 bind 进来的少数路径；沙箱内唯一可写区是 `/workspace`；外部文件必须经用户授权后流式复制进 `/workspace/inbox/`。不 bind `/sdcard`、`/storage`、`/data`，不 bind 整个 `/dev`。
- **可重建**：rootfs 是不可变产物，`/workspace` 之外的一切都能从 manifest 重新生成并整体丢弃。出了问题不需要"修复沙箱"，直接重建。这条是安全模型能成立的前提，不是运维便利。

PRoot 本身**不提供**安全隔离：

- 沙箱里的 `root` 是假的。`id` 显示 `uid=0`，但进程仍在 Android 应用的真实附加组里（实测 `1079/3003/9997/20431/50431`），SELinux 按应用真实身份裁决，`cat /proc/sys/kernel/osrelease` 直接 Permission denied。
- 因此任何依赖真 capability、`/proc/sys`、`/sys`、sysctl 的功能都不在设计范围内，不要试图"想办法绕过去"。
- 不要把它当成 VM、容器或多租户边界来用。需要更强隔离的目标机器目前不具备条件（见下文 v1 后端决策）。

完整实测数据与推导出的设计约束见 [docs/isolation.md](docs/isolation.md)。

---

## 状态

v1 只实现 **PRoot 后端**。仓库当前处于地基阶段：目录、文档约定与 CI 空壳已就位，业务代码与 rootfs 构建流程尚未落地。

| 部分 | 形态 | 状态 |
| --- | --- | --- |
| `app/` | Android 前端（Kotlin，终端用 tmux + xterm.js WebView） | 占位，待导入 |
| `api/` | Go 控制面（沙箱生命周期、`agents.d` 解析、文件导入） | 占位 |
| `sandbox/overlay/` | 打进 rootfs 的层内容（supervisor、agent 安装脚本） | 占位 |
| `docs/` | 安装、agent 接入、隔离约束、工具链 | 已写 |

## 目录

```
app/                Android 工程（前端）
api/                Go module（控制面）
sandbox/overlay/    rootfs 里要放的文件，按层组织
scripts/            本地构建脚本（CI 账单恢复前的替代路径）
docs/               设计文档
.github/workflows/  CI 空壳
```

## 文档

- [docs/isolation.md](docs/isolation.md) — 目标机实测数据与由此推出的隔离设计约束。**改代码前必读。**
- [docs/build.md](docs/build.md) — 版本矩阵、构建命令与常见失败对照。
- [docs/agents.md](docs/agents.md) — `agents.d` manifest 字段说明与接入新 agent 的步骤。
- [docs/install.md](docs/install.md) — 真机安装步骤。
- [docs/toolchain.md](docs/toolchain.md) — 本机工具链实测版本与缺口。
- [AGENTS.md](AGENTS.md) — 给后续 agent 的工程约定。

## 许可

Apache-2.0，见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。
