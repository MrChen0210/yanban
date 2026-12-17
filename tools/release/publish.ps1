<#
.SYNOPSIS
  发布研伴 1.2.0 到 GitHub Release（固定上传 4 类资产）。

.DESCRIPTION
  按设计 §8.4/§13.1/§13.2：Release 固定资产（恒定 4 类）：
    release-assets/yanban-<ver>-setup.exe
    release-assets/yanban-<ver>.apk
    release-assets/SHA256SUMS.txt
    release-assets/update-stable.json

  1.2.0 相比 1.1.1 的差异：**不再上传 desktop.exe**（desktop.exe 仅作 setup 内嵌 payload/verify 探针）。
  使用前请确认 make-manifest.ps1 已生成真正的 update-stable.json（含经 verify 的 Release）。
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Version,

    [string]$ReleaseAssets = (Join-Path (Split-Path -Parent (Split-Path -Parent $PSScriptRoot)) 'release-assets'),

    [string]$NotesFile = '',

    # 预发布标记（可选，如 rc）
    [switch]$Prerelease
)

$ErrorActionPreference = 'Stop'

# Run a native command without letting its stderr lines become a terminating
# NativeCommandError under $ErrorActionPreference='Stop' (Windows PowerShell 5.1).
# gh writes progress/info to stderr. Returns the real exit code.
function Invoke-Native {
    param([scriptblock]$Command)
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & $Command 2>&1 | ForEach-Object { Write-Host $_ }
    $code = $LASTEXITCODE
    $ErrorActionPreference = $previous
    return $code
}

$RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$Tag = "v$Version"

Push-Location $RepoRoot
try {
    if ($Version -notmatch '^\d+\.\d+\.\d+$') { throw "版本号必须为 x.y.z，收到：$Version" }

    $setup = Join-Path $ReleaseAssets "yanban-$Version-setup.exe"
    $apk = Join-Path $ReleaseAssets "yanban-$Version.apk"
    $sums = Join-Path $ReleaseAssets 'SHA256SUMS.txt'
    $stable = Join-Path $ReleaseAssets 'update-stable.json'

    $assets = @($setup, $apk, $sums, $stable)
    foreach ($a in $assets) {
        if (-not (Test-Path $a)) { throw "缺少发布资产：$a（请先运行 build-*.ps1 与 make-manifest.ps1）" }
    }

    # 明确禁止把 desktop.exe 作为资产上传（1.2.0 规则）。
    $strayDesktop = Get-ChildItem $ReleaseAssets -Filter '*-desktop.exe' -ErrorAction SilentlyContinue
    if ($null -ne $strayDesktop) {
        throw "release-assets 中存在 desktop.exe（禁止上传）：$($strayDesktop.Name)。1.2.0 只发布 setup.exe/apk/SHA256SUMS/update-stable.json"
    }

    # 校验 SHA256SUMS 至少覆盖 setup 与 apk 与 update-stable.json。
    $sumsText = Get-Content $sums -Raw
    foreach ($name in @((Split-Path -Leaf $setup), (Split-Path -Leaf $apk), 'update-stable.json')) {
        if ($sumsText -notmatch [regex]::Escape($name)) {
            throw "SHA256SUMS.txt 未覆盖 $name；请重新运行 make-manifest.ps1"
        }
    }

    if ([string]::IsNullOrWhiteSpace($NotesFile)) {
        $candidate = Join-Path $RepoRoot "release/$Version/RELEASE_NOTES-$Version.md"
        if (Test-Path $candidate) { $NotesFile = $candidate }
    }
    $assetNames = $assets | ForEach-Object { Split-Path -Leaf $_ }

    # Does the release already exist? Support refreshing a published release
    # (upload --clobber + edit notes) as well as a fresh create.
    $exists = $false
    & gh release view $Tag --json tagName 2>$null | Out-Null
    if ($LASTEXITCODE -eq 0) { $exists = $true }

    if ($exists) {
        Write-Host "==> Release $Tag 已存在：gh release upload（--clobber 覆盖 4 类资产）"
        $code = Invoke-Native { & gh release upload $Tag @assets --clobber }
        if ($code -ne 0) { throw "gh release upload 失败（退出码 $code）" }
        $editArgs = @('release', 'edit', $Tag)
        if (-not [string]::IsNullOrWhiteSpace($NotesFile)) {
            if (-not (Test-Path $NotesFile)) { throw "找不到发布说明文件：$NotesFile" }
            $editArgs += @('--notes-file', $NotesFile)
        }
        else {
            $editArgs += @('--notes', "研伴 $Version")
        }
        if ($Prerelease) { $editArgs += '--prerelease' }
        $code = Invoke-Native { & gh @editArgs }
        if ($code -ne 0) { throw "gh release edit 失败（退出码 $code）" }
    }
    else {
        Write-Host "==> gh release create $Tag（4 类资产）"
        $ghArgs = @('release', 'create', $Tag, '--title', "研伴 $Version", '--target', (git rev-parse --abbrev-ref HEAD))
        if (-not [string]::IsNullOrWhiteSpace($NotesFile)) {
            if (-not (Test-Path $NotesFile)) { throw "找不到发布说明文件：$NotesFile" }
            $ghArgs += @('--notes-file', $NotesFile)
        }
        else {
            $ghArgs += @('--notes', "研伴 $Version")
        }
        if ($Prerelease) { $ghArgs += '--prerelease' }
        $ghArgs += $assets
        $code = Invoke-Native { & gh @ghArgs }
        if ($code -ne 0) { throw "gh release create 失败（退出码 $code）" }
    }

    Write-Host ""
    Write-Host "已发布 $Tag（4 类资产）："
    $assetNames | ForEach-Object { Write-Host "  - $_" }
    [pscustomobject]@{ Tag = $Tag; Assets = $assetNames }
}
finally {
    Pop-Location
}
