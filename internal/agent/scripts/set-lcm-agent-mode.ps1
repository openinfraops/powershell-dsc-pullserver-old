# set-lcm-agent-mode.ps1 - neutralise the LCM so the dsc-agent is the sole actor.
# Invoked by dsc-agent with allow-listed, non-interpolated arguments.
# It compiles and applies a meta-configuration with Set-DscLocalConfigurationManager
# -Path, rather than passing -RefreshMode/-ConfigurationMode to that cmdlet, which
# Windows PowerShell 5.1 does not accept (review F6).
# VERIFY(F6): the exact meta-configuration that makes the LCM inert while
# Start-DscConfiguration still works; and that re-applying it does not trigger a
# new LCM registration or certificate generation.
param(
    [string]$RefreshMode = 'Push',
    [string]$ConfigurationMode = 'ApplyOnly',
    [bool]$RebootNodeIfNeeded = $false,
    [string]$CertificateID = ''
)
$ErrorActionPreference = 'Stop'

# VERIFY(F6): the meta-configuration output directory. The agent should pass a
# path under its protected data directory; for now it uses a per-call temp dir.
$out = Join-Path $env:TEMP ("dsc-lcm-meta-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $out | Out-Null
try {
    Configuration DscLcmMeta {
        param($RefreshMode, $ConfigurationMode, $RebootNodeIfNeeded, $CertificateID)
        Node 'localhost' {
            LocalConfigurationManager {
                RefreshMode = $RefreshMode
                ConfigurationMode = $ConfigurationMode
                RebootNodeIfNeeded = $RebootNodeIfNeeded
                # No ConfigurationRepositoryWeb / ReportServerWeb => inert for pulling.
                if ($CertificateID) { CertificateID = $CertificateID }
            }
        }
    }
    DscLcmMeta -RefreshMode $RefreshMode -ConfigurationMode $ConfigurationMode `
        -RebootNodeIfNeeded $RebootNodeIfNeeded -CertificateID $CertificateID -OutputPath $out
    Set-DscLocalConfigurationManager -Path $out -Force
    [pscustomobject]@{ Status = 'OK' } | ConvertTo-Json -Compress
} finally {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue -Path $out
}
