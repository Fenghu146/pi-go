# 本地构建 debug APK 的替代方案
#
# CI（.github/workflows/apk.yml）因账号账单问题暂时无法运行，这里给出等价的本地路径。
# CI 恢复后 workflow 里的命令应当与本文一致，不要维护两套逻辑。
#
# 注意：本文件必须保存为 UTF-8 with BOM。Windows PowerShell 5.1 在没有 BOM 时会按
# ANSI(GBK) 读取，中文注释与字符串会被截断，导致语法错误。

[CmdletBinding()]
param()

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

# 前置检查：wrapper 随 app/ 骨架一起提交，缺了说明骨架还没导入。
if (-not (Test-Path ".\gradlew.bat")) {
    throw "找不到 .\gradlew.bat：Gradle wrapper 随 app/ 骨架一起提交，请先导入骨架。"
}

if (-not (Test-Path ".\local.properties")) {
    throw "找不到 .\local.properties：需要写入 sdk.dir 指向本机 Android SDK。"
}

Write-Host "JAVA_HOME = $env:JAVA_HOME"
Write-Host "SDK       = $((Get-Content .\local.properties | Where-Object { $_ -match '^sdk\.dir' }) -join '')"

# 首次运行会由 wrapper 自行下载 gradle 分发包（版本由 gradle-wrapper.properties 固定）。
& .\gradlew.bat assembleDebug
if ($LASTEXITCODE -ne 0) {
    throw "assembleDebug 失败，退出码 $LASTEXITCODE"
}

$apk = Join-Path $repoRoot "app\build\outputs\apk\debug\app-debug.apk"
if (-not (Test-Path $apk)) {
    throw "构建成功但没有找到产物：$apk"
}

$item = Get-Item $apk
Write-Host ""
Write-Host "产物路径： $($item.FullName)"
Write-Host "产物大小： $([math]::Round($item.Length / 1MB, 2)) MiB"
Write-Host "SHA256：   $((Get-FileHash $apk -Algorithm SHA256).Hash)"
