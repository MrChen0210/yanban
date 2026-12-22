# Task 2 verification: real model catalogue, channel semantics, Magpie import,
# thinking levels, persistence, usage panel and real GUI screenshots.
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '4'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    . (Join-Path $PSScriptRoot 'verify-common.ps1')

    Write-Host '== 1. Magpie raw catalogue ==' -ForegroundColor Cyan
    $gateway = Invoke-RestMethod -Uri 'http://127.0.0.1:3425/v1/models' -TimeoutSec 5
    Write-Host ("GET /v1/models -> {0} models" -f $gateway.data.Count)
    foreach ($model in $gateway.data) {
        Write-Host ("  {0} | levels={1}" -f $model.id, (($model.reasoning_levels) -join ','))
    }

    Write-Host '== 2. cargo check --workspace ==' -ForegroundColor Cyan
    cargo check --workspace
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    Write-Host '== 3. core tests (catalogue + channel semantics + Magpie rules + usage) ==' -ForegroundColor Cyan
    cargo test -p yanban-core --lib model_registry
    if ($LASTEXITCODE -ne 0) { throw "model_registry tests failed with exit code $LASTEXITCODE" }
    cargo test -p yanban-core --lib magpie
    if ($LASTEXITCODE -ne 0) { throw "magpie tests failed with exit code $LASTEXITCODE" }
    cargo test -p yanban-core --lib usage
    if ($LASTEXITCODE -ne 0) { throw "usage tests failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. live Magpie conversation chain (SSE + persistence + restart) ==' -ForegroundColor Cyan
    cargo test -p yanban-core --test live_gateway live_chat_chain_streams_persists_and_restores -- --nocapture
    if ($LASTEXITCODE -ne 0) { throw "live Magpie chain failed with exit code $LASTEXITCODE" }

    Write-Host '== 5. build desktop shell ==' -ForegroundColor Cyan
    cargo build -p yanban-desktop
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }

    Write-Host '== 6. real GUI (WebView2 CDP): picker/settings/Magpie/usage/recent/restart ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task2-ui.js' -TimeoutSec 1200

    $resultPath = 'D:\Temp\opencode\task2-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw 'GUI result JSON reports ok=false' }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green

    Write-Host 'ALL TASK2 MODEL CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    Pop-Location
}
