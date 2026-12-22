# Task 13 verification: rework package (connector cleanup, B25 copy, B28 pairing,
# login without SMS, B07 manual proxy, browser panel B36–B39, responsive layout,
# settings menu composition, WorkBuddy dual-state regression). Watchdog + orphan cleanup.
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
        $testLog = 'D:\Temp\opencode\task13-cargo-test.log'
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

    Write-Host '== 3. build desktop shell and core binaries ==' -ForegroundColor Cyan
    Invoke-Native { cargo build -p yanban-desktop }
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    Invoke-Native { cargo build -p yanban-core --bins }
    if ($LASTEXITCODE -ne 0) { throw "core binaries build failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. real GUI verification ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task13-ui.js' -TimeoutSec 2400

    $resultPath = 'D:\Temp\opencode\task13-verify-result.json'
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
        Write-Host '== 5. full regression (nested scripts use -SkipRegression) ==' -ForegroundColor Cyan
        $scripts = @(
            @{ Name = 'verify-phase1-chat.ps1'; Skip = $false },
            @{ Name = 'verify-task2-models.ps1'; Skip = $false },
            @{ Name = 'verify-task3-permissions.ps1'; Skip = $false },
            @{ Name = 'verify-task4-providers.ps1'; Skip = $false },
            @{ Name = 'verify-task5-pairing.ps1'; Skip = $true },
            @{ Name = 'verify-task6-settings.ps1'; Skip = $true },
            @{ Name = 'verify-task7-browser.ps1'; Skip = $true },
            @{ Name = 'verify-task8-orchestration.ps1'; Skip = $true },
            @{ Name = 'verify-task9-rework.ps1'; Skip = $true },
            @{ Name = 'verify-task10-knowledge.ps1'; Skip = $true },
            @{ Name = 'verify-task11-ecosystem.ps1'; Skip = $true },
            @{ Name = 'verify-task12-auth.ps1'; Skip = $true }
        )
        foreach ($script in $scripts) {
            Write-Host ("-- {0} --" -f $script.Name) -ForegroundColor Cyan
            $path = Join-Path $PSScriptRoot $script.Name
            if ($script.Skip) { & $path -SkipRegression } else { & $path }
        }
    }

    Write-Host 'ALL TASK13 REWORK CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    Pop-Location
}