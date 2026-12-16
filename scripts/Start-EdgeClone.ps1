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
  .\Start-EdgeClone.ps1                       # reuses an existing clone of "Default" if there is one; only the first run copies, then launches on port 9333
  .\Start-EdgeClone.ps1 -Refresh              # re-copy from your real profile
  .\Start-EdgeClone.ps1 -ProfileName "Profile 1" -Port 9333
#>
[CmdletBinding()]
param(
  [ValidateSet('stable','beta','dev','canary')] [string]$Channel = 'stable',
  [string]$ProfileName = 'Default',
  [string]$CloneDir = (Join-Path $env:LOCALAPPDATA 'EdgeAIControl\User Data'),
  [int]$Port = 9333,
  [switch]$Refresh,
  # Unpacked dev extension folder(s) to load on launch (each must hold a
  # manifest.json). Adds the flag that re-enables --load-extension on recent
  # Edge; see the security note below.
  [string[]]$LoadExtension = @(),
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

# Prefer an existing clone to a new copy (copying takes minutes): when no
# -CloneDir was given and the default folder has no clone of this profile, reuse
# one that already exists under ...\EdgeAIControl (newest first). An explicit
# -CloneDir is always honoured, and -Refresh still re-copies.
if (-not $Refresh -and -not $PSBoundParameters.ContainsKey('CloneDir') -and -not (Test-Path $dstProfile)) {
  $root = Split-Path -Parent $CloneDir
  $found = Get-ChildItem -Path $root -Directory -ErrorAction SilentlyContinue |
    Where-Object { (Test-Path (Join-Path $_.FullName 'Local State')) -and (Test-Path (Join-Path $_.FullName $ProfileName)) } |
    Sort-Object { (Get-Item (Join-Path $_.FullName $ProfileName)).LastWriteTime } -Descending |
    Select-Object -First 1
  if ($found) {
    $CloneDir = $found.FullName
    $dstProfile = Join-Path $CloneDir $ProfileName
    Write-Host "Reusing existing clone of '$ProfileName': $CloneDir (pass -Refresh to re-copy)" -ForegroundColor Cyan
  }
}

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
  # robocopy exit codes are a bitmask: <8 is success; bit 3 (8) = some files
  # were skipped (typically locked because your normal Edge is open); bit 4
  # (16) = a fatal error. Only 16+ is fatal here -- a partial copy is expected
  # when Edge is running (you just sign in once in the clone).
  if ($LASTEXITCODE -ge 16) {
    throw "robocopy failed (fatal) with exit code $LASTEXITCODE"
  } elseif ($LASTEXITCODE -ge 8) {
    Write-Warning "robocopy skipped some locked files (exit $LASTEXITCODE); the clone is partial. Close Edge and re-run with -Refresh for a complete copy."
  }
  Write-Host "Copy finished." -ForegroundColor Green
}

$edgeArgs = @(
  "--user-data-dir=`"$CloneDir`"",
  "--profile-directory=`"$ProfileName`"",
  "--remote-debugging-port=$Port",
  # Edge 135+ rejects the CDP WebSocket upgrade unless the caller's origin is
  # allowed; edgeai's client sends no Origin, so allow all (loopback-only port).
  '--remote-allow-origins=*',
  '--no-first-run', '--no-default-browser-check',
  # Keep pages live when the clone window is in the background, minimized or
  # covered: web apps such as Teams stop rendering a hidden page, which breaks
  # automation of an unattended window.
  '--disable-backgrounding-occluded-windows',
  '--disable-renderer-backgrounding',
  '--disable-background-timer-throttling'
) + $ExtraArgs
# Chromium honours only the last --disable-features switch, so collect them.
$disableFeatures = @('CalculateNativeWinOcclusion')

if ($LoadExtension.Count) {
  # Resolve to absolute paths (Edge needs them) and verify each is an unpacked
  # extension. --load-extension is ignored on recent Edge unless the feature
  # switch below is disabled -- that weakens an anti-sideloading protection, so
  # only do it on a dedicated clone, never a profile you sign in to for real.
  $extPaths = $LoadExtension | ForEach-Object {
    $p = (Resolve-Path $_ -ErrorAction Stop).Path
    if (-not (Test-Path (Join-Path $p 'manifest.json'))) { throw "No manifest.json in extension folder: $p" }
    $p
  }
  $edgeArgs += "--load-extension=$($extPaths -join ',')"
  $disableFeatures += 'DisableLoadExtensionCommandLineSwitch'
}
$edgeArgs += "--disable-features=$($disableFeatures -join ',')"

Write-Host "Launching: $edge $($edgeArgs -join ' ')" -ForegroundColor Cyan
Start-Process -FilePath $edge -ArgumentList $edgeArgs | Out-Null

# Wait for the debug port to accept connections. We probe the TCP port rather
# than the DevToolsActivePort file: recent Edge does not reliably write that
# file for a cloned user-data-dir, and discovering by --user-data-dir then falls
# back to your real Edge. Connect by endpoint instead.
function Test-TcpPort([int]$p) {
  $tcp = New-Object System.Net.Sockets.TcpClient
  try { return $tcp.ConnectAsync('127.0.0.1', $p).Wait(1000) -and $tcp.Connected }
  catch { return $false } finally { $tcp.Dispose() }
}
for ($i = 0; $i -lt 40 -and -not (Test-TcpPort $Port); $i++) { Start-Sleep -Milliseconds 250 }
if (Test-TcpPort $Port) {
  Write-Host "Ready. CDP on 127.0.0.1:$Port" -ForegroundColor Green
  Write-Host "Point the tools at it with:  edgeai --endpoint http://127.0.0.1:$Port <command>"
} else {
  Write-Warning "Debug port $Port is not accepting connections. Check edge://version in the new window for the --remote-debugging-port flag, and that policy RemoteDebuggingAllowed is not disabled."
}
