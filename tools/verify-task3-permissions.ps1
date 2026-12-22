# Task 3 verification: four permission modes, centralized rule table, approval
# gate, timeout default-deny, audit log, persistence and real GUI evidence.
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

    Write-Host '== 2. permission rule table + gate + audit unit tests ==' -ForegroundColor Cyan
    cargo test -p yanban-core --lib permission
    if ($LASTEXITCODE -ne 0) { throw "permission unit tests failed with exit code $LASTEXITCODE" }

    Write-Host '== 3. permission preference persistence tests ==' -ForegroundColor Cyan
    cargo test -p yanban-core --lib permission_mode_defaults_to_full_access_and_roundtrips
    if ($LASTEXITCODE -ne 0) { throw "permission preference tests failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. build desktop shell ==' -ForegroundColor Cyan
    cargo build -p yanban-desktop
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }

    Write-Host '== 5. real GUI verification (WebView2 CDP, real model tool calls) ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task3-ui.js' -TimeoutSec 1200

    $resultPath = 'D:\Temp\opencode\task3-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw 'GUI result JSON reports ok=false' }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green
    Write-Host ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) -ForegroundColor Green
    Write-Host ("Audit log: {0}" -f $result.auditPath) -ForegroundColor Green

    Write-Host 'ALL TASK3 PERMISSION CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    Pop-Location
}
