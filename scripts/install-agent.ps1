#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Install the fleet agent as a Windows service (runs as LocalSystem).

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\install-agent.ps1 -Bin .\fleetd-windows-amd64.exe -Root "C:\Users\me"

.NOTES
  The agent listens on TCP 7443 by default and protects access with the
  generated token + TLS certificate pinning. Open the port in Windows Firewall
  (this script adds the rule) and, if the host is behind a router, forward it.
#>
param(
    [string]$Bin = ".\fleetd-windows-amd64.exe",
    [string]$Listen = "0.0.0.0:7443",
    [string]$Root = "$env:USERPROFILE",
    [string]$Name = $env:COMPUTERNAME,
    [int]$SSHPort = 22,
    [string]$RelayAddr = "",
    [string]$RelayToken = "",
    [string]$RelayFingerprint = "",
    [string]$ServiceName = "FleetAgent",
    [string]$Config = "$env:ProgramData\fleet\fleetd.json",
    [string]$InstallDir = "$env:ProgramFiles\Fleet"
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path -LiteralPath $Bin)) {
    throw "binary not found: $Bin"
}
if (-not (Test-Path -LiteralPath $Root)) {
    throw "root directory not found: $Root"
}

$binPath = Join-Path $InstallDir "fleetd.exe"
$cfgDir = Split-Path -Parent $Config

New-Item -ItemType Directory -Force -Path $InstallDir, $cfgDir | Out-Null
Copy-Item -LiteralPath $Bin -Destination $binPath -Force

# init is idempotent: existing token and certificates are preserved.
$initArgs = @("init", "-config", $Config, "-listen", $Listen, "-root", $Root, "-name", $Name, "-ssh-port", "$SSHPort")
if ($RelayAddr) {
    $initArgs += @("-relay-addr", $RelayAddr, "-relay-token", $RelayToken, "-relay-fingerprint", $RelayFingerprint)
}
& $binPath @initArgs
if ($LASTEXITCODE -ne 0) { throw "fleetd init failed" }

# The service runs as SYSTEM, so restrict the config (token + key) to SYSTEM/Admins.
& icacls $cfgDir /inheritance:r /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null

if (Get-Service -Name $ServiceName -ErrorAction SilentlyContinue) {
    Stop-Service -Name $ServiceName -Force -ErrorAction SilentlyContinue
    & sc.exe delete $ServiceName | Out-Null
    Start-Sleep -Seconds 2
}

New-Service -Name $ServiceName `
    -BinaryPathName "`"$binPath`" run -config `"$Config`" -service" `
    -DisplayName "Fleet Agent" `
    -Description "Fleet host agent (TLS + token file API and host info)" `
    -StartupType Automatic | Out-Null

# Restart on failure.
& sc.exe failure $ServiceName reset= 86400 actions= restart/5000/restart/5000/restart/5000 | Out-Null

Start-Service -Name $ServiceName
Start-Sleep -Seconds 1
Get-Service -Name $ServiceName | Format-Table -AutoSize

$port = ($Listen -split ":")[-1]
if (-not (Get-NetFirewallRule -DisplayName "Fleet Agent" -ErrorAction SilentlyContinue)) {
    New-NetFirewallRule -DisplayName "Fleet Agent" -Direction Inbound -Protocol TCP -LocalPort $port -Action Allow -Profile Any | Out-Null
}

# Windows OpenSSH defaults to cmd.exe, which cannot run many common commands.
# Point interactive and remote SSH sessions at Windows PowerShell.
$sshReg = "HKLM:\SOFTWARE\OpenSSH"
if (-not (Test-Path $sshReg)) {
    New-Item -Path $sshReg -Force | Out-Null
}
$powershell = Join-Path $env:SystemRoot "System32\WindowsPowerShell\v1.0\powershell.exe"
New-ItemProperty -Path $sshReg -Name DefaultShell -Value $powershell -PropertyType String -Force | Out-Null
New-ItemProperty -Path $sshReg -Name DefaultShellCommandOption -Value "-Command" -PropertyType String -Force | Out-Null
if (Get-Service -Name sshd -ErrorAction SilentlyContinue) {
    Restart-Service -Name sshd -Force
}

Write-Host ""
Write-Host "================ agent installed ================"
& $binPath show -config $Config
Write-Host ""
Write-Host "If this host is behind a router, forward TCP $port to it."
Write-Host "Logs: $(Join-Path $cfgDir 'fleetd.log')"
Write-Host "Manual run (debug): $binPath run -config `"$Config`" -verbose"
