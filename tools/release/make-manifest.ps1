<#
.SYNOPSIS
  生成研伴 1.2.0 发布清单 update-stable.json + SHA256SUMS.txt。

.DESCRIPTION
  按设计 §8.4/§13.2：
    yanban-update candidate-production <prodKeys> <ver> <setup> <apk> <rollback> <notes> <url> [min]
        （windows 构件 = setup.exe；sha/签名绑定 setup.exe）
    yanban-update ssh-challenge <prodKeys>
        外部 SSH 验证器据此出具 ssh-attestation（本地演练可用 yanban-update ssh-attestation）
    yanban-update verify <prodKeys> <muse:endpoint> <token> <setup> <payload> <apk> <rollback> <data>
        ★ verify 需要一个正在运行的 headless 候选 app（YANBAN_HEADLESS_VERIFY=1 启动，
          Muse HTTP 在回环端口可用），并用 setup 内嵌的 payload 做运行时探针。
    cp <prodKeys>/release.json -> release-assets/update-stable.json
    生成 SHA256SUMS.txt（setup + apk + update-stable.json）

  生产私钥只按路径只读引用（$PROD_KEYS / -ProdKeys），本脚本从不打印私钥内容。

  诚实边界（§13.3/§20）：CI 环境通常无法运行真实 Muse verify（需运行中候选 app + 本机端口）。
  因此当缺少 SSH 证明 / Muse token / data 目录时，本脚本只完成「candidate-production + ssh-challenge」，
  并打印在本机完成 verify 的精确命令；verify + update-stable.json 由本机执行后再上传。
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)] [string]$Version,
    [Parameter(Mandatory = $true)] [string]$Setup,
    [Parameter(Mandatory = $true)] [string]$Payload,
    [Parameter(Mandatory = $true)] [string]$Apk,
    [Parameter(Mandatory = $true)] [string]$Rollback,
    [Parameter(Mandatory = $true)] [string]$Notes,
    [Parameter(Mandatory = $true)] [string]$UrlPrefix,
    [string]$Min = '1.0.0',

    # 生产密钥目录（release.key/muse.key/ssh.key/trust.json）；默认 $env:PROD_KEYS
    [string]$ProdKeys = $env:PROD_KEYS,

    [string]$ReleaseAssets = (Join-Path (Split-Path -Parent (Split-Path -Parent $PSScriptRoot)) 'release-assets'),

    # 外部 SSH 验证器出具的证明文件（可选）。提供则复制进 $ProdKeys 用于 verify。
    [string]$AttestationFile = '',

    # 本地演练 SSH 证明（仅演练用，生产请用外部验证器）。需要 -PeerHost/-HostKeySha256/-TunnelId。
    [string]$PeerHost = '',
    [string]$HostKeySha256 = '',
    [string]$TunnelId = '',

    # verify 所需的运行中 headless 候选 app 的 Muse 端点 / token / 数据目录。
    [string]$MuseEndpoint = 'http://127.0.0.1:3471',
    [string]$MuseToken = '',
    [string]$DataDir = '',

    [string]$Bin = ''
)

$ErrorActionPreference = 'Stop'
$RepoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)

function Invoke-Checked {
    param([string]$Label, [scriptblock]$Action)
    Write-Host "==> $Label"
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & $Action 2>&1 | ForEach-Object { Write-Host $_ }
    $code = $LASTEXITCODE
    $ErrorActionPreference = $previous
    if ($code -ne 0) { throw "$Label 失败（退出码 $code）" }
}

