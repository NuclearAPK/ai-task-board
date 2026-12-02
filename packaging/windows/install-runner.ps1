<#
.SYNOPSIS
  Registers the ai-task-board runner to start at logon for the current user.

.DESCRIPTION
  The runner token is read from the user environment variable
  AI_TASK_BOARD_RUNNER_TOKEN (set it once with:
  [Environment]::SetEnvironmentVariable('AI_TASK_BOARD_RUNNER_TOKEN', '<token>', 'User')).

.EXAMPLE
  .\install-runner.ps1 -ConfigPath "$env:AppData\ai-task-board\runner.toml"
#>
param(
    [string]$BinaryPath = "$env:LOCALAPPDATA\Programs\ai-task-board\ai-task-board.exe",
    [string]$ConfigPath = "$env:AppData\ai-task-board\runner.toml",
    [switch]$Uninstall
)

$ErrorActionPreference = 'Stop'
$taskName = 'ai-task-board-runner'

if ($Uninstall) {
    Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
    Write-Host "Scheduled task '$taskName' removed."
    return
}

foreach ($p in @($BinaryPath, $ConfigPath)) {
    if (-not (Test-Path $p)) { throw "Not found: $p" }
}
if (-not [Environment]::GetEnvironmentVariable('AI_TASK_BOARD_RUNNER_TOKEN', 'User')) {
    throw "Set the user environment variable AI_TASK_BOARD_RUNNER_TOKEN first."
}

$action = New-ScheduledTaskAction -Execute $BinaryPath -Argument "runner --config `"$ConfigPath`""
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -Hidden
$principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Settings $settings `
    -Principal $principal -Description 'ai-task-board runner' -Force | Out-Null
Start-ScheduledTask -TaskName $taskName
Write-Host "Runner registered and started."
