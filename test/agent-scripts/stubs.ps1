# stubs.ps1 - global functions that stand in for the DSC cmdlets.
#
# The objects carry the REAL property names of the DSC cmdlets, so a script that
# reads a property that does not exist fails here as it does on a node. Every stub
# emits a warning: with "powershell -File" the warning stream goes to stdout.
#
# Behaviour is chosen with environment variables:
#   DSC_STUB_DIR    directory that keeps the last run (last-run.txt) and the calls
#                   (calls.txt) between processes
#   DSC_STUB_START  ok (default) | throw
#   DSC_STUB_RUN    success (default) | failure | reboot | stale | none | throw
#   DSC_STUB_TEST   ok (default) | drift | throw
#   DSC_STUB_LCM    pull (default) | share | neutral | incomplete | throw
#   DSC_STUB_ERROR  text of the resource error (default "resource failed")
# ASCII only; works with Windows PowerShell 5.1 and PowerShell 7.

function global:Get-StubSetting([string]$name, [string]$default) {
    $v = [Environment]::GetEnvironmentVariable($name)
    if ([string]::IsNullOrEmpty($v)) { return $default }
    return $v
}

function global:Add-StubCall([string]$text) {
    $dir = Get-StubSetting 'DSC_STUB_DIR' ''
    if ($dir) { [IO.File]::AppendAllText((Join-Path $dir 'calls.txt'), "$text`n") }
}

function global:Get-StubError {
    # "accent" is a message that a French server produces; the accents are built
    # from code points because this file is ASCII.
    $text = Get-StubSetting 'DSC_STUB_ERROR' 'resource failed'
    if ($text -eq 'accent') {
        $text = 'acc' + [char]0xE8 + 's refus' + [char]0xE9 + ' "C:\temp" ' + [char]0x20AC
    }
    return $text
}

function global:New-StubResource([string]$name, [bool]$inState, [bool]$changed, [string]$err) {
    return [pscustomobject]@{
        ResourceId = "[File]$name"; ResourceName = 'File'; InstanceName = $name
        ModuleName = 'PSDesiredStateConfiguration'; ConfigurationName = 'App'
        InDesiredState = $inState; StateChanged = $changed
        RebootRequested = $false; Error = $err; SourceInfo = 'app.ps1::1::1::File'
    }
}

function global:Start-DscConfiguration {
    [CmdletBinding()]
    param([string]$Path, [switch]$Wait, [switch]$Force)
    Write-Warning 'stub: Start-DscConfiguration'
    Add-StubCall "Start-DscConfiguration Wait=$Wait Force=$Force"
    if (-not (Test-Path -LiteralPath $Path -PathType Container)) { throw "stub: -Path is not a directory: $Path" }
    if (@(Get-ChildItem -LiteralPath $Path -Filter '*.mof').Count -ne 1) { throw 'stub: want exactly one MOF' }
    $dir = Get-StubSetting 'DSC_STUB_DIR' ''
    if ($dir) {
        $line = (Get-Date).ToString('o') + '|' + (Get-StubSetting 'DSC_STUB_RUN' 'success')
        [IO.File]::WriteAllText((Join-Path $dir 'last-run.txt'), $line)
    }
    if ((Get-StubSetting 'DSC_STUB_START' 'ok') -eq 'throw') { throw (Get-StubError) }
}

function global:Get-DscConfigurationStatus {
    [CmdletBinding()]
    param([switch]$All)
    Write-Warning 'stub: Get-DscConfigurationStatus'
    $kind = Get-StubSetting 'DSC_STUB_RUN' 'success'
    $start = Get-Date
    $dir = Get-StubSetting 'DSC_STUB_DIR' ''
    if ($dir) {
        $file = Join-Path $dir 'last-run.txt'
        if (Test-Path -LiteralPath $file) {
            $parts = [IO.File]::ReadAllText($file).Split('|')
            $start = [DateTime]::Parse($parts[0], [Globalization.CultureInfo]::InvariantCulture, [Globalization.DateTimeStyles]::RoundtripKind)
            $kind = $parts[1]
        } elseif ($kind -ne 'throw') {
            return $null
        }
    }
    if ($kind -eq 'throw') { throw 'stub: the status cannot be read' }
    if ($kind -eq 'none') { return $null }
    if ($kind -eq 'stale') { $start = $start.AddHours(-1) }
    # A real StartDate has no sub-second part.
    $start = $start.AddTicks(-($start.Ticks % [TimeSpan]::TicksPerSecond))
    $status = 'Success'; $err = ''; $reboot = $false; $bad = $null
    $good = @((New-StubResource 'A' $true $true ''), (New-StubResource 'B' $true $false ''))
    if ($kind -eq 'failure') {
        $status = 'Failure'; $err = Get-StubError
        $good = @(New-StubResource 'A' $true $true '')
        $bad = @(New-StubResource 'B' $false $false $err)
    }
    if ($kind -eq 'reboot') { $reboot = $true }
    return [pscustomobject]@{
        Status = $status; StartDate = $start; DurationInSeconds = [uint32]3
        Error = $err; JobID = '{0F0F0F0F-1111-2222-3333-444444444444}'
        MetaData = 'Author: stub; Name: App; Version: 2.0.0;'
        Type = 'Initial'; Mode = 'Push'; NumberOfResources = [uint32]2
        RebootRequested = $reboot
        ResourcesInDesiredState = $good; ResourcesNotInDesiredState = $bad
    }
}

function global:Test-DscConfiguration {
    [CmdletBinding()]
    param([switch]$Detailed)
    Write-Warning 'stub: Test-DscConfiguration'
    Add-StubCall 'Test-DscConfiguration'
    $kind = Get-StubSetting 'DSC_STUB_TEST' 'ok'
    if ($kind -eq 'throw') { throw 'stub: the test cannot run' }
    $in = ($kind -ne 'drift')
    # Like the real cmdlet: a Boolean, unless -Detailed is given.
    if (-not $Detailed) { return $in }
    $good = @((New-StubResource 'A' $true $false ''), (New-StubResource 'B' $true $false ''))
    $bad = $null
    if (-not $in) {
        $good = @(New-StubResource 'A' $true $false '')
        $bad = @(New-StubResource 'B' $false $false '')
    }
    return [pscustomobject]@{
        InDesiredState = $in; ResourcesInDesiredState = $good
        ResourcesNotInDesiredState = $bad; ReturnValue = [uint32]0; PSComputerName = 'localhost'
    }
}
