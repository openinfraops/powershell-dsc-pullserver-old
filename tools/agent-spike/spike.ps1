<#
.SYNOPSIS
  dsc-agent Windows spike (round-2 task R7, brief stop point A / V-030..V-032, V-036).

.DESCRIPTION
  Runs once on a Windows Server 2019 / 2022 (or 2016 / 2025) node to answer the
  Windows-only unknowns that a Linux build cannot: the certificate key provider
  and exportability, the LCM settings and defaults, the meta-configuration that
  makes the LCM inert while Start-DscConfiguration still works, the MOF file
  name the LCM expects, and the LCM device setting field name.

  The script is safe by default: it only reads, never mutates. The mutating
  probes are gated behind explicit switches so a routine run never neutralises
  the LCM or installs a certificate:

    -CertProbe  create a throwaway self-signed certificate, report its key
                provider / exportability / EKUs, then delete it.
    -LcmProbe   compile and apply the neutralise meta-configuration, capture the
                resulting LCM settings, then restore the original settings.

  The default run still writes a spike-results.json (see -ResultsPath) with the
  environment, the LCM settings and (when a switch was passed) the probe
  outcomes. The maintainer commits these as
  doc/agent/spike/spike-results-<os>.json.

.PARAMETER ResultsPath
  Where to write the JSON results. Defaults to .\spike-results.json.

.PARAMETER CertProbe
  Create and inspect a throwaway certificate, then delete it.

.PARAMETER LcmProbe
  Apply the neutralise meta-configuration and restore the original settings.

.PARAMETER CertificateID
  The certificate thumbprint to use for the LCM meta-configuration when
  -LcmProbe is given. When omitted the meta-configuration uses the current LCM
  CertificateID (read from Get-DscLocalConfigurationManager).
#>
[CmdletBinding()]
param(
    [string]$ResultsPath = ".\spike-results.json",
    [switch]$CertProbe,
    [switch]$LcmProbe,
    [string]$CertificateID
)

$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'

function New-FreshResult {
    return [ordered]@{
        os                     = $null
        powershell_version     = $null
        windowspowershell      = $null
        systemroot             = $null
        dotnet_version         = $null
        lcm                    = [ordered]@{}
        certificate            = [ordered]@{}
        lcm_neutral_probe      = [ordered]@{}
        mof_target_name        = $null
        notes                  = [System.Collections.Generic.List[string]]::new()
        probes                 = [System.Collections.Generic.List[object]]::new()
    }
}

function Write-Probe {
    param($Result, [string]$Id, [string]$Summary, [string]$Status)
    $Result.probes.Add([ordered]@{
        id      = $Id
        status  = $Status
        summary = $Summary
    })
}

$r = New-FreshResult
$r.os = (Get-CimInstance Win32_OperatingSystem | ForEach-Object { "$($_.Caption) ($($_.Version))" })
$r.powershell_version = $PSVersionTable.PSVersion.ToString()
$r.windowspowershell = ($PSVersionTable.PSEdition -eq 'Desktop')
$r.systemroot = $env:SystemRoot
try { $r.dotnet_version = [System.Environment]::Version.ToString() } catch { }

# --- LCM settings (read-only; V-002, V-021, V-031) ---
try {
    $dsc = Get-DscLocalConfigurationManager
    $r.lcm = [ordered]@{
        RefreshMode                   = $dsc.RefreshMode
        ConfigurationMode             = $dsc.ConfigurationMode
        ConfigurationModeFrequencyMins = $dsc.ConfigurationModeFrequencyMins
        RefreshFrequencyMins          = $dsc.RefreshFrequencyMins
        RebootNodeIfNeeded            = $dsc.RebootNodeIfNeeded
        AllowModuleOverwrite          = $dsc.AllowModuleOverwrite
        CertificateID                 = $dsc.CertificateID
        LCMVersion                    = $dsc.LCMVersion
        StatusRetentionTimeInDays     = $dsc.StatusRetentionTimeInDays
        ConfigurationDownloadManagers = @($dsc.ConfigurationDownloadManagers | ForEach-Object { $_.Namespace })
        ReportManagers                = @($dsc.ReportManagers | ForEach-Object { $_.Namespace })
    }
    Write-Probe $r 'V-021 lcm-read' 'Get-DscLocalConfigurationManager parsed into the Settings model' 'ok'
} catch {
    $r.notes.Add("LCM read failed: $($_.Exception.Message)")
    Write-Probe $r 'V-021 lcm-read' "LCM read failed: $($_.Exception.Message)" 'fail'
}

