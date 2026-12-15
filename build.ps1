# Build a small, static edgeai.exe (no runtime needed). Requires Go 1.22+.
param([string]$Out = "bin\edgeai.exe")
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
  New-Item -ItemType Directory -Force -Path (Split-Path $Out) | Out-Null
  $env:CGO_ENABLED = '0'
  go vet ./...
  go test ./...
  go build -trimpath -ldflags "-s -w" -o $Out ./cmd/edgeai
  Write-Host "Built $Out ($([math]::Round((Get-Item $Out).Length/1MB,1)) MB)" -ForegroundColor Green
} finally { Pop-Location }
