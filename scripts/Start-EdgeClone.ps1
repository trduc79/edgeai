<#
.SYNOPSIS
  CLONE mode: copy your Edge profile into a separate user-data-dir and launch Edge
  from that copy with a CDP debug port. Your normal Edge keeps running.

.DESCRIPTION
  Since Edge/Chromium 136, --remote-debugging-port is ignored on the DEFAULT
  user-data-dir. This script works around that by copying the profile first.
  Bookmarks, history, extensions, settings and open-tab state carry over.
  Saved passwords and cookies may NOT decrypt in the copy (the debug directory
  gets its own encryption key), so expect to sign in again once; those sign-ins
  then stick inside the clone.

.EXAMPLE
  .\Start-EdgeClone.ps1                       # first run copies "Default", then launches on port 9222
  .\Start-EdgeClone.ps1 -Refresh              # re-copy from your real profile
  .\Start-EdgeClone.ps1 -ProfileName "Profile 1" -Port 9333
#>
[CmdletBinding()]
param(
  [ValidateSet('stable','beta','dev','canary')] [string]$Channel = 'stable',
  [string]$ProfileName = 'Default',
  [string]$CloneDir = (Join-Path $env:LOCALAPPDATA 'EdgeAIControl\User Data'),
  [int]$Port = 9222,
  [switch]$Refresh,
  [string[]]$ExtraArgs = @()
)
$ErrorActionPreference = 'Stop'

$channelFolder = @{ stable='Edge'; beta='Edge Beta'; dev='Edge Dev'; canary='Edge SxS' }[$Channel]
$srcRoot = Join-Path $env:LOCALAPPDATA "Microsoft\$channelFolder\User Data"
$srcProfile = Join-Path $srcRoot $ProfileName
if (-not (Test-Path $srcProfile)) { throw "Profile not found: $srcProfile  (see edge://version -> 'Profile path')" }

$exeCandidates = @(
  "${env:ProgramFiles(x86)}\Microsoft\$channelFolder\Application\msedge.exe",
  "$env:ProgramFiles\Microsoft\$channelFolder\Application\msedge.exe",
  "$env:LOCALAPPDATA\Microsoft\$channelFolder\Application\msedge.exe"
)
$edge = $exeCandidates | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $edge) { throw "msedge.exe not found for channel '$Channel'." }

$dstProfile = Join-Path $CloneDir $ProfileName
if ($Refresh -or -not (Test-Path $dstProfile)) {
  # Refuse to copy over a clone that is currently running.
  $running = Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" |
    Where-Object { $_.CommandLine -and $_.CommandLine -like "*$CloneDir*" }
  if ($running) { throw "The cloned Edge is running. Close it first, then re-run with -Refresh." }

  Write-Host "Copying profile '$ProfileName' -> $CloneDir" -ForegroundColor Cyan
  Write-Host "(Tip: close your normal Edge first for the most complete copy; locked files are skipped.)"
  New-Item -ItemType Directory -Force -Path $dstProfile | Out-Null
  Copy-Item (Join-Path $srcRoot 'Local State') (Join-Path $CloneDir 'Local State') -Force -ErrorAction SilentlyContinue

  $excludeDirs = @('Cache','Code Cache','GPUCache','DawnCache','DawnGraphiteCache','DawnWebGPUCache',
                   'GrShaderCache','ShaderCache','Service Worker\CacheStorage','Service Worker\ScriptCache',
                   'Crashpad','BrowserMetrics','optimization_guide_model_store')
  $xd = $excludeDirs | ForEach-Object { Join-Path $srcProfile $_ }
  & robocopy $srcProfile $dstProfile /MIR /R:0 /W:0 /NFL /NDL /NJH /NP /XD @xd /XF 'LOCK' 'lockfile' 'SingletonLock' | Out-Null
  if ($LASTEXITCODE -ge 8) { throw "robocopy failed with exit code $LASTEXITCODE" }
  Write-Host "Copy finished." -ForegroundColor Green
}

$edgeArgs = @(
  "--user-data-dir=`"$CloneDir`"",
  "--profile-directory=`"$ProfileName`"",
  "--remote-debugging-port=$Port",
  '--no-first-run', '--no-default-browser-check'
) + $ExtraArgs

Write-Host "Launching: $edge $($edgeArgs -join ' ')" -ForegroundColor Cyan
Start-Process -FilePath $edge -ArgumentList $edgeArgs | Out-Null

# Wait for the DevToolsActivePort file so the AI side can find us.
$portFile = Join-Path $CloneDir 'DevToolsActivePort'
for ($i = 0; $i -lt 40 -and -not (Test-Path $portFile); $i++) { Start-Sleep -Milliseconds 250 }
if (Test-Path $portFile) {
  Write-Host "Ready. CDP on 127.0.0.1:$((Get-Content $portFile)[0])" -ForegroundColor Green
  Write-Host "Point the tools at it with:  `$env:EDGE_USER_DATA_DIR = '$CloneDir'"
} else {
  Write-Warning "DevToolsActivePort not found yet. Check edge://version in the new window for the --remote-debugging-port flag, and that policy RemoteDebuggingAllowed is not disabled."
}
