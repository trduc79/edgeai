<#
.SYNOPSIS
  Keep an edgeai session attached to Edge and reconnect automatically after a
  reboot or restart. Two modes:

    -Mode Clone  (default, unattended) : runs Edge from a dedicated profile copy
        launched with --remote-debugging-port. Edge shows NO "Allow" prompt for
        a non-default profile, so this needs no human and no GUI automation.
        You sign the dedicated profile in to each target site once; those
        sign-ins then persist in the clone across restarts.

    -Mode Attach (your real Edge) : attaches to your normal, signed-in profile.
        Edge asks a human to tick remote debugging and click Allow; this mode
        shows pop-ups to walk you through it. Not unattended.

.DESCRIPTION
  Runs until logoff. Every -CheckSeconds it checks the session THROUGH the
  session, so checking never opens a new connection. When the session isn't
  healthy it reconnects (Clone: relaunch the clone + serve; Attach: prompt you).
  One copy per user. Log: %LOCALAPPDATA%\edgeai\keepalive.log

.EXAMPLE
  .\scripts\Start-EdgeAISession.ps1                      # Clone mode, unattended
  .\scripts\Start-EdgeAISession.ps1 -Mode Attach
#>
[CmdletBinding()]
param(
  [ValidateSet('Clone','Attach')] [string]$Mode = 'Clone',
  [string]$EdgeAI = (Join-Path (Split-Path $PSScriptRoot -Parent) 'bin\edgeai.exe'),
  [ValidateSet('stable','beta','dev','canary')] [string]$Channel = 'stable',
  # Clone mode: the dedicated profile copy and its debug port.
  [string]$CloneDir = (Join-Path $env:LOCALAPPDATA 'EdgeAIControl\User Data'),
  [string]$ProfileName = 'Profile 1',
  [int]$Port = 9333,
  # Clone mode: unpacked dev extension folder(s) to load on every (re)launch.
  # Defaults to the repo's extension\ monitor; pass -LoadExtension @() to load
  # none. Weakens anti-sideload hardening -- use only on the dedicated clone.
  [string[]]$LoadExtension = @((Join-Path (Split-Path $PSScriptRoot -Parent) 'extension')),
  # How often to check the session.
  [int]$CheckSeconds = 60,
  # Attach mode only: pop-up behaviour.
  [int]$SnoozeMinutes = 30,
  [int]$EnableWaitSeconds = 180,
  [switch]$NoStartEdge
)
$ErrorActionPreference = 'Stop'

$logDir = Join-Path $env:LOCALAPPDATA 'edgeai'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$logFile = Join-Path $logDir 'keepalive.log'
function Write-Log([string]$msg) {
  $line = '{0:yyyy-MM-dd HH:mm:ss}  [{1}] {2}' -f (Get-Date), $Mode, $msg
  Add-Content -Path $logFile -Value $line
  Write-Host $line
}

# One copy per user.
$mutex = New-Object System.Threading.Mutex($false, 'Local\edgeai-keepalive')
if (-not $mutex.WaitOne(0)) { Write-Host 'Another Start-EdgeAISession is already running.'; exit 0 }

if (-not (Test-Path $EdgeAI)) { throw "edgeai.exe not found at $EdgeAI. Run .\build.ps1 first." }

$channelFolder = @{ stable='Edge'; beta='Edge Beta'; dev='Edge Dev'; canary='Edge SxS' }[$Channel]
$cloneScript = Join-Path $PSScriptRoot 'Start-EdgeClone.ps1'

# How the session reaches Edge, and where to probe the debug port.
#   Clone: connect by explicit endpoint. The clone's user-data-dir does NOT
#     reliably get a DevToolsActivePort file, and --user-data-dir discovery then
#     falls back to your REAL Edge's dir -- which would drive the wrong browser.
#   Attach: default discovery via the real profile's DevToolsActivePort.
if ($Mode -eq 'Clone') {
  $debugDir   = $CloneDir
  $targetArgs = @('--endpoint', "http://127.0.0.1:$Port")
} else {
  $debugDir   = Join-Path $env:LOCALAPPDATA "Microsoft\$channelFolder\User Data"
  $targetArgs = @()
  if ($Channel -ne 'stable') { $targetArgs += @('--channel', $Channel) }
}

# Attach mode needs the Edge exe to start the real browser.
$edgeExe = @(
  "${env:ProgramFiles(x86)}\Microsoft\$channelFolder\Application\msedge.exe",
  "$env:ProgramFiles\Microsoft\$channelFolder\Application\msedge.exe",
  "$env:LOCALAPPDATA\Microsoft\$channelFolder\Application\msedge.exe"
) | Where-Object { Test-Path $_ } | Select-Object -First 1

