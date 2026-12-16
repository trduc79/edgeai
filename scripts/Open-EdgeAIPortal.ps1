<#
.SYNOPSIS
  Open the edgeai web portal, already logged in.

.DESCRIPTION
  Starts the orchestrator if it is not running, asks it for the portal link (which carries the login
  code), and opens that link in a browser. The login code is also in ~/.edgeai/orchestrator.json
  ("portalCode"); the link is http://127.0.0.1:<portal port>/login?t=<code>. Keep the link private.

.EXAMPLE
  .\Open-EdgeAIPortal.ps1                       # default browser
  .\Open-EdgeAIPortal.ps1 -Browser Edge         # Microsoft Edge (a window of your normal profile)
  .\Open-EdgeAIPortal.ps1 -Browser Edge -ProfileDirectory 'Profile 1'
  .\Open-EdgeAIPortal.ps1 -NoOpen               # just print the link
#>
[CmdletBinding()]
param(
  [string]$EdgeAI,
  [ValidateSet('Default','Edge')] [string]$Browser = 'Default',
  [string]$ProfileDirectory,
  [switch]$NoOpen
)
$ErrorActionPreference = 'Stop'
if (-not $EdgeAI) {
  $here = if ($PSScriptRoot) { $PSScriptRoot } else { Split-Path -Parent $MyInvocation.MyCommand.Path }
  $EdgeAI = Join-Path (Split-Path $here -Parent) 'bin\edgeai.exe'
}
if (-not (Test-Path $EdgeAI)) { throw "edgeai.exe not found at $EdgeAI. Run .\build.ps1 first." }

# --no-open: we open it ourselves so -Browser / -ProfileDirectory can be honoured.
$json = & $EdgeAI portal --no-open 2>$null | Out-String
if ($LASTEXITCODE -ne 0 -or -not $json) { throw "edgeai portal failed. Output: $json" }
$url = ($json | ConvertFrom-Json).portal
if (-not $url) { throw "No portal link in: $json" }

Write-Host $url
if ($NoOpen) { return }
if ($Browser -eq 'Edge') {
  $edgeArgs = @($url)
  if ($ProfileDirectory) { $edgeArgs = @("--profile-directory=$ProfileDirectory") + $edgeArgs }
  Start-Process msedge -ArgumentList $edgeArgs
} else {
  Start-Process $url
}
