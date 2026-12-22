# Task 5 verification: pairing master control, assistant list, real MCP pairing,
# permission enforcement, custom MCP assistant, 8-digit pairing instruction and regression suites.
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

    Write-Host '== 0. stop any stale desktop/assistant/relay process ==' -ForegroundColor Cyan
    try { taskkill /IM yanban-desktop.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    Start-Sleep -Milliseconds 600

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
        $testLog = 'D:\Temp\opencode\task5-cargo-test.log'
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
        $summaries = Select-String -Path $testLog -Pattern 'test result:' | ForEach-Object { $_.Line.Trim() }
        Write-Host '== cargo test summary ==' -ForegroundColor Green
        $summaries | ForEach-Object { Write-Host $_ }
    }

    Write-Host '== 3. build desktop and core binaries ==' -ForegroundColor Cyan
    Invoke-Native { cargo build -p yanban-desktop }
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    Invoke-Native { cargo build -p yanban-core --bins }
    if ($LASTEXITCODE -ne 0) { throw "core binaries build failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. real GUI (WebView2 CDP) + real pairing link verification (8-digit code, no QR) ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task5-ui.js' -TimeoutSec 1500

    $resultPath = 'D:\Temp\opencode\task5-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw 'GUI result JSON reports ok=false' }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green
    Write-Host ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) -ForegroundColor Green
    Write-Host '== failure modes ==' -ForegroundColor Green
    $result.failureModes.PSObject.Properties | ForEach-Object {
        Write-Host ("{0}: {1}" -f $_.Name, $_.Value.message)
    }
    Write-Host ("B28 接入指令：含码={0} / 二维码已移除={1}" -f $result.pairing_instruction.contains_code, $result.pairing_instruction.qr_removed) -ForegroundColor Green

    if (-not $SkipRegression) {
        Write-Host '== 5. regression: verify-phase1-chat / verify-task2-models / verify-task3-permissions / verify-task4-providers ==' -ForegroundColor Cyan
        foreach ($script in @('verify-phase1-chat.ps1', 'verify-task2-models.ps1', 'verify-task3-permissions.ps1', 'verify-task4-providers.ps1')) {
            Write-Host ("-- {0} --" -f $script) -ForegroundColor Cyan
            & (Join-Path $PSScriptRoot $script)
        }
    }

    Write-Host 'ALL TASK5 PAIRING CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    Pop-Location
}
