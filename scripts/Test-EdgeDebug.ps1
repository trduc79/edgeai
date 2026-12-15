<#
.SYNOPSIS
  Diagnose whether an AI client can reach Edge over CDP (attach or clone mode).
#>
[CmdletBinding()]
param(
  [ValidateSet('stable','beta','dev','canary')] [string]$Channel = 'stable',
  [string]$CloneDir = (Join-Path $env:LOCALAPPDATA 'EdgeAIControl\User Data')
)
$channelFolder = @{ stable='Edge'; beta='Edge Beta'; dev='Edge Dev'; canary='Edge SxS' }[$Channel]
$defaultDir = Join-Path $env:LOCALAPPDATA "Microsoft\$channelFolder\User Data"

Write-Host "== Policy ==" -ForegroundColor Cyan
foreach ($hive in 'HKLM:\SOFTWARE\Policies\Microsoft\Edge','HKCU:\SOFTWARE\Policies\Microsoft\Edge') {
  $v = (Get-ItemProperty -Path $hive -Name RemoteDebuggingAllowed -ErrorAction SilentlyContinue).RemoteDebuggingAllowed
  if ($null -ne $v) {
    $state = if ($v -eq 0) { 'DISABLED - neither mode will work; ask IT' } else { 'allowed' }
    Write-Host "$hive RemoteDebuggingAllowed = $v ($state)"
  }
}
Write-Host "(no value = not managed = allowed)"

Write-Host "`n== Edge version ==" -ForegroundColor Cyan
$exe = @("${env:ProgramFiles(x86)}\Microsoft\$channelFolder\Application\msedge.exe",
         "$env:ProgramFiles\Microsoft\$channelFolder\Application\msedge.exe") | Where-Object { Test-Path $_ } | Select-Object -First 1
if ($exe) { (Get-Item $exe).VersionInfo.ProductVersion } else { Write-Warning 'msedge.exe not found' }

foreach ($pair in @(@('ATTACH (real profile)', $defaultDir), @('CLONE', $CloneDir))) {
  $name, $dir = $pair
  Write-Host "`n== $name : $dir ==" -ForegroundColor Cyan
  $f = Join-Path $dir 'DevToolsActivePort'
  if (Test-Path $f) {
    $lines = Get-Content $f
    $port = $lines[0]
    $listening = Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue
    Write-Host "DevToolsActivePort: port $port, path $($lines[1])  listening=$([bool]$listening)" -ForegroundColor Green
  } else {
    Write-Host 'No DevToolsActivePort (debugging not active here).' -ForegroundColor Yellow
    if ($name -like 'ATTACH*') { Write-Host '  -> In Edge open edge://inspect/#remote-debugging and tick "Allow remote debugging for this browser instance".' }
    else { Write-Host '  -> Run scripts\Start-EdgeClone.ps1' }
  }
}
