# Task 16 verification: B01–B11 general/personal options plus B33/B34 data management.
# Real WebView2 GUI + registry/powercfg evidence + restart persistence.
# Writes D:\Temp\opencode\task16-verify-result.json and task16-verify.log.
param(
    [switch]$SkipCargoTest,
    [switch]$SkipRegression,
    [switch]$SkipBuild
)
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '2'
$env:RUST_TEST_THREADS = '1'
$root = Split-Path -Parent $PSScriptRoot
$resultPath = 'D:\Temp\opencode\task16-verify-result.json'
$stageLog = 'D:\Temp\opencode\task16-verify.log'
Push-Location $root
$currentStage = 'startup'
try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    . (Join-Path $PSScriptRoot 'verify-common.ps1')
    New-Item -ItemType Directory -Force -Path 'D:\Temp\opencode' | Out-Null
    Remove-Item -LiteralPath $stageLog -Force -ErrorAction SilentlyContinue
    function Write-Stage {
        param([string]$Message, [string]$Color = 'Cyan')
        Write-VerifyLogLine -Path $stageLog -Line $Message
        Write-Host $Message -ForegroundColor $Color
    }
    function Invoke-Native {
        param([scriptblock]$Command)
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try { & $Command } finally { $ErrorActionPreference = $previous }
    }

    $currentStage = '0. stop stale yanban processes'
    Write-Stage '== 0. stop stale yanban processes =='
    Stop-YanbanDesktop
    Remove-Item -LiteralPath $resultPath -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 700

    $currentStage = '1. cargo check --workspace'
    Write-Stage '== 1. cargo check --workspace =='
    Invoke-Native { cargo check --workspace }
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    if (-not $SkipCargoTest) {
        $currentStage = '2. cargo test --workspace'
        Write-Stage '== 2. cargo test --workspace --no-fail-fast =='
        $testLog = 'D:\Temp\opencode\task16-cargo-test.log'
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            cargo test --workspace --no-fail-fast 2>&1 | Tee-Object -FilePath $testLog
            $testExit = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $previous
        }
        if ($testExit -ne 0) { throw "cargo test --workspace failed with exit code $testExit" }
        Select-String -Path $testLog -Pattern 'test result:' | ForEach-Object { Write-Host $_.Line.Trim() }
    } else {
        Write-Stage '== 2. cargo test skipped (-SkipCargoTest) ==' 'Yellow'
    }

    if (-not $SkipBuild) {
        $currentStage = '3. build desktop shell'
        Write-Stage '== 3. build desktop shell =='
        Stop-YanbanDesktop
        Start-Sleep -Milliseconds 500
        Invoke-Native { cargo build -p yanban-desktop }
        if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    }

    $currentStage = '4. real GUI/system verification'
    Write-Stage '== 4. real GUI/system verification =='
    Remove-Item -LiteralPath $resultPath -Force -ErrorAction SilentlyContinue
    Invoke-NodeGuiVerify -Script 'tools/verify-task16-ui.js' -TimeoutSec 1800 -LogPath 'D:\Temp\opencode\task16-ui-node.log'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw ('GUI result JSON reports ok=false: ' + $result.error) }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Stage ("GUI checks: {0}/{1} passed" -f $passed, $total) 'Green'
    Write-Stage ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) 'Green'

    if (-not $SkipRegression) {
        $currentStage = '5. full regression'
        Write-Stage '== 5. full regression (tasks 1–15) =='
        $scripts = @(
            'verify-phase1-chat.ps1', 'verify-task2-models.ps1', 'verify-task3-permissions.ps1',
            'verify-task4-providers.ps1', 'verify-task5-pairing.ps1', 'verify-task6-settings.ps1',
            'verify-task7-browser.ps1', 'verify-task8-orchestration.ps1', 'verify-task9-rework.ps1',
            'verify-task10-knowledge.ps1', 'verify-task11-ecosystem.ps1', 'verify-task12-auth.ps1',
            'verify-task13-rework.ps1', 'verify-task14-redaction.ps1', 'verify-task15-tray-update.ps1'
        )
        foreach ($name in $scripts) {
            $currentStage = '5. regression ' + $name
            Write-Stage ("-- {0} --" -f $name)
            $path = Join-Path $PSScriptRoot $name
            $parameters = (Get-Command $path).Parameters.Keys
            $forward = @()
            if ($parameters -contains 'SkipCargoTest') { $forward += '-SkipCargoTest' }
            if ($parameters -contains 'SkipRegression') { $forward += '-SkipRegression' }
            if ($parameters -contains 'SkipFixtureBuild') { $forward += '-SkipFixtureBuild' }
            & $path @forward
            Write-Stage ("-- {0} OK --" -f $name) 'Green'
        }
        Write-Stage '== 5. full regression complete ==' 'Green'
    } else {
        Write-Stage '== 5. full regression skipped (-SkipRegression) ==' 'Yellow'
    }

    $currentStage = 'complete'
    Write-Stage 'ALL TASK16 CHECKS PASSED' 'Green'
} catch {
    $message = "TASK16 VERIFY FAILED at stage [$currentStage]: $($_.Exception.Message)"
    try { Write-VerifyLogLine -Path $stageLog -Line $message -ToError } catch {}
    [Console]::Error.WriteLine($message)
    throw
} finally {
    try { Stop-YanbanDesktop } catch {}
    try { Write-VerifyLogLine -Path $stageLog -Line '[finally] cleanup complete' } catch {}
    Pop-Location
}