function Invoke-EdgeAI([string[]]$cmdArgs) {
  # PowerShell 5.1 turns native stderr into errors under 'Stop'; edgeai writes
  # progress to stderr, so relax it for this call.
  $ErrorActionPreference = 'Continue'
  $out = & $EdgeAI @targetArgs @cmdArgs 2>&1 | Out-String
  [pscustomobject]@{ Ok = ($LASTEXITCODE -eq 0); Output = $out.Trim() }
}

function Show-Prompt([string]$text) {
  Add-Type -AssemblyName System.Windows.Forms
  $owner = New-Object System.Windows.Forms.Form -Property @{ TopMost = $true; ShowInTaskbar = $false }
  try { [System.Windows.Forms.MessageBox]::Show($owner, $text, 'edgeai: attach to Edge', 'OKCancel', 'Warning') }
  finally { $owner.Dispose() }
}

# A plain TCP connect to the debug port does NOT trigger Edge's Allow prompt.
function Test-TcpPort([int]$port) {
  if ($port -le 0) { return $false }
  $tcp = New-Object System.Net.Sockets.TcpClient
  try { return $tcp.ConnectAsync('127.0.0.1', $port).Wait(1000) -and $tcp.Connected }
  catch { return $false } finally { $tcp.Dispose() }
}

# Clone: probe the fixed debug port directly. Attach: read the port the real
# Edge advertised in its DevToolsActivePort file, then probe that.
function Test-DebugPort {
  if ($Mode -eq 'Clone') { return (Test-TcpPort $Port) }
  $portFile = Join-Path $debugDir 'DevToolsActivePort'
  if (-not (Test-Path $portFile)) { return $false }
  $p = 0
  if (-not [int]::TryParse(((Get-Content $portFile -ErrorAction SilentlyContinue) | Select-Object -First 1), [ref]$p)) { return $false }
  return (Test-TcpPort $p)
}

# Healthy = a session is running AND a command through it reaches Edge.
function Test-SessionHealthy {
  $s = Invoke-EdgeAI @('session')
  if ($s.Output -notmatch '"session":\s*"running"') { return $false }
  return (Invoke-EdgeAI @('status')).Ok
}

# ---- reconnect, per mode ---------------------------------------------------

function Reconnect-Clone {
  if (-not (Test-DebugPort)) {
    Write-Log 'launching dedicated-profile Edge with debug port'
    # Keep only extension folders that actually exist, so a moved/missing folder
    # never aborts the launch.
    $exts = @($LoadExtension | Where-Object { $_ -and (Test-Path (Join-Path $_ 'manifest.json')) })
    foreach ($missing in ($LoadExtension | Where-Object { $_ -and -not (Test-Path (Join-Path $_ 'manifest.json')) })) {
      Write-Log "skipping extension (no manifest.json): $missing"
    }
    try { & $cloneScript -Channel $Channel -ProfileName $ProfileName -CloneDir $CloneDir -Port $Port -LoadExtension $exts | Out-Null }
    catch { Write-Log "clone launch failed: $($_.Exception.Message)"; return }
    for ($i = 0; $i -lt 30 -and -not (Test-DebugPort); $i++) { Start-Sleep -Seconds 1 }
    if (-not (Test-DebugPort)) { Write-Log 'debug port not up yet; will retry'; return }
  }
  $r = Invoke-EdgeAI @('serve', '--idle', '0')
  if ($r.Ok -and (Test-SessionHealthy)) { Write-Log 'attached: session running' }
  else { Write-Log "serve failed: $($r.Output)" }
}

