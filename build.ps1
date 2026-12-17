# Build a small, static edgeai.exe (no runtime needed).
# By default a portable Go is downloaded into .tools\ (once, checksum-verified)
# and used for the build; nothing is installed system-wide. Pass -SystemGo to
# build with a Go already on PATH instead (Go 1.22+).
param(
  [string]$Out = "bin\edgeai.exe",
  [switch]$SystemGo,
  [string]$GoVersion = 'latest'
)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
  if ($SystemGo) {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) { throw "-SystemGo given but 'go' is not on PATH" }
  } else {
    . (Join-Path $PSScriptRoot 'scripts\Use-PortableGo.ps1') -Version $GoVersion
  }
  New-Item -ItemType Directory -Force -Path (Split-Path $Out) | Out-Null
  $env:CGO_ENABLED = '0'
  go vet ./...
  if ($LASTEXITCODE) { throw "go vet failed" }
  go test ./...
  if ($LASTEXITCODE) { throw "go test failed" }
  # A running orchestrator (it never idles out by default) locks the exe; stop it first.
  if (Test-Path $Out) {
    Write-Host "Stopping edgeai ($Out stop)..."
    try { & $Out stop 2>&1 | Out-Host } catch { Write-Warning "edgeai stop failed: $_" }
    $global:LASTEXITCODE = 0
    Start-Sleep -Milliseconds 500
  }
  go build -trimpath -ldflags "-s -w" -o $Out ./cmd/edgeai
  if ($LASTEXITCODE) { throw "go build failed" }
  Write-Host "Built $Out ($([math]::Round((Get-Item $Out).Length/1MB,1)) MB)" -ForegroundColor Green
} finally { Pop-Location }
