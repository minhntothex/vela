# Run from spikes/desktop in PowerShell 7 on the Windows runner.
param([switch]$SelfTest)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Read-Ready([string]$Line, [int]$RootId) {
    $lookup = '(found|missing|lookup failed)'
    if ($Line -cmatch "^PID $RootId · codex $lookup · claude $lookup · ready ([0-9]+) ms$") {
        [pscustomobject]@{ Codex = $Matches[1]; Claude = $Matches[2]; Ms = [int]$Matches[3] }
    }
}

function Measure-Tree($Snapshot, [int]$RootId) {
    $root = $Snapshot | Where-Object ProcessId -eq $RootId
    if (!$root -or $root.Name -ne 'VelaProbe.exe' -or !$root.WorkingSetSize) { return }

    # Traverse intermediate processes too. Ignore WebView2 instances outside this tree.
    $seen = [Collections.Generic.HashSet[int]]::new()
    $null = $seen.Add($RootId)
    do {
        $before = $seen.Count
        foreach ($item in $Snapshot) {
            if ($seen.Contains($item.ParentProcessId)) { $null = $seen.Add($item.ProcessId) }
        }
    } while ($seen.Count -gt $before)

    $helpers = @($Snapshot | Where-Object {
        $_.Name -eq 'msedgewebview2.exe' -and $seen.Contains($_.ProcessId)
    })
    $sizes = foreach ($helper in $helpers) {
        if (!$helper.WorkingSetSize) { return }
        [long]$helper.WorkingSetSize
    }
    if (!$helpers.Count) { return }
    [pscustomobject]@{
        Probe = [long]$root.WorkingSetSize
        Helpers = @($sizes)
        Total = [long]$root.WorkingSetSize + ($sizes | Measure-Object -Sum).Sum
    }
}

if ($SelfTest) {
    $line = 'PID 42 · codex lookup failed · claude missing · ready 123 ms'
    $ready = Read-Ready $line 42
    if ($ready.Ms -ne 123 -or $ready.Codex -ne 'lookup failed' -or $ready.Claude -ne 'missing' -or
        (Read-Ready $line 43) -or (Read-Ready "$line extra" 42)) { throw 'Report parsing failed' }
    $rows = @(
        @{ ProcessId=42; ParentProcessId=1; Name='VelaProbe.exe'; WorkingSetSize=100 }
        @{ ProcessId=44; ParentProcessId=43; Name='msedgewebview2.exe'; WorkingSetSize=20 }
        @{ ProcessId=43; ParentProcessId=42; Name='msedgewebview2.exe'; WorkingSetSize=30 }
        @{ ProcessId=45; ParentProcessId=1; Name='msedgewebview2.exe'; WorkingSetSize=99 }
    ) | ForEach-Object { [pscustomobject]$_ }
    $sample = Measure-Tree $rows 42
    if ($sample.Total -ne 150 -or $sample.Helpers.Count -ne 2 -or
        (Measure-Tree ($rows[0,3]) 42)) { throw 'Tree attribution failed' }
    return
}

function Report([string]$Line) {
    Add-Content -LiteralPath $env:GITHUB_STEP_SUMMARY -Value $Line -Encoding utf8
    Write-Host $Line
}

function Measure-Idle($Process) {
    Report ''
    Report '### Idle working sets after 10 s settling (KiB, shared pages may count twice)'
    Report '| Elapsed s | Probe | WebView2 descendants, each | Sum |'
    Report '|---:|---:|---|---:|'
    Start-Sleep -Seconds 10
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $totals = foreach ($target in 0,10,20,30,40,50,60) {
        $wait = $target * 1000 - $timer.ElapsedMilliseconds
        if ($wait -gt 0) { Start-Sleep -Milliseconds $wait }
        $elapsed = [math]::Round($timer.Elapsed.TotalSeconds, 2)
        $rows = Get-CimInstance Win32_Process -Property ProcessId,ParentProcessId,Name,WorkingSetSize -OperationTimeoutSec 5
        $sample = Measure-Tree $rows $Process.Id
        if ($Process.HasExited -or !$sample) {
            Report "| $elapsed | unavailable | unavailable | unavailable |"
            throw 'Incomplete process tree'
        }
        $helpers = ($sample.Helpers | ForEach-Object { [math]::Round($_ / 1KB) }) -join ', '
        Report "| $elapsed | $([math]::Round($sample.Probe / 1KB)) | $helpers | $([math]::Round($sample.Total / 1KB)) |"
        $sample.Total
    }
    Report "Median sum: $([math]::Round(($totals | Sort-Object)[3] / 1MB, 2)) MiB."
}

Report '## Windows runner launch via PowerShell (Explorer unverified)'
Report "Build $([Environment]::OSVersion.Version), $([Runtime.InteropServices.RuntimeInformation]::OSArchitecture), Go $(go env GOVERSION), revision $env:GITHUB_SHA."
Report 'First launch is not reboot-cold. Ready measures Go main to second-frame callback. CLI lookup uses runner PATH only.'
Report 'Unreported values are unavailable. WebView2 version and CPU are unmeasured.'
Report ''
Report '| Launch | Ready ms | Codex | Claude |'
Report '|---|---:|---|---|'

$warm = @()
foreach ($n in 0..5) {
    $label = if ($n) { "warm $n" } else { 'first' }
    $options = @{
        FilePath = 'out/VelaProbe.exe'
        PassThru = $true
        RedirectStandardOutput = "out/stdout-$n.tmp"
        RedirectStandardError = "out/stderr-$n.tmp"
    }
    if ($n -lt 5) { $options.ArgumentList = '--quick' }
    # Windows may reuse a PID from a previous quick launch.
    $prior = @(Get-ChildItem out -Filter 'launch-*.txt' -Name)
    $process = Start-Process @options
    try {
        $timer = [Diagnostics.Stopwatch]::StartNew()
        $ready = $null
        do {
            foreach ($file in Get-ChildItem out -Filter 'launch-*.txt') {
                if ($file.Name -in $prior) { continue }
                $ready = Read-Ready (Get-Content -LiteralPath $file.FullName -Raw -Encoding utf8) $process.Id
                if ($ready) { break }
            }
            if ($ready -or $process.HasExited) { break }
            Start-Sleep -Milliseconds 100
        } while ($timer.Elapsed.TotalSeconds -lt 30)
        if (!$ready) {
            Report "| $label | unavailable | unavailable | unavailable |"
            throw 'No matching ready report'
        }
        Report "| $label | $($ready.Ms) | $($ready.Codex) | $($ready.Claude) |"
        if ($n) { $warm += $ready.Ms }
        if ($n -lt 5) {
            if (!$process.WaitForExit(10000) -or $process.ExitCode -ne 0) { throw 'Quick exit failed' }
        } else {
            $sorted = $warm | Sort-Object
            Report ''
            Report "Warm median $($sorted[2]) ms, nearest-rank p95 $($sorted[4]) ms."
            Measure-Idle $process
        }
    } finally {
        if (!$process.HasExited) {
            $process.Kill($true)
            if (!$process.WaitForExit(5000)) { throw 'Cleanup failed' }
        }
        $process.Dispose()
    }
}