function Reconnect-Attach {
  if (-not $edgeExe) { Write-Log "msedge.exe not found for channel '$Channel'"; Start-Sleep -Seconds $CheckSeconds; return }
  if (-not (Get-Process msedge -ErrorAction SilentlyContinue)) {
    if ($NoStartEdge) { return }
    Write-Log 'starting Edge'; Start-Process -FilePath $edgeExe | Out-Null; Start-Sleep -Seconds 4
  }
  if (-not (Test-DebugPort)) {
    if ((Show-Prompt ("edgeai needs remote debugging switched on in Edge.`n`n" +
        "Click OK to open edge://inspect/#remote-debugging, then tick`n" +
        "'Allow remote debugging for this browser instance'.`n`n" +
        "Cancel = ask again in $SnoozeMinutes minutes.")) -ne 'OK') {
      Write-Log "snoozed $SnoozeMinutes min"; Start-Sleep -Seconds ($SnoozeMinutes * 60); return }
    Start-Process -FilePath $edgeExe -ArgumentList 'edge://inspect/#remote-debugging' | Out-Null
    $deadline = (Get-Date).AddSeconds($EnableWaitSeconds)
    while ((Get-Date) -lt $deadline -and -not (Test-DebugPort)) { Start-Sleep -Seconds 2 }
    if (-not (Test-DebugPort)) { Write-Log 'remote debugging still off; will ask again'; return }
  }
  if ((Show-Prompt ("Remote debugging is on.`n`nClick OK, then click Allow when Edge asks.`n`n" +
      "Cancel = ask again in $SnoozeMinutes minutes.")) -ne 'OK') {
    Write-Log "snoozed $SnoozeMinutes min"; Start-Sleep -Seconds ($SnoozeMinutes * 60); return }
  $r = Invoke-EdgeAI @('serve', '--idle', '0')
  if ($r.Ok -and (Test-SessionHealthy)) { Write-Log 'attached: session running' }
  else { Write-Log "serve failed: $($r.Output)"; Start-Sleep -Seconds 5 }
}

# ---- native-messaging host auto-registration (Clone mode) ------------------

# Chromium derives an unpacked extension's ID from the UTF-16LE bytes of its
# absolute folder path: SHA-256, first 16 bytes, each hex digit mapped 0-f->a-p.
function Get-UnpackedExtensionId([string]$path) {
  $abs = (Resolve-Path $path -ErrorAction Stop).Path
  $sha = [Security.Cryptography.SHA256]::Create().ComputeHash([Text.Encoding]::Unicode.GetBytes($abs))
  $hex = -join ($sha | ForEach-Object { $_.ToString('x2') })
  -join ($hex.Substring(0, 32).ToCharArray() | ForEach-Object { [char](97 + [Convert]::ToInt32($_.ToString(), 16)) })
}

# Register the native-messaging host for the given extension folders, so the
# monitor extension reaches edgeai without running Install-EdgeAIExtensionHost.ps1.
# Idempotent: rewrites only when the manifest or the HKCU pointer is missing/stale.
function Register-EdgeAIHost([string[]]$extPaths) {
  $exts = @($extPaths | Where-Object { $_ -and (Test-Path (Join-Path $_ 'manifest.json')) })
  if (-not $exts.Count) { return }
  $ids = $exts | ForEach-Object { Get-UnpackedExtensionId $_ }
  $exe = (Resolve-Path $EdgeAI).Path
  $escPath = $exe -replace '\\', '\\'
  $origins = ($ids | ForEach-Object { "`"chrome-extension://$_/`"" }) -join ', '
  $json = @"
{
  "name": "com.edgeai.host",
  "description": "edgeai native messaging host",
  "path": "$escPath",
  "type": "stdio",
  "allowed_origins": [ $origins ]
}
"@
  $manifest = Join-Path $logDir 'com.edgeai.host.json'
  $regKey   = 'HKCU:\Software\Microsoft\Edge\NativeMessagingHosts\com.edgeai.host'
  $current  = if (Test-Path $manifest) { Get-Content $manifest -Raw } else { '' }
  $regVal   = if (Test-Path $regKey) { (Get-Item $regKey).GetValue('') } else { $null }
  if (($current -replace "`r`n", "`n").Trim() -eq ($json -replace "`r`n", "`n").Trim() -and $regVal -eq $manifest) {
    return   # already current
  }
  Set-Content -Path $manifest -Value $json -Encoding utf8
  New-Item -Path $regKey -Force | Out-Null
  Set-ItemProperty -Path $regKey -Name '(Default)' -Value $manifest
  Write-Log "native-messaging host registered for extension id(s): $($ids -join ', ')"
}

# ---- main loop -------------------------------------------------------------

Write-Log "keepalive started (pid $PID, channel $Channel, check every ${CheckSeconds}s)"
if ($Mode -eq 'Clone') {
  Write-Log "clone dir: $CloneDir  (sign in to each target site once inside this profile)"
  if ($LoadExtension.Count) {
    try { Register-EdgeAIHost $LoadExtension } catch { Write-Log "host auto-register failed: $($_.Exception.Message)" }
  }
}
while ($true) {
  if (Test-SessionHealthy) { Start-Sleep -Seconds $CheckSeconds; continue }
  Write-Log 'session not attached; reconnecting'
  Invoke-EdgeAI @('stop') | Out-Null   # clear a session whose Edge went away
  if ($Mode -eq 'Clone') { Reconnect-Clone } else { Reconnect-Attach }
  Start-Sleep -Seconds $CheckSeconds
}
