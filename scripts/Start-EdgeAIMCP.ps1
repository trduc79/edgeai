<#
.SYNOPSIS
  Start the edgeai MCP stdio server with variables loaded from a .env file.

.DESCRIPTION
  edgeai itself only reads the process environment, and MCP clients do not load
  .env files. This wrapper loads the repo's .env (or -EnvFile) into the process
  environment, then launches `edgeai.exe mcp` with stdin/stdout untouched so the
  MCP protocol still flows over stdio.

  Values already present in the process environment (for example from the MCP
  client's "env" block) take precedence over the .env file.

.PARAMETER EnvFile
  Path to the .env file. Default: <repo>\.env

.PARAMETER AllowEval
  Pass --allow-eval to `edgeai mcp` (exposes edge_evaluate).

.EXAMPLE
  .\scripts\Start-EdgeAIMCP.ps1
  .\scripts\Start-EdgeAIMCP.ps1 -EnvFile .\config\clone.env -AllowEval
#>
param(
    [string]$EnvFile = (Join-Path (Split-Path -Parent $PSScriptRoot) '.env'),
    [switch]$AllowEval
)

$ErrorActionPreference = 'Stop'

function Write-Err([string]$Message) {
    [Console]::Error.WriteLine("edgeai-mcp: $Message")
}

if (Test-Path -LiteralPath $EnvFile) {
    foreach ($raw in Get-Content -LiteralPath $EnvFile) {
        $line = $raw.Trim()
        if (-not $line -or $line.StartsWith('#')) { continue }
        if ($line -match '^export\s+') { $line = $line -replace '^export\s+', '' }

        $eq = $line.IndexOf('=')
        if ($eq -lt 1) { continue }

        $key = $line.Substring(0, $eq).Trim()
        $val = $line.Substring($eq + 1).Trim()
        if ($val.Length -ge 2 -and (
            ($val.StartsWith('"') -and $val.EndsWith('"')) -or
            ($val.StartsWith("'") -and $val.EndsWith("'")))) {
            $val = $val.Substring(1, $val.Length - 2)
        }
        if (-not $key) { continue }

        # Keep variables the caller already set (MCP client "env", shell, etc.).
        if (-not [Environment]::GetEnvironmentVariable($key, 'Process')) {
            [Environment]::SetEnvironmentVariable($key, $val, 'Process')
        }
    }
} else {
    Write-Err "env file not found: $EnvFile (continuing without it)"
}

$root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $root 'bin\edgeai.exe'
if (-not (Test-Path -LiteralPath $exe)) {
    Write-Err "edgeai.exe not found at $exe - run .\build.ps1 first"
    exit 1
}

$mcpArgs = @('mcp')
if ($AllowEval) { $mcpArgs += '--allow-eval' }

& $exe @mcpArgs
exit $LASTEXITCODE
