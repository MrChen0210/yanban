# Task 12 verification: CloudBase account/WeChat-scene/memory-sync code, desktop
# login/profile/avatar UI, cloud function local tests, real GUI screenshots, and
# the full regression suite. Deployment-sensitive items stay explicitly unverified.
param([switch]$SkipRegression)
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '4'
$env:RUST_TEST_THREADS = '1'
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

    Write-Host '== 0. verify BACKEND-PLAN hash and stop stale processes ==' -ForegroundColor Cyan
    $plan = Get-Item -LiteralPath (Join-Path $root 'BACKEND-PLAN.md')
    $hash = (Get-FileHash -Algorithm SHA256 $plan.FullName).Hash.ToLowerInvariant()
    $startHash = 'd14c156f810d9f5763a6f5a449db09938db6509de9d199bfc9181a32e1aa2a92'
    $known = @(
        @{ Length = 95819; Hash = $startHash },
        @{ Length = 96108; Hash = '58fa98b54eceeecff2f83cabc70188cb8b1cde01c1dfe0727bd7e85d9193ab3b' },
        @{ Length = 101987; Hash = '581657e104cff0f34cda854756488d58abb65bf07da58be4e0e07060a092270c' }
    )
    $accepted = $known | Where-Object { $_.Length -eq $plan.Length -and $_.Hash -eq $hash } | Select-Object -First 1
    if (-not $accepted) {
        throw "BACKEND-PLAN.md 大小/哈希既不是开工核对版本，也不是已知施工期同步版本：$($plan.Length) $hash"
    }
    if ($accepted.Hash -eq $startHash) {
        Write-Host "BACKEND-PLAN.md OK ($($plan.Length) bytes, $hash)" -ForegroundColor Green
    } else {
        Write-Host "BACKEND-PLAN.md 在施工期间被验收者同步更新（$($plan.Length) bytes, $hash）；任务12 按开工核对版本施工，新增内容属后续任务" -ForegroundColor Yellow
    }
    Stop-RelatedOrphans
    Start-Sleep -Milliseconds 700
    New-Item -ItemType Directory -Force -Path 'D:\Temp\opencode' | Out-Null

    Write-Host '== 1. cargo check --workspace ==' -ForegroundColor Cyan
    Invoke-Native { cargo check --workspace }
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    Write-Host '== 2. cargo test --workspace --no-fail-fast ==' -ForegroundColor Cyan
    $testLog = 'D:\Temp\opencode\task12-cargo-test.log'
    Invoke-Native { cargo test --workspace --no-fail-fast 2>&1 | Tee-Object -FilePath $testLog }
    if ($LASTEXITCODE -ne 0) { throw "cargo test --workspace failed with exit code $LASTEXITCODE" }
    Get-Content -LiteralPath $testLog | Select-String -Pattern 'test result:' | ForEach-Object { Write-Host $_.Line.Trim() }

    Write-Host '== 3. CloudBase cloud function local tests ==' -ForegroundColor Cyan
    Push-Location (Join-Path $root 'cloudbase\functions\yanbanAuth')
    try {
        if (-not (Test-Path -LiteralPath 'node_modules')) {
            Invoke-Native { npm install --no-audit --no-fund }
            if ($LASTEXITCODE -ne 0) { throw "npm install failed with exit code $LASTEXITCODE" }
        }
        Invoke-Native { npm test 2>&1 | Tee-Object -FilePath 'D:\Temp\opencode\task12-cloud-tests.log' }
        if ($LASTEXITCODE -ne 0) { throw "cloud function tests failed with exit code $LASTEXITCODE" }
    } finally {
        Pop-Location
    }

    Write-Host '== 4. build desktop shell and core binaries ==' -ForegroundColor Cyan
    Invoke-Native { cargo build -p yanban-desktop }
    if ($LASTEXITCODE -ne 0) { throw "desktop build failed with exit code $LASTEXITCODE" }
    Invoke-Native { cargo build -p yanban-core --bins }
    if ($LASTEXITCODE -ne 0) { throw "core binaries build failed with exit code $LASTEXITCODE" }

    Write-Host '== 5. real GUI verification (WebView2 CDP; real network failure states) ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task12-ui.js' -TimeoutSec 2400

    $resultPath = 'D:\Temp\opencode\task12-verify-result.json'
    if (-not (Test-Path -LiteralPath $resultPath)) { throw 'task12 GUI result JSON missing' }
    $result = Get-Content -LiteralPath $resultPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $result.ok) { throw 'task12 GUI result JSON reports ok=false' }
    $passed = @($result.checks | Where-Object { $_.ok }).Count
    $total = @($result.checks).Count
    Write-Host ("Task 12 GUI checks: {0}/{1} passed" -f $passed, $total) -ForegroundColor Green
    Write-Host ("Screenshots: {0}" -f (($result.screenshots) -join ', ')) -ForegroundColor Green

    if (-not $SkipRegression) {
    Write-Host '== 6. full regression suite ==' -ForegroundColor Cyan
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
        'verify-task10-knowledge.ps1',
        'verify-task11-ecosystem.ps1'
    )
    foreach ($script in $regressions) {
        Write-Host ("-- {0} --" -f $script) -ForegroundColor Cyan
        $path = Join-Path $PSScriptRoot $script
        $childArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $path)
        if ($script -in @('verify-task5-pairing.ps1', 'verify-task6-settings.ps1', 'verify-task7-browser.ps1', 'verify-task8-orchestration.ps1', 'verify-task9-rework.ps1', 'verify-task10-knowledge.ps1', 'verify-task11-ecosystem.ps1')) {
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

    Write-Host 'ALL TASK12 CHECKS PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    try { taskkill /IM yanban-assistant.exe /T /F 2>$null | Out-Null } catch {}
    try { taskkill /IM yanban-relay.exe /T /F 2>$null | Out-Null } catch {}
    Pop-Location
}
