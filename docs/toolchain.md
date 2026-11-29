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
| Gradle | 可用 | 无 CLI；缓存的 wrapper 分发全部启动失败 | **缺口** |
| Git | 可用 | `2.56.1.windows.1` | 可用 |
| Go | 1.22+ | `go1.27.4` | 可用 |
| Python | 可用 | `3.13.12` / pip `26.2.2` | 可用 |
| 7-Zip | 可用 | `26.05` | 可用（不在 PATH） |
| zstd | 可用 | 未安装 | **缺口** |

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

- 版本满足 17 要求，AGP 8.x / Gradle 8.x-9.x 都接受。
- **`JAVA_HOME` 未设置**（为空）。Gradle 会用 PATH 上的 `java`，但显式配置更稳，见文末待办。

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

### Gradle — 缺口

- `where gradle` 无结果：**没有独立安装的 Gradle CLI，也不在 PATH**。
- `~/.gradle/wrapper/dists` 里有缓存分发：`gradle-8.9-bin`、`gradle-9.1.0-all`、`gradle-9.2.0-bin`、`gradle-9.4.1-bin`（`gradle-8.14.3-all` 只有一个空目录）。
- 直接调用其中任一个 `bin/gradle.bat --version` 都启动失败，例如：

```
$ ...\gradle-9.2.0-bin\...\gradle-9.2.0\bin\gradle.bat --version
java.lang.IllegalArgumentException: Cannot find JAR 'kotlin-compiler-embeddable-2.2.20.jar'
  required by module 'gradle-declarative-dsl-core' using classpath or distribution directory
  '...\gradle-9.2.0'
```

  `gradle-8.9` 报同样的错（缺 `kotlin-compiler-embeddable-1.9.23.jar`），`gradle-9.4.1` 缺 `2.3.0.jar`。

  判断：缓存分发被部分删除过（`lib/` 里 jar 数量虽多，但 Kotlin 编译器那几个不见了），不是版本不兼容。

结论：**当前无法执行任何 Gradle 构建**，包括生成 wrapper。这挡住了 `app/` 的验证，也挡住了 apk CI 在本地复现。需要你决定怎么补（见文末）。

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
- **zstd 未安装**：`zstd --version` → 找不到命令；在 `Program Files`、`Program Files (x86)`、`LocalAppData\Programs` 下递归搜索也没有 `zstd.exe`。

影响：rootfs 若采用 zstd 压缩则当前无法在本地打包/解包；7z 可用，可先用它。

### 其它

| 工具 | 版本 | 说明 |
| --- | --- | --- |
| `gh` | 2.103.2 | 已登录 `Fenghu146`，scope：`gist`、`read:org`、`repo`、`workflow` |
| `amp` | `0.0.1795953644-g1b098e` | `C:\Users\35015\.amp\bin\amp.exe`，用于 `amp files get` 拉取产物 |
| CMake | 3.22.1 | SDK 内置，NDK 构建可用 |
| 磁盘 `D:` | 空闲约 196 GiB | 工作目录 `D:\Amp` 所在盘 |

## 缺口与待你决定

1. **Gradle（阻塞 `app/` 构建）**。可选：装独立 Gradle（winget/choco/scoop 或官方 zip）后生成 wrapper 并把 `gradlew` 提交；或删掉损坏的缓存让 wrapper 重新下载（仍需要一次能跑的 Gradle 来生成 wrapper jar）。倾向后者 + 固定一个版本写进 `gradle/wrapper/gradle-wrapper.properties`。
2. **zstd（可能阻塞 rootfs 打包）**。如果用 zstd 打包就需要装；如果用 7z/`tar` 就可以先不动。
3. **`JAVA_HOME` / `ANDROID_NDK_HOME` 未设置**。建议设为用户级环境变量（JDK 路径、NDK `28.2.13676358` 路径）。这会改动本机全局环境，等你确认后我再设。

以上三项都**没有自动安装或自动修改**，按约定先报给你。
