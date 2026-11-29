# 构建

本文档是版本与命令的唯一出处。CI（账单恢复后）与本地都按这里的版本执行，不要各自另定一套。

## 1. 版本矩阵

| 组件 | 版本 | 说明 |
| --- | --- | --- |
| Gradle | **8.14.3** | 由骨架里的 `gradle/wrapper/gradle-wrapper.properties` 固定，走 wrapper，不装独立 CLI |
| AGP | **8.11.x** | compileSdk 36 要求 AGP ≥ 8.9；配合 Gradle 8.14.3 选择 8.11.x |
| JDK | **17** | 实测 `17.0.19` LTS（Microsoft build）；`JAVA_HOME` 已设为用户级 |
| compileSdk | **36** | Android 16；`platforms;android-36` 已装 |
| minSdk | 待定 | 骨架确定后补 |
| NDK | **不用** | 项目没有 native 代码，`ANDROID_NDK_HOME` 故意不设 |

版本链的约束方向：`compileSdk 36` → 需要 `AGP ≥ 8.9` → AGP 8.11 需要 `Gradle ≥ 8.13` → 锁 `Gradle 8.14.3` + `JDK 17`。

**升级规则**：如果 AGP 报 `requires Gradle X`，按提示**升 Gradle**，不要为了迁就 Gradle 降 AGP——降 AGP 会不认 compileSdk 36。

**不要自己生成或覆盖** `gradle/wrapper/gradle-wrapper.jar` 与 `gradle-wrapper.properties`，一律以骨架提交的为准，否则两边的 SHA 会对不上。

## 2. 三条构建命令

在仓库根目录（`D:\Amp\pi-go`）执行。

### 2.1 确认 wrapper 与 JVM

```powershell
.\gradlew.bat --version
```

首次运行会按 `distributionUrl` 下载 Gradle 8.14.3 分发包到 `~\.gradle\wrapper\dists`，之后走缓存。输出里要能看到 `Gradle 8.14.3` 和一行 `Launcher JVM: 17.0.19`——JVM 不是 17 就是 `JAVA_HOME` 没生效。

### 2.2 构建 debug APK

```powershell
.\gradlew.bat assembleDebug
```

或直接用封装好的脚本（多做了前置检查与产物校验）：

```powershell
.\scripts\build-apk.ps1
```

产物：`app\build\outputs\apk\debug\app-debug.apk`。

### 2.3 构建 rootfs

rootfs 不是 Gradle 工程，走 zstd 打包，命令与环境要求见 [scripts/build-rootfs.md](../scripts/build-rootfs.md)。要点：**需要 linux/arm64 环境**，不能在 Windows 文件系统上直接组装。

## 3. 常见失败对照

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| `Could not resolve` / `Connection reset` / 下载超时，停在 `Downloading https://services.gradle.org/...` | 分发包下载失败（网络/代理） | 删除 `~\.gradle\wrapper\dists\<对应版本目录>` 整个目录后重试；只删该版本，别动其它。检查 `gradle-wrapper.properties` 里的 `distributionUrl` 是否被改过 |
| `JAVA_HOME is not set`，或 `--version` 里的 JVM 不是 17 | 环境变量没继承（设置后没重开 shell），或指向了 JRE/其它 JDK | 新开一个 shell，`echo $env:JAVA_HOME` 确认是 `C:\Program Files\Microsoft\jdk-17.0.19.10-hotspot`；不要指望已开的终端自动生效 |
| `SDK location not found. Define a valid SDK location with an ANDROID_HOME environment variable or by setting the sdk.dir path in your project's local.properties` | 缺 `local.properties` | 在仓库根创建 `local.properties`，写 `sdk.dir=C\:\\Users\\35015\\AppData\\Local\\Android\\Sdk`（反斜杠要转义，冒号后要有 `\`）。该文件被 `.gitignore` 忽略，不要提交 |
| `.ps1` 报 `Unexpected token` / `Missing property name after reference operator` / 中文乱码 | Windows PowerShell 5.1 把无 BOM 的 UTF-8 当 ANSI(GBK) 读 | **所有 `.ps1` 一律存 UTF-8 with BOM**；用 `powershell -NoProfile -ExecutionPolicy Bypass -File <脚本>` 复现。已在 [AGENTS.md](../AGENTS.md) 定为约定 |
| `Minimum supported Gradle version is X` | AGP 要求更高的 Gradle | 升 Gradle（改 `gradle-wrapper.properties` 的 `distributionUrl`，或用一次 `gradle wrapper --gradle-version <X>`），**不要降 AGP** |
| `compileSdk 36 requires AGP 8.9+`（或类似提示） | AGP 太旧 | 升 AGP，不要降 compileSdk |
| GitHub Actions job 秒失败，注解是 `recent account payments have failed or your spending limit needs to be increased` | 账号账单/支出限额，不是 YAML 问题 | 账号侧处理；期间用 `scripts/build-apk.ps1` 与 `scripts/build-rootfs.md` 本地跑 |

## 4. 与 CI 的关系

`.github/workflows/apk.yml` 与 `rootfs.yml` 目前是空壳（checkout + echo）。CI 恢复后，workflow 只负责 checkout、设置 JDK、调用命令，构建逻辑以本文档与 `scripts/` 为准，不要在两处各写一套。
