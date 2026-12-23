# report.ps1 - collect the last DSC run status as JSON on stdout.
# The agent calls this after an apply or test to gather the status that is then
# posted to the pull server via SendReport. It reads the real, per-resource run
# data (Get-DscConfigurationStatus) so the report carries the JobId, timestamps,
# resources and errors the server's state machine reads. It never hard-codes a
# success result (review F4).
param(
    [switch]$Json
)

$ErrorActionPreference = 'Stop'

$report = [pscustomobject]@{
    JobId               = ''
    Status              = 'Failure'
    StartTime           = ''
    EndTime             = ''
    RebootRequested     = $false
    Errors              = @()
    StatusData          = @()
    RefreshMode         = 'Push'
    ReportFormatVersion = '2.0'
}

try {
    $run = Get-DscConfigurationStatus -ErrorAction SilentlyContinue
    if ($null -ne $run) {
        $report.Status = [string]$run.Status
        $report.JobId = [string]$run.JobId
        $report.RebootRequested = [bool]$run.RebootRequested
        if ($run.StartTime) { $report.StartTime = [string]$run.StartTime }
        if ($run.EndTime) { $report.EndTime = [string]$run.EndTime }
        if ($run.StatusData) { $report.StatusData = @($run.StatusData) }
        if ($run.Errors) {
            foreach ($e in $run.Errors) { $report.Errors += [string]$e }
        }
    }
} catch {
    [Console]::Error.WriteLine("report: $($_.Exception.Message)")
}

if ($Json) {
    Write-Output (ConvertTo-Json -Compress -InputObject $report)
} else {
    # Human-readable summary (never a secret) used by `status`/logs.
    Write-Output ("report status=" + $report.Status + " job=" + $report.JobId + " reboot=" + $report.RebootRequested)
}
