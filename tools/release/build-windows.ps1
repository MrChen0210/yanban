<#
.SYNOPSIS
  构建研伴 1.2.0 Windows 发布构件。

.DESCRIPTION
  按设计 §8.4/§13.1：
    1) cargo build -p yanban-desktop --release  -> target/release/yanban-desktop.exe（payload）
    2) YANBAN_DESKTOP_PAYLOAD=<payload>; YANBAN_SETUP_VERSION=<ver>;
       cargo build -p yanban-setup --release     -> target/release/yanban-setup.exe
    3) 资产 = release-assets/yanban-<ver>-setup.exe（仅 setup；不拷贝 desktop.exe）

  输出：Setup（资产，上传）与 Payload（仅供 make-manifest 的 verify 探针，不上传）。
  本脚本不修改版本号（版本由主理人统一 sync）。
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Version,

    # release-assets 目录，默认 <repo>/release-assets
    [string]$ReleaseAssets = (Join-Path (Split-Path -Parent (Split-Path -Parent $PSScriptRoot)) 'release-assets'),

    # 可选：显式指定 payload（默认 target/release/yanban-desktop.exe）
    [string]$Payload = ''
)

$ErrorActionPreference = 'Stop'

# Run a native command without letting its stderr lines (cargo writes
# "Compiling/Finished" + warnings to stderr) become a terminating
# NativeCommandError under $ErrorActionPreference='Stop' (a Windows PowerShell
# 5.1 gotcha). Returns the real exit code for explicit checking.
function Invoke-Native {
    param([scriptblock]$Command)
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & $Command 2>&1 | ForEach-Object { Write-Host $_ }
    $code = $LASTEXITCODE
    $ErrorActionPreference = $previous
    return $code
}

# tools/release -> 仓库根
$RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
Push-Location $RepoRoot
try {
    if ($Version -notmatch '^\d+\.\d+\.\d+$') {
        throw "版本号必须为 x.y.z，收到：$Version"
    }

    Write-Host "==> [1/3] 构建桌面 payload (cargo build -p yanban-desktop --release)"
    $code = Invoke-Native { & cargo build -p yanban-desktop --release }
    if ($code -ne 0) { throw "yanban-desktop 构建失败（退出码 $code）" }
    if ([string]::IsNullOrWhiteSpace($Payload)) {
        $Payload = Join-Path $RepoRoot 'target/release/yanban-desktop.exe'
    }
    if (-not (Test-Path $Payload)) { throw "找不到桌面 payload：$Payload" }

    Write-Host "==> [2/3] 构建安装器（内嵌 payload）(cargo build -p yanban-setup --release)"
    $env:YANBAN_DESKTOP_PAYLOAD = $Payload
    $env:YANBAN_SETUP_VERSION = $Version
    $code = Invoke-Native { & cargo build -p yanban-setup --release }
    if ($code -ne 0) { throw "yanban-setup 构建失败（退出码 $code）" }

    $setupBin = Join-Path $RepoRoot 'target/release/yanban-setup.exe'
    if (-not (Test-Path $setupBin)) { throw "找不到安装器：$setupBin" }
    $payloadSize = (Get-Item $Payload).Length
    if ($payloadSize -lt 1024) {
        throw "payload 过小（$payloadSize 字节），setup 内嵌的 payload 可能是空开发占位；请确认 YANBAN_DESKTOP_PAYLOAD 指向真实构建"
    }

    Write-Host "==> [3/3] 暂存资产（仅 setup；不拷贝 desktop.exe）"
    New-Item -ItemType Directory -Force -Path $ReleaseAssets | Out-Null
    $setupAsset = Join-Path $ReleaseAssets "yanban-$Version-setup.exe"
    Copy-Item $setupBin $setupAsset -Force
    if (-not (Test-Path $setupAsset)) { throw "setup 资产拷贝失败" }

    Write-Host ""
    Write-Host "Setup 资产（上传）：$setupAsset"
    Write-Host "Payload（仅 verify 探针，不上传）：$Payload"
    [pscustomobject]@{
        Version = $Version
        Setup   = $setupAsset
        Payload = $Payload
    }
}
finally {
    [Environment]::SetEnvironmentVariable('YANBAN_DESKTOP_PAYLOAD', $null, 'Process')
    [Environment]::SetEnvironmentVariable('YANBAN_SETUP_VERSION', $null, 'Process')
    Pop-Location
}
