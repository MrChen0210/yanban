<#
.SYNOPSIS
  构建研伴 1.2.0 Android APK。

.DESCRIPTION
  按设计 §8.4/§13.1。真实构建命令（见 04-test/发布准备报告.md）：
    node <@tauri-apps/cli>/tauri.js android build --apk -t aarch64 armv7
  先解析 @tauri-apps/cli 的 tauri.js 绝对路径并写入 $env:YANBAN_TAURI_CLI_JS，
  与 BuildTask.kt 使用同一机制（不写死、不依赖 npx 临时缓存）：
    a) 已设 YANBAN_TAURI_CLI_JS 且文件存在；
    b) 从 apps/yanban-mobile 逐级向上最多 6 层找 node_modules/@tauri-apps/cli/tauri.js；
    c) npx 缓存 _npx（%LOCALAPPDATA%/%APPDATA%/%USERPROFILE%\.npm），按 mtime 新到旧；
    d) 全局 npm（npm root -g 及常见全局路径）。
  都没有则 npm install -g @tauri-apps/cli@2.13.1 后用 npm root -g 定位。node/cli 皆不可用才回退 cargo tauri android build。

  产物 -> release-assets/yanban-<ver>.apk（universal，arm64-v8a + armeabi-v7a，每次同步覆盖）。
  SDK 解析顺序：显式 -Sdk -> $env:ANDROID_HOME -> <repo 父目录>/tools/android。
  本脚本不修改版本号（版本由主理人统一 sync）。
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Version,

    [string]$ReleaseAssets = (Join-Path (Split-Path -Parent (Split-Path -Parent $PSScriptRoot)) 'release-assets'),

    # 便携 SDK 根（含 jdk / ndk / platform-tools / build-tools / platforms）
    [string]$Sdk = ''
)

$ErrorActionPreference = 'Stop'
$RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)

# Run a native command without letting its stderr lines become a terminating
# NativeCommandError under $ErrorActionPreference='Stop' (Windows PowerShell 5.1
# turns node/npm/keytool/cargo stderr into errors otherwise). Returns exit code.
function Invoke-Native {
    param([scriptblock]$Command)
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & $Command 2>&1 | ForEach-Object { Write-Host $_ }
    $code = $LASTEXITCODE
    $ErrorActionPreference = $previous
    return $code
}

# Resolve the @tauri-apps/cli tauri.js entrypoint. Shares the same precedence as
# BuildTask.kt so gradle's rust build tasks reuse exactly the same CLI.
function Resolve-TauriCli {
    param([string]$AppDir)

    if (-not [string]::IsNullOrWhiteSpace($env:YANBAN_TAURI_CLI_JS) -and (Test-Path $env:YANBAN_TAURI_CLI_JS)) {
        return (Resolve-Path $env:YANBAN_TAURI_CLI_JS).Path
    }

    $dir = $AppDir
    $levels = 0
    while (-not [string]::IsNullOrWhiteSpace($dir) -and $levels -le 6) {
        $c = Join-Path $dir 'node_modules/@tauri-apps/cli/tauri.js'
        if (Test-Path $c) { return (Resolve-Path $c).Path }
        $parent = Split-Path -Parent $dir
        if ($parent -eq $dir) { break }
        $dir = $parent
        $levels++
    }

    $npxRoots = @()
    if ($env:LOCALAPPDATA) { $npxRoots += (Join-Path $env:LOCALAPPDATA 'npm-cache/_npx') }
    if ($env:APPDATA) { $npxRoots += (Join-Path $env:APPDATA 'npm-cache/_npx') }
    if ($env:USERPROFILE) { $npxRoots += (Join-Path $env:USERPROFILE '.npm/_npx') }
    $hits = @()
    foreach ($r in $npxRoots) {
        if (Test-Path $r) {
            Get-ChildItem $r -Directory -ErrorAction SilentlyContinue | ForEach-Object {
                $c = Join-Path $_.FullName 'node_modules/@tauri-apps/cli/tauri.js'
                if (Test-Path $c) { $hits += (Get-Item $c) }
            }
        }
    }
    if ($hits.Count -gt 0) {
        return ($hits | Sort-Object LastWriteTime -Descending | Select-Object -First 1).FullName
    }

    $npm = Get-Command npm -ErrorAction SilentlyContinue
    if ($null -ne $npm) {
        $rootG = (& npm root -g 2>$null)
        if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($rootG)) {
            $c = Join-Path $rootG.Trim() '@tauri-apps/cli/tauri.js'
            if (Test-Path $c) { return (Resolve-Path $c).Path }
        }
    }
    $globals = @()
    if ($env:APPDATA) { $globals += (Join-Path $env:APPDATA 'npm/node_modules/@tauri-apps/cli/tauri.js') }
    if ($env:USERPROFILE) { $globals += (Join-Path $env:USERPROFILE '.npm-global/lib/node_modules/@tauri-apps/cli/tauri.js') }
    foreach ($g in $globals) {
        if ($g -and (Test-Path $g)) { return (Resolve-Path $g).Path }
    }
    return $null
}

