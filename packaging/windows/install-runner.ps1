<#
.SYNOPSIS
  Registers the ai-task-board runner to start at logon for the current user
  (no admin rights needed) and starts it now.

.DESCRIPTION
  The scheduled task runs start-runner.ps1 from the same folder as
  ai-task-board.exe. The runner token is read from the user environment
  variable AI_TASK_BOARD_RUNNER_TOKEN; set it once with:

    [Environment]::SetEnvironmentVariable('AI_TASK_BOARD_RUNNER_TOKEN', '<token>', 'User')

  Log: %LOCALAPPDATA%\ai-task-board\runner.log.

.EXAMPLE
  .\install-runner.ps1
  .\install-runner.ps1 -ConfigPath D:\conf\runner.toml
  .\install-runner.ps1 -Uninstall
#>
param(
    [string]$InstallDir = "$env:LOCALAPPDATA\Programs\ai-task-board",
    [string]$ConfigPath = (Join-Path $env:USERPROFILE '.config\ai-task-board\runner.toml'),
    [switch]$Uninstall
)

$ErrorActionPreference = 'Stop'
$taskName = 'ai-task-board-runner'

if ($Uninstall) {
    Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
    Write-Host "Scheduled task '$taskName' removed."
    return
}

$exe = Join-Path $InstallDir 'ai-task-board.exe'
$starter = Join-Path $InstallDir 'start-runner.ps1'
if (-not (Test-Path $starter) -and (Test-Path (Join-Path $PSScriptRoot 'start-runner.ps1'))) {
    Copy-Item (Join-Path $PSScriptRoot 'start-runner.ps1') $starter
}
foreach ($p in @($exe, $starter, $ConfigPath)) {
    if (-not (Test-Path $p)) { throw "Not found: $p" }
}
if (-not [Environment]::GetEnvironmentVariable('AI_TASK_BOARD_RUNNER_TOKEN', 'User')) {
    throw "Set the user environment variable AI_TASK_BOARD_RUNNER_TOKEN first."
}

$ps = (Get-Command powershell.exe).Source
$arguments = "-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$starter`" -ConfigPath `"$ConfigPath`""
$action = New-ScheduledTaskAction -Execute $ps -Argument $arguments
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -Hidden
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Settings $settings `
    -Principal $principal -Description 'ai-task-board runner' -Force | Out-Null
Start-ScheduledTask -TaskName $taskName
Start-Sleep -Seconds 3

if (Get-Process ai-task-board -ErrorAction SilentlyContinue) {
    Write-Host "Runner registered and running. Log: $env:LOCALAPPDATA\ai-task-board\runner.log"
} else {
    Write-Warning "Runner exited. Last lines of the log:"
    Get-Content (Join-Path $env:LOCALAPPDATA 'ai-task-board\runner.log') -Tail 5 -ErrorAction SilentlyContinue
}
