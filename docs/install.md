# 真机安装步骤（草稿）

目标机：vivo V2453A，Android 16（SDK 36），arm64。实测数据见 [isolation.md](isolation.md)。

> 这是**草稿**：APK 与 rootfs 产物尚未产出，下面的步骤按当前设计推导，未在真机上完整走过。走通后请把实际结果（含失败点）补回本文档。

## 0. 前置条件

| 项 | 要求 | 当前 |
| --- | --- | --- |
| 手机 | vivo V2453A / Android 16 / arm64 | 有 |
| 手机可用内存 | 约 4 GiB available（swap 已用 4.2 GB） | 需现场确认 |
| 手机可用存储 | 至少 8 GB 给 APK + rootfs + workspace | 225 GB 空闲 |
| 电脑 | 装有 `adb`、开发机 Gradle 可用 | adb 可用；**Gradle 缺口见 [toolchain.md](toolchain.md)** |
| `su` | 仅在使用 chroot 可选后端时需要 | 未确认，默认不用 |

## 1. 准备手机

1. 设置 → 关于手机 → 连续点击"版本号"开启开发者选项。
2. 开发者选项 → 打开"USB 调试"。
3. 用数据线连接电脑，手机上点"允许 USB 调试"。

在电脑上确认：

```powershell
adb devices -l
```

应看到一行 `device`（不是 `unauthorized`、不是空）。当前开发机实测为空，说明尚未连接或未授权。

## 2. 安装 APK

```powershell
adb install -r pi-go.apk
```

- 若提示 `INSTALL_FAILED_UPDATE_INCOMPATIBLE`，先 `adb uninstall <package>` 再装。
- 若提示签名冲突，确认用的是同一个签名密钥。

## 3. 首次启动与 rootfs 导入

1. 打开 app。
2. 应用需要一个 rootfs 才能启动沙箱。按当前设计，rootfs 作为独立产物分发（见 `.github/workflows/rootfs.yml`），首次启动时由用户在应用内选择本地 rootfs 文件导入。
3. 导入是**流式复制**，不是原地挂载：文件被复制到应用私有目录，不被 bind 进沙箱。原因见 [isolation.md](isolation.md) 第 4 节。
4. 导入后校验 `sha256`，失败则中止并保留原 rootfs。

预期：rootfs 解包后沙箱内 `/workspace` 为空，其余路径只读。

## 4. 冒烟检查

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

## 5. 安装 agent

按 [agents.md](agents.md) 写 manifest 并导入二进制。以 Amp 为例：

```sh
/opt/amp/bin/amp version
/opt/amp/bin/amp --no-tui
```

预期：`amp version` 在 1 秒内返回（真机实测 0.50 s）；`--no-tui` 能注册成 runner 并执行命令。

## 6. 已知问题与注意

- **内存**：约 4 GiB available。同时跑多个 agent 或导入大文件时可能触发 OOM，导入前先看 `free -m`。
- **重启后**：`amp` 的自我更新（约每小时检查、12 小时内在无线程时重启）要求 supervisor 在应用被系统回收后能重新拉起会话；tmux 会话在进程被杀后不保留，重连是新建会话。
- **断网测试**：沙箱断网依赖不 bind `/dev/socket`。如果发现沙箱内仍能解析 DNS，说明挂载白名单被放宽了，这是安全问题，按 bug 处理。
- **不要**为了"让某个工具跑起来"而 bind `/data`、`/sdcard` 或整个 `/dev`。

## 7. 卸载

```powershell
adb uninstall <package>
```

卸载会删除应用私有目录中的 rootfs 与 `/workspace`。需要保留的数据请先通过应用内的导出功能取出。
