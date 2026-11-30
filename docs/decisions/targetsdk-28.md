# 决策：targetSdk 定为 28

日期：2026-11-30
状态：已采纳

## 现象与证据

真机上让 App 进程执行自己数据目录里的二进制，被 SELinux 拒绝：

```
ok=false kind=EACCES
EACCES: Cannot run program "/data/user/0/dev.pigo/files/probe":
  error=13, Permission denied
(domain=u:r:untrusted_app:s0:c113,c257,c512,c768)
```

对照：同样的文件用 `adb shell run-as dev.pigo …/probe` 执行返回 42（成功）。原因是域不同：

| 上下文 | SELinux 域 |
| --- | --- |
| `run-as` | `u:r:runas_app:s0:…` |
| `adb shell` | `u:r:shell:s0` |
| App 进程 | `u:r:untrusted_app:s0:…` |

`run-as` 只改 uid，不改域。所以 adb 侧探针不能代表 App 内部能力——这条本身已写进 AGENTS.md 当方法论。

targetSdk ≥ 29 时，`untrusted_app` 无权 `execute` app data 文件（W^X）。改为 targetSdk 28 后，应用运行在 `untrusted_app_27` 域，同一个自检变成：

```
ok=true kind=ok exit=42 domain=u:r:untrusted_app_27:s0:c113,c257,c512,c768
```

## 为什么不是"换个位置放 proot"

proot 本体放 `lib/`（`nativeLibraryDir`）确实可能被执行，但 proot 的核心动作是 `execve()` **guest 的** `/bin/true`、`/lib/ld-linux-aarch64.so.1` 等——它们活在 `files/rootfs/`，同样属于 app data。SELinux 的 `execute` 也覆盖 mmap `PROT_EXEC`，所以把 loader 搬进 `lib/` 解决不了读取 rootfs 程序的问题。只要 targetSdk ≥ 29，整条 proot 路线不通。

## 选 28 的理由

1. **product 前提**：普通手机、无 root、装个 APK 就能用。换运行时（chroot 需 root / 自建 loader）等于放弃这个前提。
2. **代价都在我们不需要的地方**：Play 上架（我们侧载分发）、scoped storage 强制（导入只用 SAF）、新的行为模型（insets/生命周期本来就自己处理）。
3. 有大量先例：Termux 长期停在 28。

## 明确接受的代价

- 不能上 Google Play。
- 失去 scoped storage 与新的存储权限模型（我们不依赖）。
- 前台服务的新语义（`FOREGROUND_SERVICE_DATA_SYNC` 等）在 targetSdk 28 下不强制，但**降级后必须重新验证通知与 FGS 行为**。
- `minSdk` 同步降到 28，使 `minSdk ≤ targetSdk` 语义自洽（原先 29/28 组合会触发 AGP 警告）。

## 退出条件与 Plan B

若未来 Android 版本禁止安装 targetSdk < 29 的应用（类似 Android 14 对 targetSdk < 23 的处理），本方案失效。届时按序评估：

1. 自建 loader：把 guest 程序做成经 JNI 映射执行，绕开 `execve` 限制（工程量大，且 mmap PROT_EXEC 仍受限，需先验证）。
2. chroot 后端：需要 root，放弃"无 root"前提。
3. 换平台/换形态：不再是"装个 APK 就能用"。

在此之前，任何"升级 targetSdk"的提议都必须先回答：proot 如何 execve guest 二进制。

## 回归方式

`RuntimeProbe`（`app/.../core/RuntimeProbe.kt`）在启动时执行 `files/probe` 并把结论写进 `files/.runtime-probe` 与 `import.log`。**判定依据必须是这一行**，不能用 `run-as` 代验。该能力计划以 `runtime_probe: ok|EACCES|…` 暴露到 `/api/status`。
