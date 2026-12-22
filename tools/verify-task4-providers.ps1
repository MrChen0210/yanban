# Task 4 verification: provider page, real CLI probing, SQLite provider store,
# environment injection, three-step add flow and model-picker rail sync.
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '4'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    . (Join-Path $PSScriptRoot 'verify-common.ps1')

    Write-Host '== 0. stop any stale desktop process ==' -ForegroundColor Cyan
    try { taskkill /IM yanban-desktop.exe /T /F 2>$null | Out-Null } catch {}
    Start-Sleep -Milliseconds 600

    Write-Host '== 1. cargo check --workspace ==' -ForegroundColor Cyan
    cargo check --workspace
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    Write-Host '== 2. local_agent CLI probe / SQLite provider store / env injection tests ==' -ForegroundColor Cyan
    cargo test -p yanban-core --lib local_agent -- --nocapture
    if ($LASTEXITCODE -ne 0) { throw "local_agent tests failed with exit code $LASTEXITCODE" }

    Write-Host '== 3. model registry regression tests ==' -ForegroundColor Cyan
    cargo test -p yanban-core --lib model_registry
    if ($LASTEXITCODE -ne 0) { throw "model_registry tests failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. cargo test --workspace --no-fail-fast ==' -ForegroundColor Cyan
    cargo test --workspace --no-fail-fast
    if ($LASTEXITCODE -ne 0) { throw "cargo test --workspace failed with exit code $LASTEXITCODE" }

    Write-Host '== 5. build desktop shell ==' -ForegroundColor Cyan
    cargo build -p yanban-desktop
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }

    Write-Host '== 6. real GUI verification (WebView2 CDP, real provider page and CLI probes) ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task4-ui.js' -TimeoutSec 1200

    $resultPath = 'D:\Temp\opencode\task4-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw 'GUI result JSON reports ok=false' }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green
    Write-Host ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) -ForegroundColor Green
    Write-Host "== CLI probe table ==" -ForegroundColor Green
    $result.cli | Format-Table kind, installed, version, login, models, status -AutoSize | Out-String | Write-Host

    Write-Host 'ALL TASK4 PROVIDER CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    Pop-Location
}
