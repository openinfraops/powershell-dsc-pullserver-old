# apply.ps1 - apply a downloaded MOF to the LCM and report the result as JSON.
# Arguments (allow-listed by psrun):
#   -MofPath <path>  absolute path to the .mof to apply
#   -ModulePath <path>  optional module install root (not used by the LCM apply)
#   -Force  re-apply even if the LCM reports the config is already present
# Only JSON is written to stdout; diagnostics go to stderr.
param(
    [Parameter(Mandatory=$true)]
    [string]$MofPath,
    [string]$ModulePath,
    [switch]$Force
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path -LiteralPath $MofPath -PathType Leaf)) {
    [Console]::Error.WriteLine("apply: MOF not found: $MofPath")
    Write-Output '{"Status":"Failed","Error":"MOF not found"}'
    exit 1
}

try {
    $args = @{ FileName = $MofPath }
    if ($Force) { $args.Force = $true }
    Start-DscConfiguration -Path $MofPath -Force:$Force -Wait -Verbose:$false -ErrorAction Stop | Out-Null
    $test = Test-DscConfiguration -ErrorAction Stop
    Write-Output (ConvertTo-Json -Compress -InputObject @{
        Status = if ($test) { 'InDesiredState' } else { 'OutOfDesiredState' }
        MofPath = $MofPath
    })
    if (-not $test) { exit 2 }
} catch {
    [Console]::Error.WriteLine("apply: $($_.Exception.Message)")
    Write-Output '{"Status":"Failed"}'
    exit 1
}
