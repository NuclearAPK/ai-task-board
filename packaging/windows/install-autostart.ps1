<#
.SYNOPSIS
  Registers ai-task-board to start at logon for the current user (no admin rights needed).

.PARAMETER BinaryPath
  Full path to ai-task-board.exe.

.PARAMETER Uninstall
  Removes the scheduled task.

.EXAMPLE
  .\install-autostart.ps1 -BinaryPath "$env:LOCALAPPDATA\Programs\ai-task-board\ai-task-board.exe"
#>
param(
    [string]$BinaryPath = "$env:LOCALAPPDATA\Programs\ai-task-board\ai-task-board.exe",
    [switch]$Uninstall
)

$ErrorActionPreference = 'Stop'
$taskName = 'ai-task-board'

if ($Uninstall) {
    Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
    Write-Host "Scheduled task '$taskName' removed."
    return
}

if (-not (Test-Path $BinaryPath)) {
    throw "Binary not found: $BinaryPath"
}

$action = New-ScheduledTaskAction -Execute $BinaryPath
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -Hidden
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Settings $settings `
    -Principal $principal -Description 'ai-task-board: personal kanban board for AI coding sessions' -Force | Out-Null
Start-ScheduledTask -TaskName $taskName
Write-Host "ai-task-board registered and started: http://127.0.0.1:1940/"
