param([switch]$AttributionOnly)

$phase = 'parser-test'
trap {
    $line = [int]$_.InvocationInfo.ScriptLineNumber
    Publish-Explorer "failed (phase=$phase, line=$line)"
    exit 1
}

function Publish-Explorer([string]$Result) {
    Write-Host "Explorer: $Result"
    if ($env:GITHUB_STEP_SUMMARY) {
        Add-Content -LiteralPath $env:GITHUB_STEP_SUMMARY -Value "Explorer: $Result" -Encoding utf8
    }
}

# Load the tested report parser without running the PowerShell launch series.
. "$PSScriptRoot/measure-windows.ps1" -SelfTest

function Test-Owner($Row) {
    $owner = Invoke-CimMethod -InputObject $Row -MethodName GetOwnerSid -OperationTimeoutSec 3
    return $owner.ReturnValue -eq 0 -and $owner.Sid -eq [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
}

function Get-AttributionFailure($Row, $ExplorerPid, $Session, $Image, $Started) {
    if ($Row.ParentProcessId -ne $ExplorerPid) { return 'probe parent differs from desktop Explorer' }
    if ($Row.SessionId -ne $Session) { return 'probe session mismatch' }
    if ($Row.ExecutablePath -ne $Image) { return 'probe image mismatch' }
    if ($Row.CreationDate -lt $Started) { return 'probe predates launch' }
}

$phase = 'attribution-test'
# Exercise attribution even on a runner with no desktop.
$stamp = Get-Date
$example = [pscustomobject]@{
    ParentProcessId = 20; SessionId = 2; ExecutablePath = 'probe'; CreationDate = $stamp
}
if ((Get-AttributionFailure $example 20 2 'probe' $stamp) -or
    (Get-AttributionFailure $example 21 2 'probe' $stamp) -ne 'probe parent differs from desktop Explorer' -or
    (Get-AttributionFailure $example 20 3 'probe' $stamp) -ne 'probe session mismatch' -or
    (Get-AttributionFailure $example 20 2 'other' $stamp) -ne 'probe image mismatch' -or
    (Get-AttributionFailure $example 20 2 'probe' ($stamp.AddSeconds(1))) -ne 'probe predates launch') {
    throw 'Explorer attribution self-test failed'
}

if ($AttributionOnly) { return }

$phase = 'session'
$session = [Diagnostics.Process]::GetCurrentProcess().SessionId
if (!$session -or ![Environment]::UserInteractive) {
    Publish-Explorer 'unavailable (no interactive runner session)'
    return
}

$phase = 'desktop-api'
# Query only the current session and its existing desktop shell.
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class DesktopState {
    [DllImport("user32.dll")] static extern IntPtr GetShellWindow();
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr window, out uint pid);
    [DllImport("wtsapi32.dll")] static extern bool WTSQuerySessionInformationW(
        IntPtr server, int session, int info, out IntPtr data, out int bytes);
    [DllImport("wtsapi32.dll")] static extern void WTSFreeMemory(IntPtr data);

    // Bind the VARIANT pointers and 32-bit HWND explicitly for FindWindowSW.
    [ComImport, Guid("9BA05972-F6A8-11CF-A442-00A0C90A8F39")]
    class ShellWindows {}

    [ComImport, Guid("85CB6900-4D95-11CF-960C-0080C7F4EE85")]
    [InterfaceType(ComInterfaceType.InterfaceIsIDispatch)]
    interface IShellWindows {
        [return: MarshalAs(UnmanagedType.IDispatch)]
        object FindWindowSW([In, MarshalAs(UnmanagedType.Struct)] ref object location,
            [In, MarshalAs(UnmanagedType.Struct)] ref object root, int windowClass,
            out int hwnd, int options);
    }

    public static object FindDesktop(out uint owner) {
        var windows = (IShellWindows)new ShellWindows();
        object location = 0, root = null; // CSIDL_DESKTOP and VT_EMPTY
        int hwnd;
        const int SWC_DESKTOP = 8, SWFO_NEEDDISPATCH = 1;
        var desktop = windows.FindWindowSW(ref location, ref root, SWC_DESKTOP, out hwnd, SWFO_NEEDDISPATCH);
        owner = 0;
        if (hwnd != 0) GetWindowThreadProcessId(new IntPtr(hwnd), out owner);
        return desktop;
    }

    public static bool Active(int session) {
        IntPtr data;
        int bytes;
        // WTSConnectState = 8, WTSActive = 0.
        if (!WTSQuerySessionInformationW(IntPtr.Zero, session, 8, out data, out bytes)) return false;
        try { return bytes >= 4 && Marshal.ReadInt32(data) == 0; }
        finally { WTSFreeMemory(data); }
    }

    public static uint ShellPid() {
        IntPtr window = GetShellWindow();
        uint pid;
        if (window == IntPtr.Zero || GetWindowThreadProcessId(window, out pid) == 0) return 0;
        return pid;
    }
}
'@

