# sandbox/overlay

本目录下的内容会**原样覆盖**到 rootfs 根（`build-rootfs.sh` 里 `cp -a overlay/. "$ROOT/"`），即这里的路径就是沙箱内的绝对路径。只放要在沙箱里生效的文件，不放构建产物。

打包思路参考 dsh-go（基础 rootfs + overlay 组合成可分发产物），见 [NOTICE](../../NOTICE)。

## 布局

| 路径 | 内容 |
| --- | --- |
| `etc/profile.d/pigo.sh` | 登录环境：`PATH`、`PI_SELF_UPDATE_COMMAND` 等。 |
| `opt/pigo/bin/entrypoint.sh` | 容器入口，拉起 supervisor。 |
| `opt/pigo/bin/first-boot.sh` | 首启：建 `/run/pigo`、`/var/lib/pigo`、`/var/log/pigo`、`/opt/pigo/state`、`/workspace/sessions`、`/workspace/.pi`，把 `/root/.ssh` 收紧到 0700，未就绪时写 `layers.json`（`extra` 为 `pending`）。 |
| `opt/pigo/etc/sshd_config` | 沙箱内 sshd 配置。 |
| `opt/pigo/agents.d/` | agent 清单：`<name>/manifest.json`，另有 `auth.json`、`models-store.json`。字段见 [docs/agents.md](../../docs/agents.md)。 |
| `opt/pigo/skills/` | 预置技能说明。 |
| `opt/pigo/state/` | 运行期状态（`layers.json`、`rootfs-manifest.json`）。空目录不进仓库，由 `build-rootfs.sh` 的 `install -d` 与 `first-boot.sh` 的 `mkdir -p` 创建。 |
| `root/.ssh/` | 空目录，由构建/首启创建并 `chmod 700`；不放任何密钥。 |

## 分层：core 与 extra

overlay 本身不划分层。`build-rootfs.sh` 在构建末尾按 **dpkg 归属**把整个 rootfs 切成两层：

- **core**：沙箱底座（Ubuntu 24.04 + sshd + tmux + tini + proot + pigo-control）。
- **extra**：agent 层（Node 22.19.0 + pi + amp）。

判据：某个路径只有在 `core` 单独就能启动 sshd 与控制面时才留在 core，其余进 extra。所以**不要**在 overlay 里塞 agent 二进制——它们属于 extra，由构建脚本安装。

## 规则

- 只要文本与小文件。大二进制（agent、模型）走 extra 层或 `install.method: copy-in` 导入。
- 不要放依赖"沙箱内 root 是真实的"配置：`/proc/sys`、`/sys`、sysctl、需要 CAP 的挂载都不行，见 [docs/isolation.md](../../docs/isolation.md) 3.3 节。
- 不要用 systemd unit（proot 下起不来）。进程管理走 s6/tini + supervisor。
- supervisor 必须接住 agent 的主动重启（`amp` 约每小时检查更新），不能按崩溃处理——`restart: always` 就是这个用途。
- 可执行文件必须 `chmod +x`。Windows 上提交的文件没有执行位，`build-rootfs.sh` 会补，但你新增脚本时要在脚本里显式处理。
