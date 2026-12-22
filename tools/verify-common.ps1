# Shared guard for GUI verification scripts: bounded, observable child runs plus
# explicit yanban-desktop cleanup so a failed run can never hang silently or
# leave orphans behind.
function Stop-YanbanDesktop {
    try { taskkill /IM yanban-desktop.exe /T /F 2>$null | Out-Null } catch {}
}

function Write-VerifyLogLine {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Line,
        [switch]$ToConsole,
        [switch]$ToError
    )
    try {
        $stamp = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss.fff')
        [System.IO.File]::AppendAllText(
            $Path,
            $stamp + ' ' + $Line + "`r`n",
            (New-Object System.Text.UTF8Encoding($false))
        )
    } catch {}
    if ($ToConsole) { Write-Host $Line }
    if ($ToError) { [Console]::Error.WriteLine($Line) }
}

function Invoke-LoggedProcess {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [string]$Arguments = '',
        [Parameter(Mandatory = $true)][string]$LogPath,
        [int]$TimeoutSec = 1200,
        [string]$Label = 'process',
        [switch]$KillYanbanOnTimeout
    )
    $logDir = Split-Path -Parent $LogPath
    if ($logDir) { New-Item -ItemType Directory -Force -Path $logDir | Out-Null }
    Remove-Item -LiteralPath $LogPath -Force -ErrorAction SilentlyContinue
    $errPath = $LogPath + '.err'
    Remove-Item -LiteralPath $errPath -Force -ErrorAction SilentlyContinue

    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FilePath
    $psi.Arguments = $Arguments
    $psi.WorkingDirectory = (Get-Location).Path
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $proc = New-Object System.Diagnostics.Process
    $proc.StartInfo = $psi

    $started = Get-Date
    $exit = -1
    Write-VerifyLogLine -Path $LogPath -Line ("[watchdog] $Label starting; timeout=${TimeoutSec}s") -ToConsole
    try {
        if (-not $proc.Start()) { throw "$Label failed to start" }
        $utf8 = New-Object System.Text.UTF8Encoding($false)
        $outTask = $proc.StandardOutput.ReadLineAsync()
        $errTask = $proc.StandardError.ReadLineAsync()
        $outDone = $false
        $errDone = $false
        $lastBeat = Get-Date
        Write-VerifyLogLine -Path $LogPath -Line ("[watchdog] $Label running pid=$($proc.Id)") -ToConsole
        while (-not ($proc.HasExited -and $outDone -and $errDone)) {
            $progress = $false
            if (-not $outDone -and $outTask.IsCompleted) {
                $line = $outTask.Result
                if ($null -eq $line) {
                    $outDone = $true
                } else {
                    [System.IO.File]::AppendAllText($LogPath, $line + "`r`n", $utf8)
                    Write-Host $line
                    $outTask = $proc.StandardOutput.ReadLineAsync()
                }
                $progress = $true
            }
            if (-not $errDone -and $errTask.IsCompleted) {
                $line = $errTask.Result
                if ($null -eq $line) {
                    $errDone = $true
                } else {
                    [System.IO.File]::AppendAllText($errPath, $line + "`r`n", $utf8)
                    [Console]::Error.WriteLine($line)
                    $errTask = $proc.StandardError.ReadLineAsync()
                }
                $progress = $true
            }
            $elapsed = [int]((Get-Date) - $started).TotalSeconds
            if (-not $proc.HasExited -and $elapsed -ge $TimeoutSec) {
                $message = "[watchdog] $Label TIMEOUT after ${TimeoutSec}s pid=$($proc.Id)"
                Write-VerifyLogLine -Path $LogPath -Line $message -ToConsole -ToError
                try { taskkill /PID $proc.Id /T /F 2>$null | Out-Null } catch {}
                try { $proc.Kill() } catch {}
                if ($KillYanbanOnTimeout) { Stop-YanbanDesktop }
                $tail = @(Get-Content -LiteralPath $LogPath -Tail 40 -ErrorAction SilentlyContinue)
                if ($tail.Count -gt 0) {
                    [Console]::Error.WriteLine('[watchdog] last output:')
                    $tail | ForEach-Object { [Console]::Error.WriteLine($_) }
                }
                throw "$Label timed out after $TimeoutSec seconds (log: $LogPath)"
            }
            if (-not $proc.HasExited -and ((Get-Date) - $lastBeat).TotalSeconds -ge 15) {
                $desktopCount = @(Get-Process -Name yanban-desktop -ErrorAction SilentlyContinue).Count
                Write-VerifyLogLine -Path $LogPath -Line ("[watchdog] $Label still running elapsed=${elapsed}s desktopProcesses=$desktopCount") -ToConsole
                $lastBeat = Get-Date
            }
            if (-not $progress) { Start-Sleep -Milliseconds 100 }
        }
        $proc.WaitForExit()
        $exit = $proc.ExitCode
    } finally {
        $proc.Dispose()
    }
    Write-VerifyLogLine -Path $LogPath -Line ("[watchdog] $Label exited code=$exit elapsed=$([int]((Get-Date) - $started).TotalSeconds)s") -ToConsole
    return $exit
}

function Invoke-NodeGuiVerify {
    param(
        [Parameter(Mandatory = $true)][string]$Script,
        [int]$TimeoutSec = 1200,
        [string]$LogPath = ''
    )
    # Single-instance builds would route a second launch into the previous
    # window; always start GUI verification from a clean process table.
    Stop-YanbanDesktop
    Start-Sleep -Milliseconds 400
    $node = (Get-Command node -ErrorAction Stop).Source
    if (-not $LogPath) {
        $name = [System.IO.Path]::GetFileNameWithoutExtension($Script)
        $LogPath = Join-Path 'D:\Temp\opencode' ($name + '-node.log')
    }
    $exit = Invoke-LoggedProcess -FilePath $node -Arguments ('"' + $Script + '"') -LogPath $LogPath -TimeoutSec $TimeoutSec -Label "node $Script" -KillYanbanOnTimeout
    if ($exit -ne 0) {
        $tail = @(Get-Content -LiteralPath $LogPath -Tail 40 -ErrorAction SilentlyContinue)
        if ($tail.Count -gt 0) { $tail | ForEach-Object { [Console]::Error.WriteLine($_) } }
        throw "GUI verification failed with exit code $exit (log: $LogPath)"
    }
}
