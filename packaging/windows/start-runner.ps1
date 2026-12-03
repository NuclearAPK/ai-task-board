<#
.SYNOPSIS
  Starts the ai-task-board runner. Used by the scheduled task that
  install-runner.ps1 registers.

.DESCRIPTION
  - Reads AI_TASK_BOARD_RUNNER_TOKEN from the user environment in the registry,
    so a variable set after logon works without signing out (Task Scheduler
    keeps the environment it had at logon).
  - Appends the runner log to %LOCALAPPDATA%\ai-task-board\runner.log.
    Redirection goes through cmd: Windows PowerShell 5.1 turns stderr lines of
    a native program into error records, which can stop the script on the
    first log line.

.PARAMETER ConfigPath
  Runner config file. Default: %USERPROFILE%\.config\ai-task-board\runner.toml.
#>
param(
    [string]$ConfigPath = (Join-Path $env:USERPROFILE '.config\ai-task-board\runner.toml')
)

$token = [Environment]::GetEnvironmentVariable('AI_TASK_BOARD_RUNNER_TOKEN', 'User')
if ($token) { $env:AI_TASK_BOARD_RUNNER_TOKEN = $token }

$logDir = Join-Path $env:LOCALAPPDATA 'ai-task-board'
New-Item -ItemType Directory -Force $logDir | Out-Null
$log = Join-Path $logDir 'runner.log'
$exe = Join-Path $PSScriptRoot 'ai-task-board.exe'

cmd.exe /d /c "`"$exe`" runner --config `"$ConfigPath`" 2>> `"$log`""
exit $LASTEXITCODE
