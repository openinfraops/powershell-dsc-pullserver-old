# lcm.ps1 - report the LCM status as JSON on stdout.
# Invoked by the dsc-agent as: powershell -NoProfile -ExecutionPolicy Bypass -File lcm.ps1 <action>
# Action is one of: get (default). Only JSON is written to stdout; all diagnostics
# go to stderr so the agent can parse stdout strictly.
param(
    [ValidateSet('get','test','apply')]
    [string]$Action = 'get'
)

$ErrorActionPreference = 'Stop'

function Get-LcmStatus {
    $mode = 'ApplyAndMonitor'
    try {
        $lcm = Get-DscLocalConfigurationManager -ErrorAction Stop
        if ($null -ne $lcm -and $lcm.ConfigurationMode) {
            $mode = [string]$lcm.ConfigurationMode
        }
    } catch {
        # The agent may run before LCM is configured; report the default and note
        # the diagnostic on stderr.
        [Console]::Error.WriteLine("lcm: Get-DscLocalConfigurationManager failed: $($_.Exception.Message)")
    }
    [pscustomobject]@{
        ConfigurationMode = $mode
        RefreshMode       = 'Pull'
        Status            = 'OK'
    } | ConvertTo-Json -Compress
}

switch ($Action) {
    'get'   { Get-LcmStatus }
    'test'  { Get-LcmStatus }
    'apply' { Get-LcmStatus }
}
