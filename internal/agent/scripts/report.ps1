# report.ps1 - collect the last DSC run status as JSON on stdout.
# The agent calls this after an apply or test to gather the status that is then
# posted to the pull server via SendReport. Only JSON is written to stdout.
param(
    [switch]$Json
)

$ErrorActionPreference = 'Stop'

$status = 'Failure'
$rebootRequested = $false
$errors = @()

try {
    $lcm = Get-DscLocalConfigurationManager -ErrorAction Stop
    if ($null -ne $lcm) {
        $status = if ($lcm.ConfigurationMode) { 'Success' } else { 'Failure' }
        $rebootRequested = [bool]$lcm.RebootNodeIfNeeded
    }
} catch {
    [Console]::Error.WriteLine("report: $($_.Exception.Message)")
    $errors = @($_.Exception.Message)
}

$report = [pscustomobject]@{
    Status           = $status
    RebootRequested  = $rebootRequested
    Errors           = $errors
    OperationType    = 'Consistency'
    RefreshMode      = 'Pull'
    ReportFormatVersion = '2.0'
}

if ($Json) {
    $report | ConvertTo-Json -Compress
} else {
    $report | ConvertTo-Json -Compress
}