# --- Certificate probe (V-012, V-013, V-036) ---
if ($CertProbe) {
    try {
        $cn = "dsc-agent-spike-$([guid]::NewGuid().ToString('N').Substring(0,8))"
        $cert = New-SelfSignedCertificate `
            -Subject "CN=$cn" `
            -CertStoreLocation "Cert:\LocalMachine\My" `
            -KeyExportPolicy NonExportable `
            -KeySpec KeyExchange `
            -KeyAlgorithm RSA `
            -KeyLength 2048 `
            -NotAfter (Get-Date).AddDays(2)
        try {
            $r.certificate = [ordered]@{
                thumbprint    = $cert.Thumbprint
                algorithm     = $cert.PublicKey.Oid.FriendlyName
                key_size      = $cert.PublicKey.Key.KeySize
                not_after     = $cert.NotAfter.ToString('o')
                ekus          = @($cert.Extensions | ForEach-Object { $_.Oid.FriendlyName })
            }
            # The provider/exportability details depend on whether the key is a
            # CSP (CAPI) or CNG key; report what we can without failing the probe.
            try {
                $priv = $cert.PrivateKey
                $r.certificate.has_private_key = ($null -ne $priv)
                if ($priv) {
                    $csp = $priv.CspKeyContainerInfo
                    $r.certificate.key_provider = if ($csp) { $csp.ProviderName } else { $null }
                    $r.certificate.private_key_exportable = if ($csp) { $csp.Exportable } else { $null }
                }
            } catch {
                $r.certificate.key_provider = "unreadable ($($_.Exception.Message))"
                $r.certificate.private_key_exportable = $null
            }
            Write-Probe $r 'V-013 cert-key-provider' "Key provider / exportability / EKUs captured" 'ok'
        } finally {
            Remove-Item "Cert:\LocalMachine\My\$($cert.Thumbprint)" -Force -ErrorAction SilentlyContinue
        }
    } catch {
        $r.notes.Add("Certificate probe failed: $($_.Exception.Message)")
        Write-Probe $r 'V-013 cert-key-provider' "Certificate probe failed: $($_.Exception.Message)" 'fail'
    }
}

# --- LCM neutralise / restore probe (V-031, V-032) ---
if ($LcmProbe) {
    $prevRefresh = $r.lcm.RefreshMode
    $prevConfig  = $r.lcm.ConfigurationMode
    $prevReboot  = $r.lcm.RebootNodeIfNeeded
    $prevCert    = if ($CertificateID) { $CertificateID } else { $r.lcm.CertificateID }
    try {
        $dir = Join-Path $env:TEMP "dsc-agent-spike-$([guid]::NewGuid().ToString('N'))"
        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        $scriptPath = Join-Path $dir 'neutralise.ps1'
        $cfgText = @"
Configuration NeutraliseSpike {
    Node localhost {
        LocalConfigurationManager {
            RefreshMode = 'Push'
            ConfigurationMode = 'ApplyOnly'
            RebootNodeIfNeeded = \$false
            CertificateID = '$prevCert'
        }
    }
}
"@
        Set-Content -Path $scriptPath -Value $cfgText -Encoding UTF8
        # Dot-source to define the Configuration, then compile the .mof.
        . $scriptPath
        NeutraliseSpike -OutputPath $dir
        Set-DscLocalConfigurationManager -Path $dir -Force -Verbose
        Start-Sleep -Seconds 2
        $after = Get-DscLocalConfigurationManager
        $r.lcm_neutral_probe = [ordered]@{
            before_refresh_mode     = $prevRefresh
            after_refresh_mode      = $after.RefreshMode
            before_config_mode      = $prevConfig
            after_config_mode       = $after.ConfigurationMode
            before_reboot_needed    = $prevReboot
            after_reboot_needed     = $after.RebootNodeIfNeeded
            certificate_id_used     = $prevCert
            lcm_version             = $after.LCMVersion
            restored                = $false
        }
        Write-Probe $r 'V-031 lcm-neutralise' 'Neutralise meta-configuration applied and LCM settings captured' 'ok'
    } catch {
        $r.notes.Add("LCM neutralise probe failed: $($_.Exception.Message)")
        Write-Probe $r 'V-031 lcm-neutralise' "LCM neutralise probe failed: $($_.Exception.Message)" 'fail'
    } finally {
        # Best-effort restore of the original LCM settings.
        try {
            Set-DscLocalConfigurationManager -RefreshMode $prevRefresh -ConfigurationMode $prevConfig -Force -Verbose
            $r.lcm_neutral_probe.restored = $true
            Write-Probe $r 'V-032 lcm-restore' 'Original LCM settings restored' 'ok'
        } catch {
            $r.notes.Add("LCM restore failed: $($_.Exception.Message)")
            Write-Probe $r 'V-032 lcm-restore' "LCM restore failed: $($_.Exception.Message)" 'fail'
        }
        Remove-Item -Path $dir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

# --- MOF target file name (V-030): report the convention and the LCM's own copy ---
try {
    $c = Get-ChildItem "$env:windir\System32\Configuration\*.mof" -ErrorAction SilentlyContinue
    $r.mof_target_name = [ordered]@{
        lcm_configuration_dir = "$env:windir\System32\Configuration"
        current_mof_present   = (Test-Path "$env:windir\System32\Configuration\Current.mof")
        previous_mof_present  = (Test-Path "$env:windir\System32\Configuration\Previous.mof")
        note                  = 'The exact file name Start-DscConfiguration -Path needs is confirmed by applying a MOF (V-030, lab).'
    }
    Write-Probe $r 'V-030 mof-target-name' 'LCM configuration directory inspected (file name still lab-confirmed)' 'ok'
} catch {
    $r.notes.Add("MOF path probe failed: $($_.Exception.Message)")
    Write-Probe $r 'V-030 mof-target-name' "MOF path probe failed: $($_.Exception.Message)" 'fail'
}

$r | ConvertTo-Json -Depth 8 | Set-Content -Path $ResultsPath -Encoding UTF8
Write-Host "Wrote $ResultsPath"