Push-Location $RepoRoot
try {
    if ($Version -notmatch '^\d+\.\d+\.\d+$') {
        throw "版本号必须为 x.y.z，收到：$Version"
    }

    if ([string]::IsNullOrWhiteSpace($Sdk)) {
        if (-not [string]::IsNullOrWhiteSpace($env:ANDROID_HOME)) {
            $Sdk = $env:ANDROID_HOME
        }
        else {
            $Sdk = Join-Path (Split-Path -Parent $RepoRoot) 'tools/android'
        }
    }
    if (-not (Test-Path $Sdk)) {
        throw "找不到 Android SDK：$Sdk（安装便携 SDK 或设置 ANDROID_HOME）"
    }

    $env:ANDROID_HOME = $Sdk
    $env:ANDROID_SDK_ROOT = $Sdk
    # JAVA_HOME points at the JDK root that actually contains bin/ (the portable
    # layout nests it as tools/android/jdk/jdk-<version>).
    $jdk = Join-Path $Sdk 'jdk'
    if (Test-Path (Join-Path $jdk 'bin')) {
        $env:JAVA_HOME = $jdk
    }
    elseif (Test-Path $jdk) {
        $found = Get-ChildItem $jdk -Directory | Where-Object { Test-Path (Join-Path $_.FullName 'bin') } | Sort-Object Name -Descending | Select-Object -First 1
        if ($null -ne $found) { $env:JAVA_HOME = $found.FullName }
    }

    $ndkDir = Join-Path $Sdk 'ndk'
    if (Test-Path $ndkDir) {
        $ndk = Get-ChildItem $ndkDir -Directory | Sort-Object Name -Descending | Select-Object -First 1
        if ($null -ne $ndk) {
            $env:NDK_HOME = $ndk.FullName
            $env:ANDROID_NDK_HOME = $ndk.FullName
        }
    }

    $pathParts = @()
    if (Test-Path (Join-Path $Sdk 'platform-tools')) { $pathParts += (Join-Path $Sdk 'platform-tools') }
    if (Test-Path (Join-Path $Sdk 'build-tools')) {
        $bt = Get-ChildItem (Join-Path $Sdk 'build-tools') -Directory | Sort-Object Name -Descending | Select-Object -First 1
        if ($null -ne $bt) { $pathParts += $bt.FullName }
    }
    if (-not [string]::IsNullOrWhiteSpace($env:JAVA_HOME)) { $pathParts += (Join-Path $env:JAVA_HOME 'bin') }
    $env:PATH = ($pathParts -join ';') + ';' + $env:PATH

    # Ensure a debug keystore exists at a runner-independent path and point gradle
    # at it. This is the DEBUG keystore (alias androiddebugkey / android), used to
    # sign the release APK because no production keystore is provisioned.
    $ks = Join-Path $env:USERPROFILE '.android/debug.keystore'
    if (-not (Test-Path $ks)) {
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $ks) | Out-Null
        $keytool = Join-Path $env:JAVA_HOME 'bin/keytool.exe'
        if (-not (Test-Path $keytool)) { throw "找不到 keytool：$keytool（JAVA_HOME 未就绪）" }
        Write-Host "==> 生成 debug keystore：$ks"
        $ksArgs = @('-genkeypair', '-v', '-keystore', $ks,
            '-storepass', 'android', '-keypass', 'android',
            '-alias', 'androiddebugkey', '-keyalg', 'RSA', '-keysize', '2048',
            '-validity', '10000', '-dname', 'CN=Android Debug,O=Android,C=US')
        $code = Invoke-Native { & $keytool @ksArgs }
        if ($code -ne 0) { throw "生成 debug keystore 失败（退出码 $code）" }
    }
    $env:YANBAN_DEBUG_KEYSTORE = $ks

    $appDir = Join-Path $RepoRoot 'apps/yanban-mobile'
    $node = Get-Command node -ErrorAction SilentlyContinue
    $cli = Resolve-TauriCli -AppDir $appDir

    # Nothing found: install the pinned CLI globally, then locate it via npm root -g.
    if ($null -eq $cli) {
        $npm = Get-Command npm -ErrorAction SilentlyContinue
        if ($null -ne $npm) {
            Write-Host "==> 未找到 @tauri-apps/cli，执行 npm install -g @tauri-apps/cli@2.13.1"
            $code = Invoke-Native { & npm install -g '@tauri-apps/cli@2.13.1' }
            if ($code -ne 0) { throw "npm install -g @tauri-apps/cli@2.13.1 失败（退出码 $code）" }
            $rootG = (& npm root -g 2>$null)
            if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($rootG)) {
                $candidate = Join-Path $rootG.Trim() '@tauri-apps/cli/tauri.js'
                if (Test-Path $candidate) { $cli = (Resolve-Path $candidate).Path }
            }
        }
    }

    Push-Location $appDir
    try {
        if ($null -ne $cli -and $null -ne $node) {
            $env:YANBAN_TAURI_CLI_JS = $cli
            Write-Host "==> node $cli android build --apk -t aarch64 armv7（SDK=$Sdk）"
            $code = Invoke-Native { & node $cli android build --apk -t aarch64 armv7 }
            if ($code -ne 0) { throw "tauri android build 失败（退出码 $code）" }
        }
        else {
            Write-Host "==> 未找到 node 或 @tauri-apps/cli，回退 cargo tauri android build（SDK=$Sdk）"
            $code = Invoke-Native { & cargo tauri android build }
            if ($code -ne 0) { throw "tauri android build 失败（退出码 $code；请安装 node 与 @tauri-apps/cli@2.13.1，或确保 cargo tauri 可用）" }
        }
    }
    finally {
        Pop-Location
    }

    $apk = Join-Path $RepoRoot 'apps/yanban-mobile/src-tauri/gen/android/app/build/outputs/apk/universal/release/app-universal-release.apk'
    if (-not (Test-Path $apk)) {
        $apkRoot = Join-Path $RepoRoot 'apps/yanban-mobile/src-tauri/gen/android/app/build/outputs/apk'
        if (Test-Path $apkRoot) {
            $found = Get-ChildItem $apkRoot -Recurse -Filter *.apk | Sort-Object LastWriteTime -Descending | Select-Object -First 1
            if ($null -ne $found) { $apk = $found.FullName }
        }
    }
    if (-not (Test-Path $apk)) { throw "构建后找不到 APK（期望 universal release APK）" }

    New-Item -ItemType Directory -Force -Path $ReleaseAssets | Out-Null
    $apkAsset = Join-Path $ReleaseAssets "yanban-$Version.apk"
    Copy-Item $apk $apkAsset -Force

    Write-Host ""
    Write-Host "APK 资产（上传）：$apkAsset"
    [pscustomobject]@{
        Version = $Version
        Apk     = $apkAsset
        Cli     = $cli
    }
}
finally {
    Pop-Location
}