Push-Location $RepoRoot
try {
    foreach ($pair in @(@('Setup', $Setup), @('Payload', $Payload), @('Apk', $Apk), @('Rollback', $Rollback))) {
        if (-not (Test-Path $pair[1])) { throw "找不到 $($pair[0]) 文件：$($pair[1])" }
    }
    if ([string]::IsNullOrWhiteSpace($ProdKeys)) { throw "缺少生产密钥目录（-ProdKeys 或 `$env:PROD_KEYS）" }
    foreach ($f in @('release.key', 'muse.key', 'trust.json')) {
        if (-not (Test-Path (Join-Path $ProdKeys $f))) { throw "生产密钥目录缺少 $f：$ProdKeys" }
    }
    $UrlPrefix = $UrlPrefix.TrimEnd('/')

    if ([string]::IsNullOrWhiteSpace($Bin)) {
        Invoke-Checked "构建 yanban-update（release）" { & cargo build -p yanban-core --bin yanban-update --release }
        $Bin = Join-Path $RepoRoot 'target/release/yanban-update.exe'
    }
    if (-not (Test-Path $Bin)) { throw "找不到 yanban-update：$Bin" }

    # 1) 生产候选（windows = setup.exe）
    Invoke-Checked "candidate-production（windows=setup.exe）" {
        & $Bin candidate-production $ProdKeys $Version $Setup $Apk $Rollback $Notes $UrlPrefix $Min
    }

    # 2) 新鲜 SSH 挑战
    Invoke-Checked "ssh-challenge" { & $Bin ssh-challenge $ProdKeys }

    # 3) 解析 SSH 证明
    $attestationPath = Join-Path $ProdKeys 'ssh-attestation.json'
    $haveAttestation = $false
    if (-not [string]::IsNullOrWhiteSpace($AttestationFile)) {
        if (-not (Test-Path $AttestationFile)) { throw "找不到 SSH 证明文件：$AttestationFile" }
        Copy-Item $AttestationFile $attestationPath -Force
        $haveAttestation = $true
        Write-Host "已导入外部 SSH 证明：$AttestationFile"
    }
    elseif ($env:YANBAN_LOCAL_SSH_ATTESTATION -eq '1') {
        if ([string]::IsNullOrWhiteSpace($PeerHost) -or [string]::IsNullOrWhiteSpace($HostKeySha256) -or [string]::IsNullOrWhiteSpace($TunnelId)) {
            throw "本地演练 SSH 证明需要 -PeerHost / -HostKeySha256 / -TunnelId"
        }
        Invoke-Checked "ssh-attestation（本地演练）" { & $Bin ssh-attestation $ProdKeys $PeerHost $HostKeySha256 $TunnelId }
        $haveAttestation = $true
    }

    $needVerify = $haveAttestation -and (-not [string]::IsNullOrWhiteSpace($MuseToken)) -and (-not [string]::IsNullOrWhiteSpace($DataDir))

    if (-not $needVerify) {
        Write-Host ""
        Write-Host "== 已生成生产候选清单 + 新鲜 SSH 挑战，尚未 verify =="
        Write-Host "剩余步骤需在本机（带运行中的 headless 候选 app）执行："
        Write-Host "  1) 取得外部 SSH 验证器签名的 ssh-attestation.json，放到：$attestationPath"
        Write-Host "     （或用 -AttestationFile 传入；本地演练可设 `$env:YANBAN_LOCAL_SSH_ATTESTATION=1 并给出 -PeerHost/-HostKeySha256/-TunnelId）"
        Write-Host "  2) 启动 headless 候选 app（用 setup 内嵌的 payload 运行，设置 YANBAN_HEADLESS_VERIFY=1 及 Muse 端口/令牌）"
        Write-Host "  3) 运行 verify（setup + payload + apk + rollback + data）后，release.json 即为 update-stable.json："
        Write-Host "     $Bin verify `"$ProdKeys`" `"$MuseEndpoint`" `<token>` `"$Setup`" `"$Payload`" `"$Apk`" `"$Rollback`" `"<data>`""
        Write-Host "  4) 复制 `"$ProdKeys\release.json`" -> `"$ReleaseAssets\update-stable.json`" 并生成 SHA256SUMS.txt"
        return
    }

    # 4) 真实 Muse 四项 verify（需运行中的候选 app）
    Invoke-Checked "verify（真实 Muse + SQL/SSH 四项）" {
        & $Bin verify $ProdKeys $MuseEndpoint $MuseToken $Setup $Payload $Apk $Rollback $DataDir
    }

    # 5) release.json -> update-stable.json
    $releaseJson = Join-Path $ProdKeys 'release.json'
    if (-not (Test-Path $releaseJson)) { throw "verify 后缺少 release.json：$releaseJson" }
    New-Item -ItemType Directory -Force -Path $ReleaseAssets | Out-Null
    $stable = Join-Path $ReleaseAssets 'update-stable.json'
    Copy-Item $releaseJson $stable -Force

    # 6) SHA256SUMS.txt over setup + apk + update-stable.json
    $lines = @()
    foreach ($p in @($Setup, $Apk, $stable)) {
        $hash = (Get-FileHash $p -Algorithm SHA256).Hash.ToLower()
        $lines += ("{0}  {1}" -f $hash, (Split-Path -Leaf $p))
    }
    $sumsPath = Join-Path $ReleaseAssets 'SHA256SUMS.txt'
    Set-Content -Path $sumsPath -Value $lines -Encoding ascii

    Write-Host ""
    Write-Host "update-stable.json：$stable"
    Write-Host "SHA256SUMS.txt   ：$sumsPath"
    [pscustomobject]@{
        UpdateStable = $stable
        Sha256Sums   = $sumsPath
        Setup        = $Setup
        Apk          = $Apk
    }
}
finally {
    Pop-Location
}
