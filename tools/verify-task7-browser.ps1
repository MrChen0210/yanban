# Task 7 verification: real built-in browser/CDP, external extension heartbeat
# bridge, device registry pairing/disconnect, real GUI screenshots, then the full
# task1-6 regression suite. Bounded child processes are cleaned up on failure.
param(
    [switch]$SkipCargoTest,
    [switch]$SkipRegression
)
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '4'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    . (Join-Path $PSScriptRoot 'verify-common.ps1')

    Write-Host '== 0. stop stale yanban processes ==' -ForegroundColor Cyan
    try { taskkill /IM yanban-desktop.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    Start-Sleep -Milliseconds 700

    function Invoke-Native {
        param([scriptblock]$Command)
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try { & $Command } finally { $ErrorActionPreference = $previous }
    }

    Write-Host '== 1. cargo check --workspace ==' -ForegroundColor Cyan
    Invoke-Native { cargo check --workspace }
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    if (-not $SkipCargoTest) {
        Write-Host '== 2. cargo test --workspace --no-fail-fast ==' -ForegroundColor Cyan
        $testLog = 'D:\Temp\opencode\task7-cargo-test.log'
        New-Item -ItemType Directory -Force -Path 'D:\Temp\opencode' | Out-Null
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            cargo test --workspace --no-fail-fast 2>&1 | Tee-Object -FilePath $testLog
            $testExit = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $previous
        }
        if ($testExit -ne 0) { throw "cargo test --workspace failed with exit code $testExit" }
        Write-Host '== cargo test summary ==' -ForegroundColor Green
        Select-String -Path $testLog -Pattern 'test result:' | ForEach-Object { Write-Host $_.Line.Trim() }
    }

    Write-Host '== 3. build desktop shell and device test client ==' -ForegroundColor Cyan
    Invoke-Native { cargo build -p yanban-desktop }
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    Invoke-Native { cargo build -p yanban-core --bins }
    if ($LASTEXITCODE -ne 0) { throw "core binaries build failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. real GUI (WebView2 CDP): browser / extension / device ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task7-ui.js' -TimeoutSec 2400

    $resultPath = 'D:\Temp\opencode\task7-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) {
        $failed = @($result.checks | Where-Object { -not $_.ok })
        throw ('GUI result JSON reports ok=false: ' + (($failed | ForEach-Object { $_.name + ' :: ' + $_.error }) -join ' | '))
    }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green
    Write-Host ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) -ForegroundColor Green

    if (-not $SkipRegression) {
        Write-Host '== 5. regression: phase1 / task2 / task3 / task4 / task5 / task6 ==' -ForegroundColor Cyan
        foreach ($script in @('verify-phase1-chat.ps1', 'verify-task2-models.ps1', 'verify-task3-permissions.ps1', 'verify-task4-providers.ps1', 'verify-task5-pairing.ps1', 'verify-task6-settings.ps1')) {
            Write-Host ("-- {0} --" -f $script) -ForegroundColor Cyan
            & (Join-Path $PSScriptRoot $script)
        }
    }

    Write-Host 'ALL TASK7 BROWSER/DEVICE CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    Pop-Location
}
