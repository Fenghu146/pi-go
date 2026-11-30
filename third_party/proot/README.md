# third_party/proot

`proot` 用于把 rootfs 映射成 fake root。**随 APK 分发的不是这个目录里的源码，而是 CI 用 NDK 从源码构建出的 `arm64-v8a` 产物。**

## 为什么不用系统里的 proot

- Ubuntu 的 `proot` 是 glibc 动态链接（`interpreter /lib/ld-linux-aarch64.so.1`），Android 上没有这个路径，`execve` 直接 ENOENT。
- `zstd-jni` 那次也是同一类错误：桌面/Linux 世界的二进制不能假设 bionic 能加载（见 `AGENTS.md`）。

## 来源与许可

- 上游：Termux 的 `proot` fork（含 Android 补丁：`--link2symlink`、`-0` 的 Android 兼容等）。
  - 仓库：`https://github.com/termux/proot`
  - 版本：由 `scripts/build-proot.sh` 的 `PROOT_REF` 决定，构建时用 `git rev-parse HEAD` 解析成具体 commit，并写入产物旁的 `proot.commit.txt`。**那才是实际使用的 pin。**
- `libtalloc`：Samba talloc，`https://git.samba.org/?p=talloc.git`，版本由脚本的 `TALLOC_REF` 决定。
- 许可：proot 为 **GPLv2+**，libtalloc 为 **LGPLv3+**。两者与主体（Apache-2.0）是**独立程序**，按各自许可聚合分发，不改变主体许可。详见根目录 `NOTICE`。

## 构建形态（刻意为之）

- talloc **静态链入** proot：产物只有一个可执行文件，不产出 `libtalloc.so`。
  少一个 ABI 匹配面、少一个部署位置、少一处忘记 `chmod`。
- NDK r23+ 不支持全静态可执行，所以目标是**动态链接 bionic libc、talloc 静态进来**。
- 构建后由 CI 断言：
  - `readelf -l <proot> | grep -i interpreter` → 必须是 `/system/bin/linker64`；
  - `file <proot>` → aarch64；
  - `readelf -d <proot> | grep NEEDED` → 不得出现 `libtalloc` / `ld-linux`。

任何一条不符，CI 直接失败。这条断言比文档可靠：前面两次事故（zstd-jni、Ubuntu proot）都能被它一眼看出。

## 获取源码

```bash
git clone https://github.com/termux/proot && cd proot && git checkout "$(cat proot.commit.txt | cut -d' ' -f2)"
git clone https://git.samba.org/talloc.git
```

（`proot.commit.txt` 随构建产物一起上传，格式 `proot <commit>`。）
