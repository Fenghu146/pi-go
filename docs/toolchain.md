# 工具链实测

采集时间：2026-11-29
采集机器：开发机（Windows `10.0.26200`，Intel Core Ultra 7 255H，AMD64）— 即 runner 服务的 `D:\Amp` 这台
采集方式：逐条执行下面的命令并记录原始输出；未执行的项标注为"未验证"。

> 这份文档记录的是**开发机**，不是目标机。目标机的实测数据见 [isolation.md](isolation.md)。

## 汇总

| 工具 | 要求 | 实测 | 状态 |
| --- | --- | --- | --- |
| JDK | 17 | `17.0.19` LTS（Microsoft build） | 可用 |
| Android SDK Platform | compileSdk 36 | `platforms;android-36` 已装 | 可用 |
| Android Build-Tools | 36 | `36.0.0`（另有 34/35/37） | 可用 |
| Android NDK | arm64 目标 | `28.2.13676358`（r28c） | 可用 |
| adb | 可用 | `1.0.41` / `37.0.0-14910828` | 可用（无设备连接） |
| Gradle | 可用（走 wrapper） | 无独立 CLI（按设计不装）；坏缓存已删除，等骨架自带的 wrapper 下载 | 待骨架 |
| Git | 可用 | `2.56.1.windows.1` | 可用 |
| Go | 1.22+ | `go1.27.4` | 可用 |
| Python | 可用 | `3.13.12` / pip `26.2.2` | 可用 |
| 7-Zip | 可用 | `26.05` | 可用（不在 PATH） |
| zstd | 可用 | `1.6.0` | 可用 |

## 逐项明细

### JDK

```
$ java -version
openjdk version "17.0.19" 2026-04-21 LTS
OpenJDK Runtime Environment Microsoft-13877129 (build 17.0.19+10-LTS)
OpenJDK 64-Bit Server VM Microsoft-13877129 (build 17.0.19+10-LTS, mixed mode, sharing)

$ where java
C:\Program Files\Microsoft\jdk-17.0.19.10-hotspot\bin\java.exe
```

- 版本满足 17 要求，AGP 8.x 要求 Gradle ≥ 8.7 + JDK 17，满足。
- **`JAVA_HOME` 已设为用户级**（2026-11-29）：`C:\Program Files\Microsoft\jdk-17.0.19.10-hotspot`。此前为空，是 Gradle 起不来的直接原因之一。已通过 `[Environment]::GetEnvironmentVariable("JAVA_HOME","User")` 读回确认；已开着的 shell / 进程需要重启才会继承新值。
- **`ANDROID_NDK_HOME` 故意不设**：项目没有 native 代码，NDK 只在需要交叉编译 proot 二进制时才用，到时再设。

### Android SDK

```
ANDROID_HOME      = C:\Users\35015\AppData\Local\Android\Sdk
ANDROID_SDK_ROOT  = C:\Users\35015\AppData\Local\Android\Sdk
ANDROID_NDK_HOME  = （为空）
```

`sdkmanager --list_installed`（sdkmanager 12.0，cmdline-tools `latest`）：

| 包 | 版本 |
| --- | --- |
| `build-tools;34.0.0` | 34.0.0 |
| `build-tools;35.0.0` | 35.0.0 |
| `build-tools;36.0.0` | 36.0.0 |
| `build-tools;37.0.0` | 37.0.0 |
| `cmake;3.22.1` | 3.22.1 |
| `emulator` | 36.5.11 |
| `extras;google;Android_Emulator_Hypervisor_Driver` | 2.2.0 |
| `ndk;28.2.13676358` | 28.2.13676358（r28c） |
| `platform-tools` | 37.0.0 |
| `platforms;android-34` | 3 |
| `platforms;android-35` | 2 |
| `platforms;android-36` | 2 |

结论：**compileSdk 36 所需平台已就位**；NDK r28c 支持 `arm64-v8a`，满足 arm64 目标。

注意：`sdkmanager` 运行时会打印 `This version only understands SDK XML versions up to 3 but an SDK XML file of version 4 was encountered` 警告。当前不影响使用（`--list_installed` 输出完整），但升级 cmdline-tools 可以消掉它。

### adb

```
$ adb version
Android Debug Bridge version 1.0.41
Version 37.0.0-14910828
Installed as C:\Users\35015\AppData\Local\Android\Sdk\platform-tools\adb.exe

$ adb devices -l
* daemon not running; starting now at tcp:5037
* daemon started successfully
List of devices attached
（空）
```

结论：**adb 可用，当前未连接设备**。手机插上并开启 USB 调试后需要重新采集本节。

### Gradle — 走 wrapper，不装 CLI

- `where gradle` 无结果：**没有独立安装的 Gradle CLI，也不在 PATH**，这是有意的：一律用每个工程自带的 wrapper，避免版本漂移。
- 2026-11-29 之前 `~/.gradle/wrapper/dists` 里有四份缓存分发（`gradle-8.9-bin`、`gradle-9.1.0-all`、`gradle-9.2.0-bin`、`gradle-9.4.1-bin`），全部启动失败：

```
$ ...\gradle-9.2.0-bin\...\gradle-9.2.0\bin\gradle.bat --version
java.lang.IllegalArgumentException: Cannot find JAR 'kotlin-compiler-embeddable-2.2.20.jar'
  required by module 'gradle-declarative-dsl-core' using classpath or distribution directory
  '...\gradle-9.2.0'
```

  原因是缓存分发被部分删除过（缺 `kotlin-compiler-embeddable` 的 jar），不是版本不兼容。
