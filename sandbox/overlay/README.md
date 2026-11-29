# sandbox/overlay

本目录下的内容会**原样覆盖**到 rootfs 上，是 rootfs 打包的输入之一。这里只放"要在沙箱里生效的文件"，不放构建产物。

打包思路参考 dsh-go（基础 rootfs + overlay 组合成可分发产物），见 [NOTICE](../../NOTICE)。

## 分层

按覆盖顺序从下到上：

| 层 | 路径 | 放什么 |
| --- | --- | --- |
| `base/` | `base/` | 基础镜像之上的通用修改：用户与组、目录（`/workspace`、`/workspace/inbox`、`/workspace/agents.d`）、时区、locale、`/etc/profile.d` 片段。这里的东西与具体 agent 无关。 |
| `tools/` | `tools/` | 沙箱内常驻工具：tmux、git、curl 等运行期依赖的配置（不放大体积二进制，二进制由包管理器在构建期装）。 |
| `supervisor/` | `supervisor/` | 进程管理配置：s6 或 tini + supervisor 的服务定义与启动脚本。**不要写 systemd unit**（proot 下起不来）。 |
| `agents/` | `agents/` | 随 rootfs 一起分发的 `agents.d/*.yaml` manifest 与安装脚本。单个 agent 的二进制不提交，只提交 manifest。 |

## 规则

- 路径相对于 rootfs 根，例如 `base/workspace/` 对应沙箱内 `/workspace/`。若采用"目录即层"的映射，映射关系要在 `rootfs.yml` 里固定下来，不要在两处各写一套。
- 只放**文本与小文件**。大二进制（agent、模型）走 `install.method: copy-in` 导入，或由构建期从可信源下载并校验 `sha256`。
- 不要在这里放任何依赖"沙箱内 root 是真实的"的配置：`/proc/sys`、`/sys`、sysctl、需要 CAP 的挂载都不行。见 [docs/isolation.md](../../docs/isolation.md) 3.3 节。
- supervisor 必须接住 agent 的主动重启（`amp` 约每小时检查更新、12 小时内在无线程时重启），不能按崩溃处理。
- 权限位要显式设置：可执行文件需要 `chmod +x`，否则打进 rootfs 后仍是不可执行。Windows 上提交的文件不带执行位，构建期必须补。
