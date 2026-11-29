# app/

Android 前端（Kotlin）的占位目录。

当前**没有**任何 Android 工程文件：Gradle 配置、manifest、源码由另一个线程产出骨架后整体导入，此目录先保持为空，避免与导入内容冲突。

导入后预期包含：

- `app/` 模块的 `build.gradle.kts`、`src/main/AndroidManifest.xml`、Kotlin 源码；
- 仓库根的 `settings.gradle.kts`、`gradle.properties`；
- `gradle/wrapper/`（wrapper jar 必须提交，见 `.gitignore` 里的例外）。

实现约束（导入后仍需遵守）：

- 终端用 **tmux + xterm.js（WebView）**，不自写 pty 转发。原因见 [docs/isolation.md](../docs/isolation.md) 3.2 节。
- 不请求需要真实 root 的能力；沙箱内的 root 是伪造的。
- 文件导入走流式复制到 `/workspace/inbox/`，不 bind 外部目录。

本地构建目前被 Gradle 缺口挡住，见 [docs/toolchain.md](../docs/toolchain.md)。
