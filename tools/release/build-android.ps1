<#
.SYNOPSIS
  构建研伴 1.2.0 Android APK。

.DESCRIPTION
  按设计 §8.4/§13.1：优先 `npx --yes @tauri-apps/cli@2.13.1 android build --apk -t aarch64 armv7`
  （便携 SDK = <repo 父目录>/tools/android；无 `cargo tauri` 子命令，仅 npx 不可用时回退 `cargo tauri android build`）。
  产物 -> release-assets/yanban-<ver>.apk（每次同步覆盖）。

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
        if ($null -ne $ndk) { $env:NDK_HOME = $ndk.FullName }
    }

    $pathParts = @()
    if (Test-Path (Join-Path $Sdk 'platform-tools')) { $pathParts += (Join-Path $Sdk 'platform-tools') }
    if (Test-Path (Join-Path $Sdk 'build-tools')) {
        $bt = Get-ChildItem (Join-Path $Sdk 'build-tools') -Directory | Sort-Object Name -Descending | Select-Object -First 1
        if ($null -ne $bt) { $pathParts += $bt.FullName }
    }
    if (-not [string]::IsNullOrWhiteSpace($env:JAVA_HOME)) { $pathParts += (Join-Path $env:JAVA_HOME 'bin') }
    $env:PATH = ($pathParts -join ';') + ';' + $env:PATH

    # Real build command (per 04-test/发布准备报告.md): the portable env has no
    # `cargo tauri` subcommand, so prefer the @tauri-apps/cli via npx; fall back
    # to `cargo tauri android build` only if npx is unavailable.
    $appDir = Join-Path $RepoRoot 'apps/yanban-mobile'
    $npx = Get-Command npx -ErrorAction SilentlyContinue
    Push-Location $appDir
    try {
        if ($null -ne $npx) {
            Write-Host "==> npx --yes @tauri-apps/cli@2.13.1 android build --apk -t aarch64 armv7（SDK=$Sdk）"
            & npx --yes @tauri-apps/cli@2.13.1 android build --apk -t aarch64 armv7
        }
        else {
            Write-Host "==> 未找到 npx，回退 cargo tauri android build（SDK=$Sdk）"
            & cargo tauri android build
        }
        if ($LASTEXITCODE -ne 0) { throw "tauri android build 失败（退出码 $LASTEXITCODE）" }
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
    }
}
finally {
    Pop-Location
}
