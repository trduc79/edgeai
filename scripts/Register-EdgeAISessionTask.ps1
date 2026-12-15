<#
.SYNOPSIS
  Register (or remove) a Windows Scheduled Task that runs
  Start-EdgeAISession.ps1 every time you log on, so the edgeai session is
  re-attached to Edge after each restart. Runs as you; no admin rights needed.

.EXAMPLE
  .\scripts\Register-EdgeAISessionTask.ps1                 # register and start now
  .\scripts\Register-EdgeAISessionTask.ps1 -NoStartNow     # register only
  .\scripts\Register-EdgeAISessionTask.ps1 -Unregister     # remove the task (and stop it)
#>
[CmdletBinding()]
param(
  [string]$TaskName = 'edgeai session keepalive',
  [ValidateSet('Clone','Attach')] [string]$Mode = 'Clone',
  [switch]$Unregister,
  [switch]$NoStartNow,
  # Extra arguments passed to Start-EdgeAISession.ps1, e.g. '-CheckSeconds 30'.
  [string]$ScriptArgs = ''
)
$ErrorActionPreference = 'Stop'

if ($Unregister) {
  if (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue) {
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
    Write-Host "Removed task '$TaskName'. (The edgeai session itself keeps running until 'edgeai stop'.)" -ForegroundColor Green
  } else { Write-Host "No task named '$TaskName'." }
  return
}

$script = Join-Path $PSScriptRoot 'Start-EdgeAISession.ps1'
$psExe = (Get-Command powershell.exe).Source   # Windows PowerShell: always present
$user = "$env:USERDOMAIN\$env:USERNAME"

$action = New-ScheduledTaskAction -Execute $psExe `
  -Argument "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$script`" -Mode $Mode $ScriptArgs" `
  -WorkingDirectory (Split-Path $PSScriptRoot -Parent)
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user
$trigger.Delay = 'PT30S'   # let the desktop settle before the first pop-up
# Interactive = runs in your desktop session, so the pop-ups are visible.
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
  -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew `
  -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)

Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
  -Description "Keeps an edgeai session attached to Edge ($Mode mode), reconnecting after a restart." -Force | Out-Null
Write-Host "Registered task '$TaskName' (-Mode $Mode, runs at logon for $user)." -ForegroundColor Green

if (-not $NoStartNow) {
  Start-ScheduledTask -TaskName $TaskName
  Write-Host 'Started it now. Log: %LOCALAPPDATA%\edgeai\keepalive.log'
}
