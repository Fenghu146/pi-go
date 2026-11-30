# rootfs 两层结构

> **当前版本是 `rootfs-v0.1.1`，压缩格式改为 gzip。** `0.1.0`（zstd）的资产保持不动，但 **Android 不要再使用 zstd**：`zstd-jni` 的 native 库是 linux/glibc 的，真机上加载即 `UnsatisfiedLinkError`。下文 0.1.0 的数字仅作历史记录；0.1.1 的两层分别 123,331,494 B（core）与 155,831,887 B（extra），manifest 带 `"compression": "gzip"`。
>
> **真机实测（vivo V2453A，2026-11-30）**：两层解包后 `du -sm files/rootfs` = **863 MiB**；一层一清的峰值约 **1.0 GiB**；**安装器空间预检按 1.5 GiB**（1,500,000,000 B）。本文其它地方的 760 MiB / 0.97 GiB / 1.2 GiB 均为早期估算，已作废。

rootfs 是可重建产物，分两层发布。两层都由 [sandbox/build-rootfs.sh](../sandbox/build-rootfs.sh) 从同一个 Ubuntu 24.04 arm64 底座构建，按 **dpkg 归属**切分：某个路径只有在 core 单独就能启动 sshd 与控制面时才留在 core。

## 下载地址

固定 tag，资产不覆盖：

```
https://github.com/Fenghu146/pi-go/releases/download/rootfs-v0.1.0/pigo-rootfs-0.1.0-manifest.json
https://github.com/Fenghu146/pi-go/releases/download/rootfs-v0.1.0/pigo-rootfs-core-0.1.0-arm64.tar.zst
https://github.com/Fenghu146/pi-go/releases/download/rootfs-v0.1.0/pigo-rootfs-extra-0.1.0-arm64.tar.zst
https://github.com/Fenghu146/pi-go/releases/download/rootfs-v0.1.0/verify-rootfs.sh
```

**不要覆盖已发布的 tag。** installer 里写死的 URL 必须长期有效；要升级就发 `rootfs-v0.1.1` 这样的新 tag。

自定义镜像基址（换用国内镜像或其他托管）：**未实现**。基址必须是一个常量，不能把完整 URL 散落在代码里。

## 两层结构

- **core**（97,143,929 B，sha256 `786e2f72…82e7`）：沙箱底座。Ubuntu 24.04 arm64 + sshd + tmux + tini + proot + pigo-control。**不包含 node / pi / amp**——这一点由 `verify-rootfs.sh` 的路径计数强制校验（当前为 0）。
- **extra**（106,486,545 B，sha256 `19b6f1a4…414c`）：agent 层。Node 22.19.0 + pi 1.7.0 + amp 0.0.1795953644-g1b098e。

完整 sha256：

| 层 | 字节 | sha256 |
| --- | --- | --- |
| core | 97,143,929 | `786e2f7220d46fa3a984b47dc207904925fcdae44fc3311ee0fa1b0fa78982e7` |
| extra | 106,486,545 | `19b6f1a4a9188b609a44d4e2540951cf576317421081be475c845c6d687a414c` |

## 为什么分层

底座与 agent 解耦：换 agent 或升级 agent 只重下 100 MB，不用重下系统层；同一个 core 可以配不同的 extra（比如以后加一个只带 llama.cpp 的 extra）。`manifest.json` 描述各层的文件名、大小、sha256 与内含版本，客户端先读 manifest 再按层下载，加层不需要改客户端。

## 空间与顺序

实测：core 解压 308 MiB（磁盘约 348 MiB）；两层全解 760 MiB（磁盘约 865 MiB）。同时保留两个压缩包时峰值约 1.03 GiB；按"下 core→校验→解→删包→下 extra→校验→解→删包"的顺序，峰值约 0.97 GiB。**安装器空间预检按 1.2 GiB。**

解压为流式（`zstd -dc | tar -x`），不需要中间 `.tar`；但断点续传要求压缩包在校验与解压完成前持续占盘。

## 校验

`verify-rootfs.sh <core> <extra> <manifest>`：校验 sha256 → 解包 → 检查 core 的 agent 路径计数为 0 → chroot 内跑 `pi --version` 与 `amp version` → 输出一行 PASS/FAIL。

## manifest 字段

```json
{
  "format": 1,
  "name": "pi-go-rootfs",
  "version": "0.1.0",
  "arch": "arm64",
  "suite": "noble",
  "pi_version": "1.7.0",
  "node_version": "22.19.0",
  "core":  { "file": "...tar.zst", "sha256": "...", "bytes": 97143929 },
  "extra": { "file": "...tar.zst", "sha256": "...", "bytes": 106486545 },
  "layers": ["core", "extra"]
}
```

`layers` 给出顺序：先 core 后 extra。客户端应当先读 manifest、再按 `layers` 顺序下载，而不是把层名或 URL 写死在代码里。