- **已处理**：这四个目录整体删除，`dists/` 下只保留原本就是空的 `gradle-8.14.3-all`（未动）。

当前状态：**本机没有可运行的 Gradle**，等 `app/` 骨架导入后由 `gradlew.bat` 自行下载（版本由骨架里的 `gradle/wrapper/gradle-wrapper.properties` 固定，8.x）。首次运行的期望命令：

```powershell
.\gradlew.bat --version
```

**尚未执行**：wrapper 随骨架一起提交，骨架未到，所以这条命令现在还无法运行。骨架导入后第一件事就是跑它并记录实际输出。

若骨架里缺 `gradle-wrapper.jar`，退路是：下载官方 Gradle 8.10 zip 解到 `D:\tools\gradle`（**不进 PATH**），只用它跑一次 `gradle wrapper --gradle-version 8.10` 生成 wrapper，之后一律走 wrapper。

### Git

```
$ git --version
git version 2.56.1.windows.1

$ git config --global user.name   → Fenghu146
$ git config --global user.email  → 3501575633@qq.com
```

### Go

```
$ go version
go version go1.27.4 windows/amd64

$ go env GOVERSION GOPATH
go1.27.4
C:\Users\35015\go
```

满足 1.22+ 要求。目标产物是 `GOOS=android GOARCH=arm64`（或 `linux/arm64`），交叉编译在 Windows 上可直接做，不需要目标机参与。

### Python

```
$ python --version
Python 3.13.12
$ python -m pip --version
pip 26.2.2 from C:\Users\35015\miniconda3\Lib\site-packages\pip (python 3.13)
```

来自 miniconda3。脚本类工具（rootfs 打包辅助、校验）可直接用。

### 压缩工具

- 7-Zip `26.05`，位于 `C:\Program Files\7-Zip\7z.exe`，**不在 PATH**（需写全路径或调用时加目录）。
- **zstd `1.6.0`**，2026-11-29 通过 `winget install --id Meta.Zstandard` 安装：

```
$ zstd --version
*** Zstandard CLI (64-bit) v1.6.0, by Yann Collet ***

$ where zstd
C:\Users\35015\AppData\Local\Microsoft\WinGet\Packages\Meta.Zstandard_Microsoft.Winget.Source_8wekyb3d8bbwe\zstd-v1.6.0-win64\zstd.exe
```

  安装时 winget 已把该目录加进 PATH，已开着的 shell 需要重启才能直接调用。rootfs 打包用 zstd（见 [scripts/build-rootfs.md](../scripts/build-rootfs.md)）；GitHub 的 ubuntu runner 自带 zstd，不冲突。

### 其它

| 工具 | 版本 | 说明 |
| --- | --- | --- |
| `gh` | 2.103.2 | 已登录 `Fenghu146`，scope：`gist`、`read:org`、`repo`、`workflow` |
| `amp` | `0.0.1795953644-g1b098e` | `C:\Users\35015\.amp\bin\amp.exe`，用于 `amp files get` 拉取产物 |
| CMake | 3.22.1 | SDK 内置，NDK 构建可用 |
| 磁盘 `D:` | 空闲约 196 GiB | 工作目录 `D:\Amp` 所在盘 |

### 本机配置（不提交）

| 项 | 值 | 位置 |
| --- | --- | --- |
| `JAVA_HOME` | `C:\Program Files\Microsoft\jdk-17.0.19.10-hotspot` | 用户级环境变量 |
| Android SDK | `C:\Users\35015\AppData\Local\Android\Sdk` | 仓库根 `local.properties` 的 `sdk.dir`（已在 `.gitignore` 中） |
| `ANDROID_NDK_HOME` | 故意未设置 | — |

`local.properties` 是每台机器各自生成的本地文件，不要提交；`git check-ignore local.properties` 应命中 `.gitignore`。

## 处理记录与剩余阻塞

| 问题 | 处理 | 状态 |
| --- | --- | --- |
| Gradle 缓存分发损坏 | 删除 `gradle-8.9-bin`、`gradle-9.1.0-all`、`gradle-9.2.0-bin`、`gradle-9.4.1-bin`，保留空的 `gradle-8.14.3-all`；不装独立 CLI | 已处理，等骨架的 wrapper |
| zstd 缺失 | `winget install --id Meta.Zstandard`（`1.6.0`） | 已处理 |
| `JAVA_HOME` 为空 | 设为用户级，指向 JDK 17 | 已处理 |
| `ANDROID_NDK_HOME` | 不设（无 native 代码） | 按要求不设 |
| CI 因账号账单无法运行 job | YAML 无问题；已提供本地替代 `scripts/build-apk.ps1`、`scripts/build-rootfs.md` | 待账号侧处理；仓库已转 public |
| 本机 SDK 平台包缺 `android.jar`（34/35/36 全部缺，只剩 data/skins/templates） | 删除 `platforms/android-36` 后 `sdkmanager --install "platforms;android-36"`，jar 恢复（26.5 MB） | 已处理；34/35 仍缺，未用到 |
| `proxy.golang.org` 不可达 | 使用 `GOPROXY=https://goproxy.cn,direct` | 已记录，交叉编译通过 |
| git 全局 `http.proxy=http://127.0.0.1:10090` 未运行时 push 失败 | `git -c http.proxy= push` 直连绕过 | 已记录 |
| `app/` 骨架 | 已导入，APK 构建通过 | 完成 |