if (![DesktopState]::Active($session)) {
    Publish-Explorer 'unavailable (active session not confirmed)'
    return
}
$phase = 'shell-owner'
$explorerPid = [DesktopState]::ShellPid()
if (!$explorerPid) {
    Publish-Explorer 'unavailable (no desktop shell window)'
    return
}
$shell = Get-CimInstance Win32_Process -Filter "ProcessId=$explorerPid" -OperationTimeoutSec 3
if (!$shell) {
    Publish-Explorer 'unavailable (desktop shell process missing)'
    return
}
if ($shell.SessionId -ne $session) {
    Publish-Explorer 'unavailable (desktop shell session mismatch)'
    return
}
if ($shell.ExecutablePath -ne (Join-Path $env:WINDIR 'explorer.exe')) {
    Publish-Explorer 'unavailable (desktop shell image not confirmed)'
    return
}
if (!(Test-Owner $shell)) {
    Publish-Explorer 'unavailable (desktop shell owner not confirmed)'
    return
}

$phase = 'desktop-dispatch'
[uint32]$desktopOwner = 0
$desktop = [DesktopState]::FindDesktop([ref]$desktopOwner)
if ($null -eq $desktop) {
    Publish-Explorer 'unavailable (desktop dispatch missing)'
    return
}
if ($desktopOwner -ne $explorerPid) {
    Publish-Explorer 'unavailable (desktop window owner differs from Explorer)'
    return
}
$phase = 'desktop-application'
$document = $desktop.Document
if ($null -eq $document) {
    Publish-Explorer 'unavailable (desktop document missing)'
    return
}
$application = $document.Application
if ($null -eq $application) {
    Publish-Explorer 'unavailable (desktop application missing)'
    return
}

$phase = 'launch'
# A private per-attempt directory ties both the executable and report to this request.
$dir = [IO.Directory]::CreateTempSubdirectory('vela-explorer-').FullName # Removed with the hosted runner.
$image = Join-Path $dir 'VelaProbe.exe'
Copy-Item -LiteralPath "$PSScriptRoot/out/VelaProbe.exe" -Destination $image
$started = Get-Date
$timer = [Diagnostics.Stopwatch]::StartNew()
$application.ShellExecute($image, '--quick', $dir, 'open', 1)

$phase = 'probe-owner'
# ShellExecute gives no process handle. Never infer the parent from the launch API.
$child = $null
do {
    $rows = @(Get-CimInstance Win32_Process -Filter "Name='VelaProbe.exe'" -OperationTimeoutSec 3 |
        Where-Object ExecutablePath -eq $image)
    if ($rows.Count -gt 1) { throw 'Ambiguous probe identity' }
    if ($rows.Count) { $child = $rows[0]; break }
    Start-Sleep -Milliseconds 100
} while ($timer.Elapsed.TotalSeconds -lt 15)
if (!$child) {
    Publish-Explorer 'unavailable (no matching probe observed)'
    return
}
if ($child.SessionId -ne $session) {
    Publish-Explorer 'unavailable (probe session mismatch)'
    return
}
if ($child.CreationDate -lt $started) {
    Publish-Explorer 'unavailable (probe predates launch)'
    return
}
if (!(Test-Owner $child)) {
    Publish-Explorer 'unavailable (probe owner not confirmed)'
    return
}

$phase = 'probe-exit'
$probe = [Diagnostics.Process]::GetProcessById($child.ProcessId)
try {
    # Pin the handle and check identity again before considering cleanup.
    $null = $probe.Handle
    if ($probe.Path -ne $image -or $probe.SessionId -ne $session -or
        [math]::Abs(($probe.StartTime - $child.CreationDate).TotalMilliseconds) -gt 1) {
        throw 'Probe identity changed'
    }
    if (!$probe.WaitForExit(30000)) {
        $phase = 'cleanup'
        $probe.Kill($true)
        if (!$probe.WaitForExit(5000)) { throw 'Probe cleanup failed' }
        Publish-Explorer 'unavailable (probe timeout)'
        return
    }
    if ($probe.ExitCode -ne 0) { throw 'Probe failed' }
} finally {
    $probe.Dispose()
}

$phase = 'parent'
$current = Get-CimInstance Win32_Process -Filter "ProcessId=$explorerPid" -OperationTimeoutSec 3
$reason = Get-AttributionFailure $child $explorerPid $session $image $started
if ($reason) {
    Publish-Explorer "unavailable ($reason)"
    return
}
if (!$current) {
    Publish-Explorer 'unavailable (original Explorer exited)'
    return
}
if ($current.CreationDate -ne $shell.CreationDate) {
    Publish-Explorer 'unavailable (Explorer PID reused)'
    return
}
if ([DesktopState]::ShellPid() -ne $explorerPid) {
    Publish-Explorer 'unavailable (desktop shell changed)'
    return
}
if (![DesktopState]::Active($session)) {
    Publish-Explorer 'unavailable (session no longer active)'
    return
}
$phase = 'ready'
$files = @(Get-ChildItem -LiteralPath $dir -Filter 'launch-*.txt' -File)
if ($files.Count -ne 1) { throw 'Expected one ready report' }
$result = Read-Ready (Get-Content -LiteralPath $files[0].FullName -Raw -Encoding utf8) $child.ProcessId
if (!$result) { throw 'Ready PID mismatch or invalid report' }
Publish-Explorer "verified shell parent and ready PID, $($result.Ms) ms, codex $($result.Codex), claude $($result.Claude). Automated launch only."
