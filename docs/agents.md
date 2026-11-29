# agents.d manifest

pi-go 不为任何单个 agent 写特例分支。所有 agent 都通过 `agents.d/` 下的 manifest 描述，控制面（`api/`）读取 manifest 后完成安装、启动与监管。

> 本文档是**草案**：控制面尚未实现，字段名在实现前还可以调整。但"用 manifest 描述、不为单个 agent 加分支"这条原则不变。

## 1. 位置

```
/workspace/agents.d/<id>.yaml
```

- 一个文件一个 agent，文件名即 `id`。
- manifest 放在 `/workspace` 下，因此属于用户可写区，可以随 rootfs 重建而丢失，也可以通过文件导入流程重建。需要长期保留的 manifest 应放在仓库里（例如 `sandbox/overlay/agents.d/`）随 rootfs 一起打包。

## 2. 字段

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | string | 是 | 唯一标识，小写字母/数字/连字符，与文件名一致 |
| `name` | string | 是 | 展示名 |
| `version` | string | 是 | manifest 自身版本，用于后续兼容性判断 |
| `arch` | list | 是 | 支持的架构，目前只有 `arm64` |
| `rootfs` | string | 是 | 兼容的 rootfs 标识，例如 `ubuntu-24.04` |
| `entrypoint` | string | 是 | 沙箱内绝对路径的可执行文件 |
| `args` | list | 否 | 默认参数 |
| `workdir` | string | 是 | 启动工作目录，必须在 `/workspace` 下 |
| `env` | map | 否 | 追加环境变量，不允许覆盖 supervisor 注入的保留变量 |
| `terminal` | object | 否 | 终端需求，见下 |
| `install` | object | 是 | 二进制来源，见下 |
| `supervise` | object | 否 | 监管策略，见下 |
| `healthcheck` | object | 否 | 就绪探测，见下 |

### 2.1 `terminal`

| 字段 | 说明 |
| --- | --- |
| `mode` | `tmux` 或 `none`。需要 TUI 的 agent 必须用 `tmux` |
| `session_prefix` | tmux 会话名前缀，用于避免多个 agent 撞名 |

固定使用 tmux + xterm.js（WebView），manifest 不提供"自定义 pty 实现"的开关。原因见 [isolation.md](isolation.md) 3.2 节：TUI 会探测 DA1、OSC 10/11/12、Kitty 图形、`2026`/`2027`/`1016`/`2031`、XTGETTCAP。

### 2.2 `install`

| 字段 | 说明 |
| --- | --- |
| `method` | 目前只有 `copy-in`：经用户授权后流式复制进沙箱 |
| `source` | 下载 URL 或用户提供的本地文件标识 |
| `target` | 沙箱内目标绝对路径，建议 `/opt/<id>/` |
| `sha256` | 校验值，必填。校验失败必须中止安装 |
| `size` | 可选，字节数，用于提前做空间/内存预算 |

`install` 不允许表达"bind 一个宿主目录进来"的语义——那是安全边界变更，见 [AGENTS.md](../AGENTS.md) 第 3 节。

### 2.3 `supervise`

| 字段 | 说明 |
| --- | --- |
| `restart` | `always` / `on-failure` / `never` |
| `self_update` | agent 是否自行更新。`amp` 为 `true`（约每小时检查、12 小时内在无线程时重启） |
| `grace_seconds` | 优雅退出等待秒数 |

`self_update: true` 时 supervisor 必须把"进程主动重启"与"崩溃"区分开，不能按崩溃处理，也不能反复强拉造成重启风暴。

### 2.4 `healthcheck`

| 字段 | 说明 |
| --- | --- |
| `command` | 沙箱内执行的探测命令 |
| `interval_seconds` | 间隔 |
| `timeout_seconds` | 单次超时 |

## 3. 示例

`/workspace/agents.d/amp.yaml`：

```yaml
id: amp
name: Amp CLI
version: "1"
arch: [arm64]
rootfs: ubuntu-24.04
entrypoint: /opt/amp/bin/amp
args: ["--no-tui"]
workdir: /workspace
env:
  TERM: xterm-256color
terminal:
  mode: tmux
  session_prefix: amp
install:
  method: copy-in
  source: https://example.com/amp-linux-arm64
  target: /opt/amp/bin/amp
  sha256: "0000000000000000000000000000000000000000000000000000000000000000"
supervise:
  restart: on-failure
  self_update: true
  grace_seconds: 10
healthcheck:
  command: /opt/amp/bin/amp version
  interval_seconds: 60
  timeout_seconds: 10
```

（示例中的 `sha256` 是占位值，真实接入时必须填实际校验值。）

## 4. 接入一个新 agent

1. 确认目标机条件：`arch: arm64`、rootfs 版本匹配、内存预算（约 4 GiB available，见 [isolation.md](isolation.md) 第 1 节）。
2. 写好 manifest，放到 `agents.d/<id>.yaml`，或用仓库内 `sandbox/overlay/agents.d/` 随 rootfs 打包。
3. 准备二进制：单文件、静态链接优先。把文件通过用户授权导入流程复制到 `/workspace/inbox/`。
4. 由控制面按 `install` 字段校验 `sha256` 并复制到 `target`。
5. 启动后确认：
   - `healthcheck` 通过；
   - 若 `terminal.mode: tmux`，在 xterm.js 里实际看到 TUI 正常渲染；
   - supervisor 日志里"自我更新导致的重启"没有被记成崩溃。
6. 把实测记录补进 `docs/`，注明机型和采集方式。

不需要改代码就能接新 agent。如果发现必须改代码，说明 manifest 字段不够用——应该扩字段，而不是加 `if id == "xxx"` 分支。

## 5. Pi

TODO：尚未接入 Pi。接入时需要补充的是：

- Pi 的 linux-arm64 分发形式与体积（与 Amp 的 149 MiB 单文件对比，评估 `/workspace` 与内存预算）；
- Pi 是否自带 TUI 及其终端探测序列是否与 Amp 同集合（决定 `terminal.mode` 与 tmux 配置）；
- Pi 是否有自我更新行为（决定 `supervise.self_update` 与 `grace_seconds`）；
- Pi 的凭据/配置放置位置（是否必须落在 `/workspace` 以保证重建后仍可用）。

在上述实测完成前，不要为 Pi 写任何专用代码路径。
