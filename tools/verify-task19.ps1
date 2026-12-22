# Task 19 verification (B29–B32, B04): preflight hash gate, cargo tests/build,
# real GUI acceptance, prototype side-by-side measurements, then older GUI suites.
param(
    [switch]$SkipCargoTest,
    [switch]$SkipRegression
)
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '2'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    . (Join-Path $PSScriptRoot 'verify-common.ps1')

    Write-Host '== 0. preflight: pinned BACKEND-PLAN / FRONTEND-REFERENCE ==' -ForegroundColor Cyan
    $plan = Get-Item -LiteralPath (Join-Path $root 'BACKEND-PLAN.md')
    $front = Get-Item -LiteralPath (Join-Path $root 'FRONTEND-REFERENCE.html')
    $planHash = (Get-FileHash -LiteralPath $plan.FullName -Algorithm SHA256).Hash
    $frontHash = (Get-FileHash -LiteralPath $front.FullName -Algorithm SHA256).Hash
    if ($plan.Length -ne 124716 -or $planHash -ne 'A5B34EDDC701394153BB6E03DCDA8580DE6DFDF2FF6DD03BFCEC010D25882A08') {
        throw "BACKEND-PLAN.md mismatch: $($plan.Length) bytes $planHash"
    }
    if ($front.Length -ne 1327344 -or $frontHash -ne '13F5A9DA01A56D640F041CDE0A3C0187DAB9D411DB7108B6537BC4C7F0DC4DF9') {
        throw "FRONTEND-REFERENCE.html mismatch: $($front.Length) bytes $frontHash"
    }
    Write-Host ("BACKEND-PLAN.md {0} bytes {1}" -f $plan.Length, $planHash) -ForegroundColor Green
    Write-Host ("FRONTEND-REFERENCE.html {0} bytes {1}" -f $front.Length, $frontHash) -ForegroundColor Green

    Write-Host '== 1. stop stale yanban processes ==' -ForegroundColor Cyan
    Stop-YanbanDesktop

    Write-Host '== 2. cargo check --workspace ==' -ForegroundColor Cyan
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try { cargo check --workspace 2>&1 | Tee-Object -FilePath 'D:\Temp\opencode\task19-check.log'; $checkExit = $LASTEXITCODE }
    finally { $ErrorActionPreference = $previous }
    if ($checkExit -ne 0) { throw "cargo check failed with exit code $checkExit" }

    if (-not $SkipCargoTest) {
        Write-Host '== 3. cargo test --workspace -j 1 ==' -ForegroundColor Cyan
        $previous = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try { cargo test --workspace -j 1 2>&1 | Tee-Object -FilePath 'D:\Temp\opencode\task19-cargo-test.log'; $testExit = $LASTEXITCODE }
        finally { $ErrorActionPreference = $previous }
        if ($testExit -ne 0) { throw "cargo test failed with exit code $testExit" }
    }

    Write-Host '== 4. artifacts regression tests (Task 22 merge) ==' -ForegroundColor Cyan
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try { cargo test -p yanban-core artifacts 2>&1 | Tee-Object -FilePath 'D:\Temp\opencode\task19-artifacts-test.log'; $artifactExit = $LASTEXITCODE }
    finally { $ErrorActionPreference = $previous }
    if ($artifactExit -ne 0) { throw "artifact tests failed with exit code $artifactExit" }

    Write-Host '== 5. build desktop shell + device client ==' -ForegroundColor Cyan
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try { cargo build -p yanban-desktop -p yanban-core --bins 2>&1 | Tee-Object -FilePath 'D:\Temp\opencode\task19-build.log'; $buildExit = $LASTEXITCODE }
    finally { $ErrorActionPreference = $previous }
    if ($buildExit -ne 0) { throw "desktop build failed with exit code $buildExit" }

    Write-Host '== 6. real GUI B29–B32 / B04 acceptance ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/verify-task19-ui.js' -TimeoutSec 2400

    Write-Host '== 7. prototype side-by-side style measurements ==' -ForegroundColor Cyan
    Invoke-NodeGuiVerify -Script 'tools/compare-task19-style.js' -TimeoutSec 900

    if (-not $SkipRegression) {
        Write-Host '== 8. older GUI acceptance suites ==' -ForegroundColor Cyan
        foreach ($script in @(
            'verify-task6-ui.js',
            'verify-task7-ui.js',
            'verify-task11-ui.js',
            'verify-task13-ui.js',
            'verify-task16-ui.js',
            'accept-task16b-ui.js',
            'verify-task17-ui.js',
            'verify-task18-ui.js',
            'verify-task18c-ui.js'
        )) {
            Write-Host ("-- {0} --" -f $script) -ForegroundColor Cyan
            Invoke-NodeGuiVerify -Script ('tools/' + $script) -TimeoutSec 3600
        }
    }

    Write-Host 'TASK19 VERIFICATION PASSED' -ForegroundColor Green
} finally {
    Stop-YanbanDesktop
    Pop-Location
}
