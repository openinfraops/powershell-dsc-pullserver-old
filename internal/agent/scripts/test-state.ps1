# test-state.ps1 - run the consistency check and report whether the node is in
# the desired state as JSON on stdout. The agent calls this for the consistency
# cycle (WP7 / review F7). It never hard-codes the result; the answer comes from
# Test-DscConfiguration. Only one JSON object is written to stdout.
param(
    [switch]$Json
)

$ErrorActionPreference = 'Stop'

$result = [pscustomobject]@{
    InDesiredState = $false
    Errors         = @()
    StatusData     = @()
}

try {
    $test = Test-DscConfiguration -Detailed -ErrorAction Stop
    if ($null -ne $test) {
        $result.InDesiredState = [bool]$test.InDesiredState
        if ($test.ResourcesInDesiredState) { $result.StatusData += @($test.ResourcesInDesiredState) }
        if ($test.ResourcesNotInDesiredState) { $result.StatusData += @($test.ResourcesNotInDesiredState) }
    } else {
        $result.Errors += 'Test-DscConfiguration returned no result'
    }
} catch {
    [Console]::Error.WriteLine("test-state: $($_.Exception.Message)")
    $result.Errors += $_.Exception.Message
}

if ($Json) {
    Write-Output (ConvertTo-Json -Compress -InputObject $result)
} else {
    Write-Output ("test-state inDesiredState=" + $result.InDesiredState)
}
