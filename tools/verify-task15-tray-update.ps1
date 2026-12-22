# Task 15 verification: tray/single-instance/close behaviour (7.1), official
# auto-update + What's New (7.2) and About/Help/diagnostics (B35).
# Every stage is appended to D:\Temp\opencode\task15-verify.log immediately;
# child processes have bounded watchdogs that clean up orphans on timeout.
# Writes D:\Temp\opencode\task15-verify-result.json.
param(
    [switch]$SkipCargoTest,
    [switch]$SkipRegression,
    [switch]$SkipFixtureBuild
)
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '2'
# Keep parallel test binaries from starving the orchestration concurrency test on
# a loaded machine; each test still exercises real concurrency internally.
$env:RUST_TEST_THREADS = '1'
$root = Split-Path -Parent $PSScriptRoot
$fixture = 'D:\Temp\opencode\task15-fixture'
$resultPath = 'D:\Temp\opencode\task15-verify-result.json'
$stageLog = 'D:\Temp\opencode\task15-verify.log'
Push-Location $root
$currentStage = 'startup'
$fixtureBuildTouched = $false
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
    function Restore-FixtureSources {
        $backup = Join-Path $fixture 'source-backup'
        if (-not (Test-Path -LiteralPath $backup)) { return }
        $pairs = @(
            @{ Src = 'version.json'; Dst = 'version.json' },
            @{ Src = 'Cargo.toml'; Dst = 'Cargo.toml' },
            @{ Src = 'Cargo.lock'; Dst = 'Cargo.lock' },
            @{ Src = 'apps_yanban-desktop_tauri.conf.json'; Dst = 'apps\yanban-desktop\tauri.conf.json' },
            @{ Src = 'apps_yanban-mobile_src-tauri_tauri.conf.json'; Dst = 'apps\yanban-mobile\src-tauri\tauri.conf.json' }
        )
        foreach ($pair in $pairs) {
            $source = Join-Path $backup $pair.Src
            if (Test-Path -LiteralPath $source) {
                Copy-Item -LiteralPath $source -Destination (Join-Path $root $pair.Dst) -Force -ErrorAction SilentlyContinue
            }
        }
    }
    function Restore-DesktopBinary {
        $old = Join-Path $fixture 'yanban-desktop-old.exe'
        if (Test-Path -LiteralPath $old) {
            Copy-Item -LiteralPath $old -Destination (Join-Path $root 'target\debug\yanban-desktop.exe') -Force -ErrorAction SilentlyContinue
        }
        Remove-Item -LiteralPath (Join-Path $root 'target\debug\Uninstall.exe'), (Join-Path $root 'target\debug\install.json') -Force -ErrorAction SilentlyContinue
        try { reg delete 'HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\cn.yanban.app.setup-acceptance' /f 2>$null | Out-Null } catch {}
    }

    $currentStage = '0. stop stale yanban processes'
    Write-Stage "== 0. stop stale yanban processes =="
    Stop-YanbanDesktop
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    Remove-Item -LiteralPath $resultPath -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 700
    Write-Stage '== 0. stale processes cleaned ==' 'Green'

    $currentStage = '1. cargo check --workspace'
    Write-Stage '== 1. cargo check --workspace =='
    Invoke-Native { cargo check --workspace }
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }
    Write-Stage '== 1. cargo check complete ==' 'Green'

    if (-not $SkipCargoTest) {
        $currentStage = '2. cargo test --workspace'
        Write-Stage '== 2. cargo test --workspace --no-fail-fast =='
        $testLog = 'D:\Temp\opencode\task15-cargo-test.log'
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            cargo test --workspace --no-fail-fast 2>&1 | Tee-Object -FilePath $testLog
            $testExit = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $previous
        }
        if ($testExit -ne 0) { throw "cargo test --workspace failed with exit code $testExit" }
        Write-Stage '== cargo test summary ==' 'Green'
        Select-String -Path $testLog -Pattern 'test result:' | ForEach-Object { Write-Host $_.Line.Trim() }
        Write-Stage '== 2. cargo test complete ==' 'Green'
    } else {
        Write-Stage '== 2. cargo test skipped (-SkipCargoTest) ==' 'Yellow'
    }

    $currentStage = '3a. build desktop shell'
    Write-Stage '== 3a. build desktop shell =='
    Invoke-Native { cargo build -p yanban-desktop }
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    $exePath = Join-Path $root 'target\debug\yanban-desktop.exe'
    $exeInfo = (Get-Item -LiteralPath $exePath).VersionInfo.FileVersion
    if ($exeInfo -ne '1.1.0') {
        # A previous drill may have replaced the binary in place; force a relink
        # from the 1.1.0 sources before building the 1.2.0 fixture.
        Remove-Item -LiteralPath $exePath -Force -ErrorAction SilentlyContinue
        Invoke-Native { cargo build -p yanban-desktop }
        if ($LASTEXITCODE -ne 0) { throw "desktop rebuild failed with exit code $LASTEXITCODE" }
        $exeInfo = (Get-Item -LiteralPath $exePath).VersionInfo.FileVersion
    }
    if ($exeInfo -ne '1.1.0') { throw "expected a 1.1.0 debug shell before the drill, got $exeInfo" }
    Write-Stage '== 3a. desktop shell ready (1.1.0) ==' 'Green'

    $currentStage = '3b. build core binaries'
    Write-Stage '== 3b. build core binaries =='
    Invoke-Native { cargo build -p yanban-core --bins }
    if ($LASTEXITCODE -ne 0) { throw "core binaries build failed with exit code $LASTEXITCODE" }
    Write-Stage '== 3b. core binaries ready ==' 'Green'

    if (-not $SkipFixtureBuild) {
        $currentStage = '3c. build update drill fixture'
        $fixtureBuildTouched = $true
        Write-Stage '== 3c. build update drill fixture =='
        $fixtureScript = Join-Path $PSScriptRoot 'build-task15-update-fixture.ps1'
        $fixtureArgs = @(
            '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', ('"' + $fixtureScript + '"'),
            '-OutputDir', ('"' + $fixture + '"'), '-Version', '1.2.0'
        ) -join ' '
        $fixtureExit = Invoke-LoggedProcess -FilePath 'powershell.exe' -Arguments $fixtureArgs -LogPath 'D:\Temp\opencode\task15-fixture-build.log' -TimeoutSec 900 -Label 'update fixture build' -KillYanbanOnTimeout
        if ($fixtureExit -ne 0) { throw "update fixture build failed with exit code $fixtureExit" }
        Write-Stage '== 3c. update drill fixture ready ==' 'Green'
    } else {
        Write-Stage '== 3c. update drill fixture build skipped (-SkipFixtureBuild) ==' 'Yellow'
    }
    if (-not (Test-Path -LiteralPath (Join-Path $fixture 'yanban-1.2.0-setup.exe'))) { throw 'update fixture setup missing' }

    $currentStage = '4. real GUI/system verification'
    Write-Stage '== 4. real GUI/system verification =='
    Remove-Item -LiteralPath $resultPath -Force -ErrorAction SilentlyContinue
    Invoke-NodeGuiVerify -Script 'tools/verify-task15-ui.js' -TimeoutSec 1200 -LogPath 'D:\Temp\opencode\task15-ui-node.log'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) {
        $failed = @($result.checks | Where-Object { -not $_.ok })
        throw ('GUI result JSON reports ok=false: ' + (($failed | ForEach-Object { $_.name + ' :: ' + $_.error }) -join ' | '))
    }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Stage ("GUI checks: {0}/{1} passed" -f $passed, $total) 'Green'
    Write-Stage ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) 'Green'
    Write-Stage '== 4. real GUI/system verification complete ==' 'Green'

    if (-not $SkipRegression) {
        $currentStage = '5. full regression'
        Write-Stage '== 5. full regression (nested scripts use -SkipRegression) ==' 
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
            @{ Name = 'verify-task12-auth.ps1'; Skip = $true },
            @{ Name = 'verify-task13-rework.ps1'; Skip = $true },
            @{ Name = 'verify-task14-redaction.ps1'; Skip = $true }
        )
        foreach ($script in $scripts) {
            $currentStage = '5. regression ' + $script.Name
            Write-Stage ("-- {0} --" -f $script.Name)
            $path = Join-Path $PSScriptRoot $script.Name
            $parameters = (Get-Command $path).Parameters.Keys
            $forward = @()
            if ($script.Skip -and ($parameters -contains 'SkipRegression')) { $forward += '-SkipRegression' }
            if ($parameters -contains 'SkipCargoTest') { $forward += '-SkipCargoTest' }
            if ($forward.Count -gt 0) { & $path @forward } else { & $path }
            Write-Stage ("-- {0} OK --" -f $script.Name) 'Green'
        }
        Write-Stage '== 5. full regression complete ==' 'Green'
    } else {
        Write-Stage '== 5. full regression skipped (-SkipRegression) ==' 'Yellow'
    }

    $currentStage = 'complete'
    Write-Stage 'ALL TASK15 CHECKS PASSED' 'Green'
} catch {
    $message = "TASK15 VERIFY FAILED at stage [$currentStage]: $($_.Exception.Message)"
    try { Write-VerifyLogLine -Path $stageLog -Line $message -ToError } catch {}
    [Console]::Error.WriteLine($message)
    throw
} finally {
    try { Stop-YanbanDesktop } catch {}
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    if ($fixtureBuildTouched) { try { Restore-FixtureSources } catch {} }
    try { Restore-DesktopBinary } catch {}
    try { Write-VerifyLogLine -Path $stageLog -Line '[finally] cleanup complete' } catch {}
    Pop-Location
}
