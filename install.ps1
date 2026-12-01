#Requires -Version 5.1
<#
.SYNOPSIS
  Install Alkanet, a universal model manager, on Windows.
.DESCRIPTION
  Build alkanetd.exe and aknt.exe, install them in the user directory,
  add that directory to PATH, and initialize config.toml if it is missing.
.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\install.ps1
#>
[CmdletBinding()]
param(
    [string]$Prefix = (Join-Path $env:LOCALAPPDATA 'Programs\alkanet'),
    [switch]$Uninstall,
    [switch]$NoPath
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$cliExe = Join-Path $Prefix 'aknt.exe'
$daemonExe = Join-Path $Prefix 'alkanetd.exe'
$configDir = Join-Path $env:USERPROFILE '.config\alkanet'

function Fail([string]$message) {
    Write-Host "Error: $message" -ForegroundColor Red
    exit 1
}
function Ok([string]$message) {
    Write-Host $message -ForegroundColor Green
}

if ($Uninstall) {
    if (Test-Path $cliExe) { Remove-Item $cliExe -Force }
    if (Test-Path $daemonExe) { Remove-Item $daemonExe -Force }
    Ok "Removed $cliExe and $daemonExe. Configuration is still in $configDir."
    exit 0
}

if (-not (Get-Command cargo -ErrorAction SilentlyContinue)) {
    Fail 'Rust is required. Install it from https://rustup.rs'
}
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Fail 'Go is required. Install it from https://go.dev/dl/'
}

Write-Host '== Build alkanetd (Rust) and aknt (Go) =='
Push-Location $root
try {
    if (Test-Path (Join-Path $root 'Cargo.lock')) {
        cargo build --release --locked --bin alkanetd
    } else {
        cargo build --release --bin alkanetd
    }
    if ($LASTEXITCODE -ne 0) { Fail 'cargo build failed' }

    go build -trimpath -ldflags="-s -w" -o "target\release\aknt.exe" .\cmd\aknt
    if ($LASTEXITCODE -ne 0) { Fail 'go build failed' }
} finally {
    Pop-Location
}

New-Item -ItemType Directory -Force -Path $Prefix | Out-Null
$builtDaemon = Join-Path $root 'target\release\alkanetd.exe'
$builtCli = Join-Path $root 'target\release\aknt.exe'
if (-not (Test-Path $builtDaemon)) { Fail "Build output not found: $builtDaemon" }
if (-not (Test-Path $builtCli)) { Fail "Build output not found: $builtCli" }
Copy-Item $builtDaemon $daemonExe -Force
Copy-Item $builtCli $cliExe -Force
Ok "Installed $cliExe and $daemonExe."

if (-not $NoPath) {
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $userPath) { $userPath = '' }
    if ($userPath -notlike "*$Prefix*") {
        $newPath = $userPath.TrimEnd(';') + ';' + $Prefix
        [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        Ok 'Added the installation directory to your PATH. Open a new terminal to use it.'
    } else {
        Ok 'Your PATH already includes the installation directory.'
    }
}
$env:Path = "$Prefix;$env:Path"

Write-Host '== Initialize configuration =='
& $cliExe config path | Out-Null
if ($LASTEXITCODE -ne 0) { Fail 'aknt config path failed to initialize configuration' }

Write-Host ''
Ok 'Installation complete.'
Write-Host 'Get started: aknt help'
Write-Host 'Check your setup: aknt status --check'
