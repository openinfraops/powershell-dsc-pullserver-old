# get-lcm-settings.ps1 - report the LCM settings as one JSON object on stdout.
# Invoked by the dsc-agent as: powershell -NoProfile -ExecutionPolicy Bypass -File get-lcm-settings.ps1
# Only JSON is written to stdout; diagnostics go to stderr so the agent can parse
# stdout strictly. VERIFY(F6): the LCMVersion field name is stable across the
# Windows Server versions we target (2016-2025).
param()
$ErrorActionPreference = 'Stop'

# Defaults used when the LCM is not yet configured (the agent may start first).
$mode = 'ApplyAndMonitor'
$refresh = 'Pull'
$agentId = ''
$lcmv = ''
$certId = ''
$refreshMins = 30
$consistencyMins = 15
$reboot = $false
$repo = ''
$report = ''
$retention = 10

try {
    $lcm = Get-DscLocalConfigurationManager -ErrorAction Stop
    if ($null -ne $lcm) {
        if ($lcm.ConfigurationMode) { $mode = [string]$lcm.ConfigurationMode }
        if ($lcm.RefreshMode) { $refresh = [string]$lcm.RefreshMode }
        $agentId = [string]$lcm.AgentId
        $lcmv = [string]$lcm.LCMVersion
        $certId = [string]$lcm.CertificateID
        $refreshMins = [int]$lcm.RefreshFrequencyMins
        $consistencyMins = [int]$lcm.ConfigurationModeFrequencyMins
        $reboot = [bool]$lcm.RebootNodeIfNeeded
        $repo = [string]$lcm.ConfigurationRepositoryWeb
        $report = [string]$lcm.ReportServerWeb
        $retention = [int]$lcm.StatusRetentionTimeInDays
    }
} catch {
    [Console]::Error.WriteLine("get-lcm-settings: Get-DscLocalConfigurationManager failed: $($_.Exception.Message)")
}

[pscustomobject]@{
    AgentId                    = $agentId
    NodeName                   = $env:COMPUTERNAME
    LCMVersion                 = $lcmv
    CertificateID              = $certId
    ConfigurationMode          = $mode
    RefreshMode                = $refresh
    RefreshIntervalMinutes     = $refreshMins
    ConsistencyIntervalMinutes = $consistencyMins
    RebootNodeIfNeeded         = $reboot
    ConfigurationRepositoryWeb = $repo
    ReportServerWeb            = $report
    StatusRetentionTimeInDays  = $retention
} | ConvertTo-Json -Compress
