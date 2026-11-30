# agents.d 与聊天适配器

一个 agent 由 `agents.d/<name>/manifest.json` 声明。控制面启动时扫描该目录，
校验失败只让这一个 unit 变成 `invalid`，不影响 sshd 和控制面。

## manifest

```json
{
  "bin": "/usr/local/bin/pi",
  "args": ["--no-tui", "--dir", "/workspace"],
  "env": { "FOO": "bar" },
  "workdir": "/workspace",
  "autostart": true,
  "restart": "always",
  "policy": "on-demand",
  "idle_timeout_sec": 600,
  "min_mem_mb": 1600,
  "max_restarts": 0,
  "requires_layers": ["extra"],
  "health": { "type": "tcp", "target": "127.0.0.1:2222", "timeout_sec": 3 },
  "chat": {
    "bin": "/usr/local/bin/pi",
    "adapter": "rpc",
    "args": [],
    "stream_format": "jsonl"
  }
}
```

- `bin` 必须在 `/usr`、`/bin`、`/sbin`、`/opt/pigo` 下；`/workspace` 被有意排除，
  防止可写目录被当成 autostart 载荷。
- `restart`: `always` | `on-failure` | `never`。崩溃退避 1s→2s→4s→8s→16s→30s 封顶，
  连续运行超过 60s 的进程重启后重新从 1s 开始（amp 约每小时自更新，不能被 30s 退避拖住）。
- `policy`: `always` 不被空闲回收；`on-demand` 在没有终端会话且空闲超过
  `idle_timeout_sec` 时暂停，下次访问/`start` 再拉起。全局设置切到 `always` 会禁用暂停。
- `min_mem_mb`: 内存守门。`/proc/meminfo` 的 `MemAvailable` 低于该值时 unit 进入
  `blocked`，原因写进 `/api/status`（例如 1B Q4 模型按 1600 MiB 设）。
- `requires_layers`: 例如 `["extra"]`，rootfs extra 层没解压完就不启动。

## 排查沙箱起不来：先看 `runtime_probe`

`/api/status` 会带一行 `runtime_probe: ok|EACCES|ENOENT|ENOTDIR|EPERM|<other>`，来自宿主侧 `RuntimeProbe`（`app/.../core/RuntimeProbe.kt`）在启动时对应用数据目录做的一次 exec 自检。

- `ok`：本机允许执行应用目录内的二进制，proot 后端可用。
- `EACCES` / `EPERM`：SELinux 域禁止执行 → proot 起不来，**不要**再往沙箱里找原因。参见 [`docs/decisions/targetsdk-28.md`](decisions/targetsdk-28.md)。
- `ENOENT`：解释器或路径缺失（典型是 glibc 二进制，如 `zstd-jni`、Ubuntu 的 proot）。

判定一律以 App 自己写下的值为准；`adb shell run-as` 落在 `runas_app` 域，结论会反向。

## 三份适配器

UI 不绑定传输方式，只渲染归一化事件：

| 适配器 | 用于 | 事件 | 输入 |
| --- | --- | --- | --- |
| `rpc`（首选） | Pi `--mode rpc` | `assistant_delta` / `tool_call` / `tool_result` / `ui_request` / `status` | `prompt` / `steer` / `follow_up` / `abort` |
| `headless` | 有 `-x`/`-p`/`--print` 的 CLI（例如 amp） | 每轮一个子进程；`stream_format: text` 或 `jsonl` | 每轮 prompt |
| `pty` | 只有 TUI 的 agent（兜底） | `pty_data`（base64） | 原始按键 |

`adapter: "auto"` 时运行期探测：`<bin> --help` 里出现 `--mode rpc` + `--session-id` → `rpc`；
出现 `-x`/`--print`/`--output-format` → `headless`；否则 `pty`。探测结果缓存在控制面。

## Pi RPC 映射（已实现，`api/internal/adapter/rpc.go`）

每个会话一个常驻子进程：

```
pi --mode rpc --session-id <session> --session-dir <repo>/.sessions \
   --agent-dir /workspace/.pi [--tools read,grep,find,ls | --tools +codemode]
```

