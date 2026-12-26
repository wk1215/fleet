<#
.SYNOPSIS
  Install the fleet client for the current user (no admin needed).

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\install-client.ps1 -Bin .\fleet-windows-amd64.exe
#>
param(
    [string]$Bin = ".\fleet-windows-amd64.exe",
    [string]$Dir = "$env:LOCALAPPDATA\Programs\fleet"
)

$ErrorActionPreference = "Stop"
if (-not (Test-Path -LiteralPath $Bin)) { throw "binary not found: $Bin" }

New-Item -ItemType Directory -Force -Path $Dir | Out-Null
Copy-Item -LiteralPath $Bin -Destination (Join-Path $Dir "fleet.exe") -Force

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($null -eq $userPath) { $userPath = "" }
if ($userPath -notlike "*$Dir*") {
    $newPath = if ($userPath) { "$userPath;$Dir" } else { $Dir }
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    Write-Host "Added $Dir to the user PATH (open a new terminal to pick it up)."
}

Write-Host "Installed: $(Join-Path $Dir 'fleet.exe')"
Write-Host ""
Write-Host "Next steps:"
Write-Host "  fleet"
Write-Host "  fleet add --name home --addr <IP>:7443 --token <token> --user <ssh-user>"
