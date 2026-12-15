<#
.SYNOPSIS
  Register the edgeai native-messaging host so the "edgeai monitor" extension
  can reach the running edgeai session. Per-user (HKCU), no admin needed.

.DESCRIPTION
  A browser extension cannot call the edgeai session's HTTP API directly: the
  session refuses any request carrying an Origin/Sec-Fetch-Site header, and it
  needs a bearer token kept in your profile. Native messaging bridges that: the
  extension launches edgeai.exe as a host; edgeai (running as you) reads the
  token and calls the session over loopback with no Origin header.

  This writes the host manifest and the HKCU registry pointer Edge reads. The
  manifest's allowed_origins pins the one extension ID permitted to use it, so
  you must load the unpacked extension first (edge://extensions, Developer mode,
  "Load unpacked" -> the repo's extension\ folder) and pass its ID here.

.EXAMPLE
  .\scripts\Install-EdgeAIExtensionHost.ps1 -ExtensionId abcdefghijklmnopabcdefghijklmnop
  .\scripts\Install-EdgeAIExtensionHost.ps1 -Unregister
#>
[CmdletBinding()]
param(
  [string]$ExtensionId,
  [string]$EdgeAI = (Join-Path (Split-Path $PSScriptRoot -Parent) 'bin\edgeai.exe'),
  [string]$HostName = 'com.edgeai.host',
  [switch]$Unregister
)
$ErrorActionPreference = 'Stop'

$regKey   = "HKCU:\Software\Microsoft\Edge\NativeMessagingHosts\$HostName"
$manifest = Join-Path $env:LOCALAPPDATA "edgeai\$HostName.json"

if ($Unregister) {
  if (Test-Path $regKey)   { Remove-Item $regKey -Force; Write-Host "Removed registry key $regKey" }
  if (Test-Path $manifest) { Remove-Item $manifest -Force; Write-Host "Removed $manifest" }
  Write-Host 'Unregistered the edgeai native-messaging host.' -ForegroundColor Green
  return
}

if (-not $ExtensionId) {
  throw "Provide -ExtensionId. Load extension\ at edge://extensions (Developer mode -> Load unpacked), then copy the ID shown on its card."
}
if ($ExtensionId -notmatch '^[a-p]{32}$') {
  throw "Extension ID '$ExtensionId' looks wrong: it should be 32 letters a-p (as shown on edge://extensions)."
}
$exe = (Resolve-Path $EdgeAI -ErrorAction Stop).Path

# Build the manifest JSON by hand so path backslashes are escaped and
# allowed_origins is always a JSON array (ConvertTo-Json unwraps 1-item arrays).
$escPath = $exe -replace '\\', '\\'
$json = @"
{
  "name": "$HostName",
  "description": "edgeai native messaging host",
  "path": "$escPath",
  "type": "stdio",
  "allowed_origins": [ "chrome-extension://$ExtensionId/" ]
}
"@
New-Item -ItemType Directory -Force -Path (Split-Path $manifest) | Out-Null
Set-Content -Path $manifest -Value $json -Encoding utf8

New-Item -Path $regKey -Force | Out-Null
Set-ItemProperty -Path $regKey -Name '(Default)' -Value $manifest

Write-Host "Registered native-messaging host '$HostName'." -ForegroundColor Green
Write-Host "  manifest : $manifest"
Write-Host "  host exe : $exe"
Write-Host "  extension: $ExtensionId"
Write-Host 'Reopen the extension popup; the status dot should turn green when a session is running.'
