# 本地/CI 构建 rootfs 的替代方案

CI（`.github/workflows/rootfs.yml`）因账号账单问题暂时无法运行，这里记录 CI 恢复后要执行的**命令原文**，以及本地复现方式。CI 恢复后把这套命令搬进 workflow（或抽成一个脚本由 workflow 调用），不要维护两套逻辑。

> **状态：构建脚本尚未实现。** 下面标注 `TODO` 的步骤还没有对应脚本，本文档只固定"命令形态与输入输出"，实现时按此填写。

## 环境要求

- **需要 linux/arm64 环境**：rootfs 目标架构是 arm64，在 x86 上直接 `debootstrap` 会得到 amd64 的包。
  - CI 用 `runs-on: ubuntu-24.04-arm`（arm64 hosted runner）。注意：这类 runner 可能需要额外开通/计费，恢复后第一次跑要留意日志里的 runner 可用性错误，若不可用则退回 `ubuntu-24.04` + `qemu-user-static`（会明显变慢）。
  - 本地（Windows）：用 Docker Desktop 的 arm64 镜像或 WSL2 里的 `docker buildx --platform linux/arm64`，不要试图在 Windows 文件系统上直接组装 rootfs（权限位、符号链接、大小写都不对）。
- 压缩用 **zstd**（解压快、体积小）。GitHub 的 ubuntu runner 自带 `zstd`；本地已安装 `v1.6.0`（见 [docs/toolchain.md](../docs/toolchain.md)）。

## 输入

| 输入 | 位置 | 说明 |
| --- | --- | --- |
| 基础 rootfs | 构建期下载 | Ubuntu 24.04 arm64 最小根文件系统 |
| overlay 层 | `sandbox/overlay/` | `base/`、`tools/`、`supervisor/`、`agents/`，见该目录 README |
| 版本号 | 构建参数 | 写进产物文件名与内部 `/etc/pi-go-release` |

## CI 上要执行的命令

```bash
# 0. 环境确认（失败就早停，不要带着错环境继续构建）
uname -m                      # 期望 aarch64
zstd --version                # 期望 v1.5+，ubuntu runner 自带

# 1. 取源码
git clone --depth 1 "$REPO_URL" src && cd src

# 2. 准备基础 rootfs（arm64）
#    TODO: 实现 scripts/rootfs/10-base.sh
#    - 用 debootstrap 或 mmdebstrap 拉 Ubuntu 24.04 arm64 最小系统
#    - 不装 systemd；进程管理用 s6 或 tini + supervisor（见 docs/isolation.md 第 5 节）
#    - 预建目录：/workspace、/workspace/inbox、/workspace/agents.d

# 3. 叠加 overlay 层（顺序：base → tools → supervisor → agents）
#    TODO: 实现 scripts/rootfs/20-overlay.sh
#    - 按 sandbox/overlay/ 的分层顺序覆盖
#    - 覆盖后补权限位：Windows 上提交的文件没有执行位，必须显式 chmod +x

# 4. 写版本标识
echo "$PI_GO_VERSION" > rootfs/etc/pi-go-release

# 5. 打包（zstd）
#    TODO: 实现 scripts/rootfs/30-pack.sh
tar --numeric-owner -C rootfs -cf - . | zstd -19 -T0 -o "pi-go-rootfs-${PI_GO_VERSION}-arm64.tar.zst"

# 6. 校验与产出
sha256sum "pi-go-rootfs-${PI_GO_VERSION}-arm64.tar.zst" > SHA256SUMS
ls -lh pi-go-rootfs-*.tar.zst
```

产物：`pi-go-rootfs-<version>-arm64.tar.zst` + `SHA256SUMS`，作为 workflow artifact 上传。

## 验收检查

打包前在 chroot/容器内跑一遍，任何一条不符合就停下（这些对应 [docs/isolation.md](isolation.md) 与 [docs/install.md](../docs/install.md) 的冒烟项）：

```bash
test -d /workspace && test -d /workspace/inbox       # 唯一可写区存在
test ! -e /etc/systemd/system                        # 没有 systemd
test -x /sbin/s6-svscan || test -x /sbin/tini        # supervisor 就位
test -f /etc/pi-go-release                           # 版本标识
```

## 与 workflow 的对应关系

CI 恢复后，`.github/workflows/rootfs.yml` 的 `placeholder` job 替换为上述步骤；不要在两处分别维护 shell 逻辑，把第 2–5 步收进 `scripts/rootfs/*.sh`，workflow 只负责 checkout、set up、调用脚本、上传 artifact。

## 已知风险

- **arm64 runner 可用性**：`ubuntu-24.04-arm` 属于付费/需开通的类型，首次运行先看日志里的 runner 标签错误。
- **chown/权限**：在 Windows 上直接打包会产生错误的所有者与权限位，所以必须容器内打包。
- **体积**：zstd -19 压缩率好但慢，CI 上可降到 `-12`；本地调试用 `-3` 即可。
