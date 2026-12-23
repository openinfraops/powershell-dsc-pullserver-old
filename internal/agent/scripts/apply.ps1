# apply.ps1 - apply a downloaded MOF to the LCM and report the result as JSON.
# The agent hands over a per-run DIRECTORY that contains the MOF named
# <target>.mof (the file name Start-DscConfiguration expects for this server:
# <computername>.mof or localhost.mof). Start-DscConfiguration -Path takes the
# containing directory, NOT the file (review F5).
# Arguments (allow-listed by psrun):
#   -RunDir <path>   absolute path to the directory containing <target>.mof
#   -ModulePath <path>  optional module install root (unused by the LCM apply)
#   -Force   re-apply even if the LCM reports the config is already present
# Only one JSON object is written to stdout; diagnostics go to stderr.
param(
    [Parameter(Mandatory=$true)]
    [string]$RunDir,
    [string]$ModulePath,
    [switch]$Force
)

$ErrorActionPreference = 'Stop'

function Write-Json([hashtable]$o) {
    Write-Output (ConvertTo-Json -Compress -InputObject $o)
}

if (-not (Test-Path -LiteralPath $RunDir -PathType Container)) {
    [Console]::Error.WriteLine("apply: run directory not found: $RunDir")
    Write-Json @{ Status = 'Failure'; Error = 'apply: run directory not found' }
    exit 1
}

# Locate the MOF in the run directory. We look for exactly one .mof so a stray
# file cannot be picked up; the agent names it <target>.mof.
$mof = Get-ChildItem -LiteralPath $RunDir -Filter '*.mof' -File -ErrorAction SilentlyContinue
if ($null -eq $mof -or $mof.Count -eq 0) {
    [Console]::Error.WriteLine("apply: no .mof in run directory: $RunDir")
    Write-Json @{ Status = 'Failure'; Error = 'apply: no .mof in run directory' }
    exit 1
}
if ($mof.Count -gt 1) {
    [Console]::Error.WriteLine("apply: multiple .mof files in run directory: $RunDir")
    Write-Json @{ Status = 'Failure'; Error = 'apply: ambiguous MOF in run directory' }
    exit 1
}

try {
    $params = @{ Path = $RunDir; Wait = $true; Verbose = $false; ErrorAction = 'Stop' }
    if ($Force) { $params.Force = $true }
    Start-DscConfiguration @params | Out-Null

    # A successful Start-DscConfiguration does not mean the node is compliant
    # (it may have failed a resource); the authoritative answer comes from the
    # last run status and a configuration test, never from a hard-coded value.
    $statusRun = Get-DscConfigurationStatus -ErrorAction Stop
    $status = 'Failure'
    $reboot = $false
    $errors = @()
    $statusData = @()
    if ($null -ne $statusRun) {
        $status = [string]$statusRun.Status
        $reboot = [bool]$statusRun.RebootRequested
        if ($statusRun.StatusData) { $statusData = @($statusRun.StatusData) }
        if ($statusRun.Errors) {
            foreach ($e in $statusRun.Errors) { $errors += [string]$e }
        }
    }

    # Cross-check with the configuration test so a resource that failed is never
    # reported as success (review F3: a failed apply must not validate the node).
    $test = Test-DscConfiguration -ErrorAction Stop
    if ($null -eq $test -or -not [bool]$test.InDesiredState) {
        $status = 'Failure'
        $errors += 'Test-DscConfiguration reported the node is not in the desired state'
    } elseif ($status -ne 'Success') {
        # The test passed but the run status is not success; trust the test only
        # when the run status is absent, otherwise keep the run status.
        if ([string]::IsNullOrEmpty($status) -or $status -eq 'OK') {
            $status = 'Success'
        }
    }

    Write-Json @{
        Status          = $status
        RebootRequested = $reboot
        Errors          = $errors
        StatusData      = $statusData
    }
    if ($status -ne 'Success') { exit 1 }
    exit 0
} catch {
    [Console]::Error.WriteLine("apply: $($_.Exception.Message)")
    Write-Json @{ Status = 'Failure'; Error = $_.Exception.Message }
    exit 1
}