| Pi 记录 | 我们发出的事件 |
| --- | --- |
| `message_update` + `assistantMessageEvent.type=="text_delta"` | `assistant_delta` |
| `text_end` / `message_end`（assistant） | `assistant_message`（权威文本，替换流式内容） |
| `toolcall_end` / `tool_execution_start` | `tool_call`（按 `toolCallId` 合并） |
| `tool_execution_update` / `bash_execution_update` | `tool_result` state=running |
| `tool_execution_end` | `tool_result` state=ok/error |
| `agent_end` | 忽略（一次底层运行结束，可能还有重试/压缩） |
| `agent_settled` | `turn_end` + `status: idle` —— **这才是"不会自己继续"** |
| `queue_update` | `queue` |
| `extension_ui_request` | `ui_request`，由 App 弹窗后回 `POST /api/sessions/{id}/ui` |
| `auto_retry_*` / `compaction_*` | `retry` / `compaction` |

实现细节：

- stdout 只当协议，stderr 转成 `log` 事件并保留尾部 64 KiB 用于报错。
- 严格按 LF 切行（`bufio.Reader.ReadBytes('\n')`），不用会按 U+2028/2029 切行的读取器；
  测试覆盖了分隔符原样保留。
- 读循环在启动时就挂上，**先监听再发 prompt**，避免漏掉瞬间完成的运行。
- `prompt` 的 `data.disposition` 只表示"已接受/已排队/已处理"，不代表跑完；
  状态由 `agent_settled` 驱动。
- 插话/追加走 `steer` / `follow_up`（会话忙时默认 steer），队列清空走 `clear_queue`，
  中断走 `abort`，不自己实现队列。
- 模型：`set_model`（`provider/id`）、`set_thinking_level`、`get_available_models`。
- 会话：`switch_session` / `fork` / `get_tree` / `compact` / `get_session_stats` 已由协议提供，
  控制面 v1 只接入了 `get_state` 与模型切换，其余 TODO。

## Pi 版本与自更新

- rootfs 构建时用官方安装器 `curl -fsSL https://pi.dev/install.sh | sh`（失败回退到
  `npm install -g --ignore-scripts @earendil-works/pi-coding-agent@<PIN>`），
  随后 `pi --version` 作为构建冒烟测试；版本写入 `/opt/pigo/etc/pi-version`。
- Node 用固定版本 tarball（`/opt/node22`），不走发行版的旧 Node。
- `PI_SELF_UPDATE_COMMAND` 固定为
  `npm install -g @earendil-works/pi-coding-agent@<rootfs 里的版本>`，控制面与
  `profile.d/pigo.sh` 都会导出，避免沙箱里 Pi 自更新漂移。
- Termux（bionic + Termux Node）与 rootfs（glibc）可能有差异；真机首启应再跑一次
  `pi --version`，失败时退到官方 standalone 二进制
  （`scripts/build-binaries.sh --platform linux-arm64`，本仓库未包含该脚本）。
  TODO：首启版本探测与 standalone 回退尚未实现。

## Amp runner

`amp` 用 headless 适配器（`-x {prompt}`，`stream_format: text`），unit 的
`policy` 是 `always`：手机要随时接远程任务，空闲回收不能停它。
amp 自更新会退出进程，`restart: always` 负责接住。

## 加一个新 agent

1. 在 rootfs 里装好它的二进制（构建脚本或 first-boot 脚本）。
2. 新建 `agents.d/<name>/manifest.json`，填 `bin` 与 `chat`。
3. 如果它有非交互/JSON 模式：`adapter: "headless"`，把 prompt 放进 `chat.args`（`{prompt}` 占位）。
   如果它有 RPC 类协议：写一个新的 adapter 实现（参考 `rpc.go`），不要硬塞进 headless。
4. 只有 TUI：`adapter: "pty"`，chat 页退化为"内嵌终端 + 输入转发"。
5. `curl -s localhost:8787/api/agents` 看探测结果，`/api/agents/<name>/auth` 跑就绪检查。
