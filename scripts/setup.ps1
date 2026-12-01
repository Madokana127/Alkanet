#Requires -Version 5.1
param([string]$Aknt = 'aknt')

$ErrorActionPreference = 'Stop'
$executable = Get-Command $Aknt -CommandType Application -ErrorAction SilentlyContinue
if (-not $executable -and $Aknt -eq 'aknt') {
    $installed = Join-Path $env:LOCALAPPDATA 'Programs\alkanet\aknt.exe'
    $executable = Get-Command $installed -CommandType Application -ErrorAction SilentlyContinue
}
if (-not $executable) {
    throw 'aknt not found. Install Alkanet or pass -Aknt <path-to-aknt.exe>.'
}

& $executable.Source setup
exit $LASTEXITCODE
