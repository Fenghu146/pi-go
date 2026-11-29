# 真机安装

目标机：vivo V2453A，Android 16（SDK 36），arm64。实测数据见 [isolation.md](isolation.md)。

> 状态：APK 与 rootfs 产物尚未产出，本文按当前设计写定步骤。体积与耗时是**估算**，走通后请把实测值替换进来。

## 1. 前置条件

| 项 | 要求 | 当前 |
| --- | --- | --- |
| 手机 | vivo V2453A / Android 16 / arm64 | 有 |
| 可用内存 | 约 4 GiB available（swap 已用 4.2 GB） | 需现场确认 |
| 可用存储 | 至少 8 GB 给 APK + rootfs + workspace | 225 GB 空闲 |
| 电脑 | `adb` 可用；构建见 [build.md](build.md) | adb 37.0.0 可用 |
| `su` | 仅在使用 chroot 可选后端时需要 | 未确认，默认不用 |

## 2. 手机侧设置

1. 设置 → 关于手机 → 连续点击"版本号"开启开发者选项。
2. 开发者选项 → 打开"USB 调试"。
3. 用**数据线**连接电脑（很多随机附带的线只供电不传数据），手机上弹出"允许 USB 调试吗"时点允许，建议勾选"一律允许"。

## 3. 需要你手动执行的三条命令

电脑上执行。这里只给出命令原文，不要代为执行——插拔设备与授权必须在你的机器上由你确认。

```powershell copy Copy ADB Commands
adb devices -l
adb install -r app-debug.apk
adb shell am start -n <applicationId>/.MainActivity
```

- 第一条确认连接与授权，第二条装机，第三条启动应用。
- `<applicationId>` 以骨架实际写入 `app/build.gradle.kts` 的值为准，骨架到位后替换。APK 路径见 [build.md](build.md) 2.2 节。
- 覆盖安装失败（`INSTALL_FAILED_UPDATE_INCOMPATIBLE` / 签名冲突）时，先 `adb uninstall <applicationId>` 再装。
- 卸载：`adb uninstall <applicationId>`。

## 4. 插上手机后 `adb devices` 应该看到什么

正常一行，设备状态必须是第二列的 `device`：

```
List of devices attached
<序列号>        device product:<product> model:V2453A device:<device> transport_id:1
```

`-l` 会额外带 `product:` / `model:` / `device:` / `transport_id:` 字段，其中 `model` 应包含 `V2453A`。头一行 `* daemon not running; starting now at tcp:5037` 是首次启动 adb 服务，正常。

不正常的情况：

| 输出 | 含义 | 处理 |
| --- | --- | --- |
| `List of devices attached` 后面空 | 没连上：线是充电线、USB 调试没开、或驱动缺失 | 换线换口，重开 USB 调试，Windows 设备管理器里看是否有未知设备 |
| `<序列号>        unauthorized` | 手机上没点"允许" | 拔插重连，手机上点允许；仍不行则在开发者选项里"撤销 USB 调试授权"后重来 |
| `<序列号>        offline` | adb 服务与设备状态不一致 | `adb kill-server` 后 `adb start-server` 再试 |
| 出现两个同型号条目 | 之前连过模拟器或其它设备 | 用 `-s <序列号>` 指定目标设备 |

开发机当前实测为空列表（未连接），所以上述"正常一行"还没有在本机走过。

## 5. 首次启动与 rootfs

首次启动需要一份 rootfs。按当前设计，rootfs 作为独立产物分发（见 [scripts/build-rootfs.md](../scripts/build-rootfs.md)），由用户在应用内选择本地文件导入。

**预期体积与耗时（估算，未实测）**：

| 项 | 估算 | 依据 |
| --- | --- | --- |
| rootfs 产物（`.tar.zst`） | 约 60–120 MiB | Ubuntu 24.04 最小系统 + tmux/git/curl，zstd 压缩 |
| 手机上解包后占用 | 约 250–400 MiB | 解压膨胀，外加 overlay 层 |
| 磁盘峰值需求 | 约 0.5 GB | 产物 + 解包结果同时存在 |
| 下载耗时 | 100 MiB 在 20 MB/s 下约 5 s | 取决于网络；蜂窝网络下按 1–2 MB/s 算 |
| 解包耗时 | 手机上约 30–90 s | 受 CPU 与存储影响，首次冷启动更慢 |

注意：agent 二进制（例如 Amp 的 149 MiB 单文件）**不在** rootfs 里，走 `agents.d` 的 `install.method: copy-in` 单独导入，所以首次装完 agent 后磁盘占用还要再加。

导入行为：

1. 流式复制，不做原地挂载（原因见 [isolation.md](isolation.md) 第 4 节）。
2. 复制后校验 `sha256`，失败则中止并保留原 rootfs。
3. 解包后沙箱内 `/workspace` 为空，其余路径只读。

内存提醒：可用内存约 4 GiB，导入与解包同时进行时是内存与 IO 的峰值，导前先看 `free -m`。

## 6. 冒烟检查

在应用内终端（tmux + xterm.js）执行：

```sh
id                                    # 预期 uid=0，但附加组里有 1079/3003/9997/20431/50431
ls /dev                               # 只应有 null zero random urandom tty ptmx pts
ls /dev/socket                        # 预期：不存在（不得暴露 dnsproxyd / binder）
ls /sdcard /storage /data             # 预期：都不存在
touch /workspace/probe && echo ok     # 预期：ok
touch /system/probe                   # 预期：Read-only file system
cat /proc/sys/kernel/osrelease        # 预期：Permission denied（这是设计结果，不是 bug）
```

任何一条与预期不符，先停下排查挂载参数，不要继续。

## 7. 安装 agent

按 [agents.md](agents.md) 写 manifest 并导入二进制。以 Amp 为例：

```sh
/opt/amp/bin/amp version       # 真机实测 0.50 s
/opt/amp/bin/amp --no-tui      # 能注册成 runner 并执行命令
```

## 8. 已知问题

- **内存**：约 4 GiB available，同时跑多个 agent 或导入大文件可能触发 OOM。
- **重启后**：`amp` 自我更新（约每小时检查、12 小时内在无线程时重启）要求 supervisor 在应用被系统回收后重新拉起；tmux 会话不跨进程保留，重连即新建会话。
- **断网测试**：沙箱断网依赖不 bind `/dev/socket`。若沙箱内仍能解析 DNS，说明挂载白名单被放宽，按安全问题处理。
- **不要**为了"让某个工具跑起来"而 bind `/data`、`/sdcard` 或整个 `/dev`。
