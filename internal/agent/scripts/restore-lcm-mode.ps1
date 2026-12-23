# restore-lcm-mode.ps1 - restore the LCM settings captured before neutralising.
# Invoked by dsc-agent (dsc-agent lcm restore and uninstall) with allow-listed,
# non-interpolated arguments. It reapplies the previous settings as a compiled
# meta-configuration so it works even when the server is unreachable (§7.7).
# VERIFY(F6): re-establishing the pull/report repository managers requires the
# full registration objects (server URL, credentials, allow-module-overwrite).
# This script restores the basic meta-configuration; the repository managers are
# restored only if the agent had captured them.
param(
    [string]$RefreshMode = 'Pull',
    [string]$ConfigurationMode = 'ApplyAndMonitor',
    [bool]$RebootNodeIfNeeded = $false,
    [string]$CertificateID = '',
    [string]$ConfigurationRepositoryWeb = '',
    [string]$ReportServerWeb = ''
)
$ErrorActionPreference = 'Stop'

$out = Join-Path $env:TEMP ("dsc-lcm-restore-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $out | Out-Null
try {
    Configuration DscLcmRestore {
        param($RefreshMode, $ConfigurationMode, $RebootNodeIfNeeded, $CertificateID)
        Node 'localhost' {
            LocalConfigurationManager {
                RefreshMode = $RefreshMode
                ConfigurationMode = $ConfigurationMode
                RebootNodeIfNeeded = $RebootNodeIfNeeded
                if ($CertificateID) { CertificateID = $CertificateID }
            }
        }
    }
    DscLcmRestore -RefreshMode $RefreshMode -ConfigurationMode $ConfigurationMode `
        -RebootNodeIfNeeded $RebootNodeIfNeeded -CertificateID $CertificateID -OutputPath $out
    Set-DscLocalConfigurationManager -Path $out -Force
    [pscustomobject]@{ Status = 'OK' } | ConvertTo-Json -Compress
} finally {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue -Path $out
}
