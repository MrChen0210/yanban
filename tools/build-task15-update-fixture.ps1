# Build the local update drill artifacts without leaving the working tree
# modified: a candidate desktop binary at -Version plus a matching setup.exe.
# Every step is logged immediately so a hung child can be located from its log.
param(
    [string]$OutputDir = 'D:\Temp\opencode\task15-fixture',
    [string]$Version = '1.2.0'
)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
$stageLog = Join-Path $OutputDir 'fixture-build.log'
Remove-Item -LiteralPath $stageLog -Force -ErrorAction SilentlyContinue
function Fixture-Log {
    param([string]$Message)
    $line = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss.fff') + ' ' + $Message
    try { [System.IO.File]::AppendAllText($stageLog, $line + "`r`n", (New-Object System.Text.UTF8Encoding($false))) } catch {}
    Write-Host $Message
}
$files = @(
    'version.json',
    'Cargo.toml',
    'Cargo.lock',
    'apps/yanban-desktop/tauri.conf.json',
    'apps/yanban-mobile/src-tauri/tauri.conf.json'
)
$backup = Join-Path $OutputDir 'source-backup'
New-Item -ItemType Directory -Force -Path $backup | Out-Null
Fixture-Log "stage: backup sources -> $backup"
foreach ($file in $files) {
    $source = Join-Path $root $file
    $name = ($file -replace '[\\/:*?"<>|]', '_')
    Copy-Item -LiteralPath $source -Destination (Join-Path $backup $name) -Force
}
Fixture-Log 'stage: source backup complete'
$exe = Join-Path $root 'target\debug\yanban-desktop.exe'
if (-not (Test-Path -LiteralPath $exe)) { throw '先构建当前版本 target/debug/yanban-desktop.exe' }
Fixture-Log "stage: snapshot current desktop binary -> $OutputDir\yanban-desktop-old.exe"
Copy-Item -LiteralPath $exe -Destination (Join-Path $OutputDir 'yanban-desktop-old.exe') -Force
Fixture-Log 'stage: current desktop binary snapshot complete'
try {
    $versionFile = Join-Path $root 'version.json'
    $json = Get-Content -LiteralPath $versionFile -Raw -Encoding UTF8 | ConvertFrom-Json
    $json.version = $Version
    $text = $json | ConvertTo-Json -Depth 5
    [System.IO.File]::WriteAllText($versionFile, $text + "`n", (New-Object System.Text.UTF8Encoding($false)))
    Fixture-Log 'stage: sync version files'
    Push-Location $root
    try { node tools/sync-version.js | Out-Host } finally { Pop-Location }
    Fixture-Log 'stage: build candidate desktop'
    Push-Location $root
    try { cargo build -p yanban-desktop | Out-Host } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { throw 'candidate desktop build failed' }
    Fixture-Log 'stage: candidate desktop build complete'
    Copy-Item -LiteralPath $exe -Destination (Join-Path $OutputDir 'yanban-desktop-new.exe') -Force
    Fixture-Log 'stage: build acceptance setup'
    $env:YANBAN_SETUP_PROFILE = 'acceptance'
    $env:YANBAN_SETUP_VERSION = $Version
    $env:YANBAN_DESKTOP_PAYLOAD = (Join-Path $OutputDir 'yanban-desktop-new.exe')
    Push-Location $root
    try { cargo build -p yanban-setup | Out-Host } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { throw 'setup build failed' }
    Fixture-Log 'stage: acceptance setup build complete'
    Copy-Item -LiteralPath (Join-Path $root 'target\debug\yanban-setup.exe') -Destination (Join-Path $OutputDir "yanban-$Version-setup.exe") -Force
    Fixture-Log "fixture ready: $OutputDir\yanban-$Version-setup.exe"
} finally {
    Fixture-Log 'stage: restore source files'
    Remove-Item Env:YANBAN_SETUP_PROFILE -ErrorAction SilentlyContinue
    Remove-Item Env:YANBAN_SETUP_VERSION -ErrorAction SilentlyContinue
    Remove-Item Env:YANBAN_DESKTOP_PAYLOAD -ErrorAction SilentlyContinue
    foreach ($file in $files) {
        $name = ($file -replace '[\\/:*?"<>|]', '_')
        Copy-Item -LiteralPath (Join-Path $backup $name) -Destination (Join-Path $root $file) -Force
    }
    Fixture-Log 'stage: source files restored'
    if (Test-Path -LiteralPath (Join-Path $OutputDir 'yanban-desktop-old.exe')) {
        Fixture-Log 'stage: restore desktop binary'
        Copy-Item -LiteralPath (Join-Path $OutputDir 'yanban-desktop-old.exe') -Destination $exe -Force
        Fixture-Log 'stage: desktop binary restored'
    }
    Fixture-Log 'stage: fixture build fully exited'
}
