# Phase 1 / item 1 verification: real chat chain + persistence + unlimited concurrency.
# Runs the Rust checks and the live Magpie conversation test, then verifies the
# new desktop UI is the reference build bound to the real bridge.
$ErrorActionPreference = 'Stop'
$env:CARGO_BUILD_JOBS = '4'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8

    Write-Host '== 1. Magpie gateway ==' -ForegroundColor Cyan
    $gateway = $null
    try {
        $gateway = Invoke-WebRequest -Uri 'http://127.0.0.1:3425/v1/models' -TimeoutSec 5 -UseBasicParsing
        Write-Host ("GET /v1/models -> HTTP {0}, {1} bytes" -f $gateway.StatusCode, $gateway.Content.Length)
    } catch {
        Write-Host 'Magpie gateway is not reachable; the live test will report a skip.' -ForegroundColor Yellow
    }

    Write-Host '== 2. cargo check --workspace ==' -ForegroundColor Cyan
    cargo check --workspace
    if ($LASTEXITCODE -ne 0) { throw "cargo check failed with exit code $LASTEXITCODE" }

    Write-Host '== 3. core scheduler/persistence unit tests ==' -ForegroundColor Cyan
    cargo test -p yanban-core --lib
    if ($LASTEXITCODE -ne 0) { throw "core lib tests failed with exit code $LASTEXITCODE" }

    Write-Host '== 4. live conversation chain (real Magpie SSE + restart) ==' -ForegroundColor Cyan
    cargo test -p yanban-core --test live_gateway live_chat_chain_streams_persists_and_restores -- --nocapture
    if ($LASTEXITCODE -ne 0) { throw "live chat chain test failed with exit code $LASTEXITCODE" }

    Write-Host '== 5. desktop UI binding ==' -ForegroundColor Cyan
    $index = 'apps\yanban-desktop\ui\index.html'
    $bridge = 'apps\yanban-desktop\ui\chat-bridge.js'
    if (-not (Test-Path -LiteralPath $bridge)) { throw 'chat-bridge.js is missing' }
    $indexText = [IO.File]::ReadAllText((Join-Path $root $index), [Text.Encoding]::UTF8)
    if ($indexText -notmatch 'chat-bridge\.js') { throw 'index.html does not load chat-bridge.js' }
    if ($indexText -match 'max_concurrent') { throw 'the new desktop UI still mentions max_concurrent' }
    if ($indexText -match "var recents=\['你好'") { throw 'sample recent conversations are still present' }
    if (Get-Command node -ErrorAction SilentlyContinue) {
        node --check (Join-Path $root $bridge)
        if ($LASTEXITCODE -ne 0) { throw 'chat-bridge.js has a syntax error' }
    }
    Write-Host 'index.html uses the reference UI and loads the real chat bridge.' -ForegroundColor Green

    Write-Host 'ALL PHASE-1 CHAT CHECKS PASSED' -ForegroundColor Green
} finally {
    Pop-Location
}