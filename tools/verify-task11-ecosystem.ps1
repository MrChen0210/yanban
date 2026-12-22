# Task 11 verification: expert/skill/connector/plugin ecosystem, built-in skill
# packs, skills.sh market, AgentShield, real GUI screenshots and the full
# regression suite. No mock servers and no headless window are used.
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

    function Invoke-Native {
        param([scriptblock]$Command)
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try { & $Command } finally { $ErrorActionPreference = $previous }
    }
    function Stop-RelatedOrphans {
        foreach ($name in @('yanban-desktop.exe', 'yanban-assistant.exe', 'yanban-relay.exe')) {
            try { taskkill /IM $name /T /F 2>$null | Out-Null } catch {}
        }
    }

    Write-Host '== 0. stop stale desktop/assistant/relay processes ==' -ForegroundColor Cyan
    Stop-RelatedOrphans
    Start-Sleep -Milliseconds 700
    New-Item -ItemType Directory -Force -Path 'D:\Temp\opencode' | Out-Null

    Write-Host '== 1. cargo check --workspace ==' -ForegroundColor Cyan
    Invoke-Native { cargo check --workspace }
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    if (-not $SkipCargoTest) {
        Write-Host '== 2. cargo test --workspace --no-fail-fast ==' -ForegroundColor Cyan
        $testLog = 'D:\Temp\opencode\task11-cargo-test.log'
        Invoke-Native { cargo test --workspace --no-fail-fast 2>&1 | Tee-Object -FilePath $testLog }
        if ($LASTEXITCODE -ne 0) { throw "cargo test --workspace failed with exit code $LASTEXITCODE" }
        Get-Content -LiteralPath $testLog | Select-String -Pattern 'test result:' | ForEach-Object { Write-Host $_.Line.Trim() }
    }

    Write-Host '== 3. build desktop shell and core binaries ==' -ForegroundColor Cyan
    Invoke-Native { cargo build -p yanban-desktop }
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    Invoke-Native { cargo build -p yanban-core --bins }
    if ($LASTEXITCODE -ne 0) { throw "core binaries build failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. real GUI verification (WebView2 CDP + real skills.sh + real online expert + real Magpie) ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task11-ui.js' -TimeoutSec 2400

    $resultPath = 'D:\Temp\opencode\task11-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'task11 GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw 'task11 GUI result JSON reports ok=false' }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("Task 11 GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green
    Write-Host ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) -ForegroundColor Green

    if (-not $SkipRegression) {
        Write-Host '== 5. full regression suite ==' -ForegroundColor Cyan
        $regressions = @(
            'verify-phase1-chat.ps1',
            'verify-task2-models.ps1',
            'verify-task3-permissions.ps1',
            'verify-task4-providers.ps1',
            'verify-task5-pairing.ps1',
            'verify-task6-settings.ps1',
            'verify-task7-browser.ps1',
            'verify-task8-orchestration.ps1',
            'verify-task9-rework.ps1',
            'verify-task10-knowledge.ps1'
        )
        foreach ($script in $regressions) {
            Write-Host ("-- {0} --" -f $script) -ForegroundColor Cyan
            $path = Join-Path $PSScriptRoot $script
            $childArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $path)
            if ($script -in @('verify-task5-pairing.ps1', 'verify-task6-settings.ps1', 'verify-task7-browser.ps1', 'verify-task8-orchestration.ps1', 'verify-task9-rework.ps1', 'verify-task10-knowledge.ps1')) {
                $childArgs += @('-SkipCargoTest', '-SkipRegression')
            }
            & powershell @childArgs
            if ($LASTEXITCODE -ne 0) {
                Write-Host ("{0} failed once (exit {1}); retrying after cleanup..." -f $script, $LASTEXITCODE) -ForegroundColor Yellow
                Stop-RelatedOrphans
                Start-Sleep -Seconds 2
                & powershell @childArgs
                if ($LASTEXITCODE -ne 0) { throw "$script failed with exit code $LASTEXITCODE after retry" }
            }
            Start-Sleep -Milliseconds 800
        }
    }

    Write-Host 'ALL TASK11 CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    Pop-Location
}
