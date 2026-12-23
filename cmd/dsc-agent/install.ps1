# install.ps1 — install or upgrade the dsc-agent Windows service.
#
# Shipped next to dsc-agent.exe. This is the first-version installer: it lays down
# the binary and scripts into C:\Program Files\DscAgent, writes a default config
# if none exists, calls `dsc-agent install` (which re-applies service settings and
# the data-directory ACLs) and starts the service. It is idempotent: re-running it
# updates an existing service without failing (brief WP2/WP11).
#
# The agent never replaces its own binary. To upgrade: stop the service, copy the
# new dsc-agent.exe over the old one, run install.ps1 again, start the service.
#
# VERIFY(WP11): run on a real node and confirm the service installs/runs/stops
# cleanly and the ACL read-back succeeds; confirmed in the Windows lab.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File install.ps1 [-BinaryPath <path>] [-KeyFile <path>]
#
#   -BinaryPath  Path to the dsc-agent.exe to install (defaults to the script dir).
#   -KeyFile     One-shot registration key file, passed to `dsc-agent enroll
#                --key-file`; the agent deletes it after reading. When omitted the
#                agent reads the key from standard input or DSC_AGENT_KEY.

[CmdletBinding()]
param(
    [string]$BinaryPath = "",
    [string]$KeyFile = ""
)

$ErrorActionPreference = "Stop"

$programDir = "C:\Program Files\DscAgent"
$dataDir    = "C:\ProgramData\DscAgent"
$exe        = Join-Path $programDir "dsc-agent.exe"

if (-not (Test-Path $programDir)) {
    New-Item -ItemType Directory -Path $programDir -Force | Out-Null
}

if ($BinaryPath -eq "") {
    $BinaryPath = Join-Path $PSScriptRoot "dsc-agent.exe"
}
if (-not (Test-Path $BinaryPath)) {
    throw "binary not found: $BinaryPath"
}

# Lay down the binary. Stop a running service first so the file is not locked; the
# service is not replaced by itself (the agent never replaces its own binary).
$svc = Get-Service -Name "DscAgent" -ErrorAction SilentlyContinue
if ($svc -and $svc.Status -ne "Stopped") {
    Stop-Service -Name "DscAgent" -Force
}

Copy-Item -Path $BinaryPath -Destination $exe -Force

# Write a default config if there is none yet. Any existing config is preserved so
# re-running install never silently overwrites operator settings.
$config = Join-Path $dataDir "config.json"
if (-not (Test-Path $config)) {
    New-Item -ItemType Directory -Path $dataDir -Force | Out-Null
    @'
{
  "server_url": "https://dsc.contoso.local:8080",
  "log_level": "info",
  "log_max_mb": 10,
  "log_files": 5,
  "mof_retention": 3,
  "enrolment_timeout_hours": 72,
  "proxy": { "url": "", "bypass": ["<local>"], "credential_ref": "" },
  "policy": {
    "configuration_mode": "ApplyAndMonitor",
    "refresh_interval_minutes": 30,
    "consistency_interval_minutes": 15,
    "reboot_if_needed": false,
    "action_after_reboot": "ContinueConfiguration",
    "allow_module_overwrite": false,
    "max_download_mb": 500,
    "status_retention_days": 10
  }
}
'@ | Set-Content -Path $config -Encoding UTF8
}

# Install/update the service and ACLs (idempotent).
& $exe install

# Attempt enrolment. The registration key is never persisted by the agent beyond a
# machine-DPAPI-protected pending file, and is never logged. If enrolment cannot
# complete now (server unreachable, deny mode, ...) the service retries while the
# pending key exists.
if ($KeyFile -ne "") {
    & $exe enroll --key-file $KeyFile
} else {
    & $exe enroll
}

# Start the service if it is installed.
if (Get-Service -Name "DscAgent" -ErrorAction SilentlyContinue) {
    Start-Service -Name "DscAgent"
    Write-Host "DscAgent service installed and started."
} else {
    Write-Host "DscAgent service installed (not started)."
}
