# M0.1 · Wails desktop probe

Run commands from `spikes/desktop` with Go 1.26 or later. This module has one
window, one inline HTML page and no provider sessions. It uses Wails' asset
handler. No frontend tooling or Wails CLI is required.

The window shows its PID and the result of Go's `exec.LookPath` for each CLI.
The probe never runs either CLI or prints paths. A missing executable may
still be installed outside the desktop search path.

Startup runs from entry to Go `main` until the page calls `/ready` on its
second animation frame. This gives the CLI results a chance to paint. It
includes lookup and WebView startup, excludes OS launch and Go initialization,
and cannot confirm the exact moment pixels appeared.

## macOS

Use a logged-in graphical session with Xcode command line tools.

```sh
go test -ldflags='-extldflags=-mmacosx-version-min=14.0' ./...
go vet ./...
mkdir -p "out/Vela Probe.app/Contents/MacOS"
cp Info.plist "out/Vela Probe.app/Contents/"
go build -tags production -trimpath -ldflags='-s -w -extldflags=-mmacosx-version-min=14.0' \
  -o "out/Vela Probe.app/Contents/MacOS/VelaProbe" .
```

Double-click the app in Finder or ask Finder to open it as below. Each
launch writes a single `out/launch-*.txt` with the same PID, discovery
results and elapsed time shown in the window. Keep the output folder writable.

```sh
open -a Finder "$PWD/out/Vela Probe.app"
ps -ax -c -o pid=,etime=,rss=,%cpu=,comm= | rg --no-ignore 'VelaProbe|WebKit'
```

Take a process snapshot before launch and again after quitting to exclude
unrelated WebKit processes. For a separate shell environment comparison,
`open -n -W "out/Vela Probe.app" --args --quick` quits one second after
the first report. Keep this result separate from Finder samples.

## Windows

Use a logged-in Windows desktop with the WebView2 runtime. In PowerShell run

```powershell
go test ./...
go vet ./...
New-Item -ItemType Directory -Force out
go build -tags production -trimpath -ldflags='-s -w -H windowsgui' -o out/VelaProbe.exe .
```

1. Open `out` in Explorer and double-click `VelaProbe.exe`. Record the PID,
   startup time and both lookup results. Quit between launches.
2. For the idle run, use Process Explorer's process tree to identify the
   displayed PID and its WebView2 descendants. Record Working Set (KiB)
   and CPU separately for the probe and each helper at the intervals below.
3. Compare discovery with `codex --version` and `claude --version` in a
   terminal. Record only versions or failures. Include OS build, architecture,
   WebView2 version, Go version and revision with the measurements.

## Sampling

Separate the first launch of the build from five warm launches. A first
launch after compilation can still benefit from cached files. Use a reboot
before measuring a cold start. Report the warm median and nearest-rank p95.
During one run, let the window settle for ten seconds after readiness and
leave it untouched. Sample every ten seconds for one minute, including both
endpoints. Keep helper processes separate and exclude unrelated applications.

## Native evidence · 2026-12-12

macOS 14.8.1 (23J30), Intel x86-64, SDK 15.2, Go 1.27.2, Wails v3.1.0.
The build used the M0.1 sources on base `ac697c7` with the flags above.
The local gateway restricted hardware details and the system WebKit version.
The 14.0 linker target aligns the objects in this build. Older OS support
remains untested.

### Startup and CLI discovery

| Launch method | Elapsed (ms), in run order | Codex | Claude Code |
|---|---|---|---|
| Finder, first run of this build | 3420 | missing | missing |
| Finder, five warm runs | 774, 781, 760, 787, 721 | missing in all | missing in all |
| Terminal via `open -n -W`, one control | 697 | found | found |

Warm median was **774 ms** and p95 was **787 ms** (the maximum of five).
The first run exceeded the proposed 1.5 s budget even with the shorter
in-process timer. Earlier development builds had already run in this
session. No reboot-cold or click-to-screen timing was captured. The extra
delay could be WebKit initialization. Trace native window creation and
WebKit navigation separately after reboot before assigning a cause.

Terminal version checks returned `codex-cli 0.177.3` and `2.1.346 (Claude Code)`.
Finder's search path missed both installed tools. Support explicit executable
paths and check discovery from the desktop when testing packaging.

### Idle memory

| Process age (s) | Probe (KiB) | WebContent (KiB) | Networking (KiB) | GPU (KiB) | Sum (MiB) |
|---:|---:|---:|---:|---:|---:|
| 14 | 53836 | 26756 | 9216 | 16580 | 103.89 |
| 24 | 53808 | 26640 | 9192 | 16508 | 103.66 |
| 34 | 53824 | 26640 | 9192 | 16516 | 103.68 |
| 44 | 53824 | 26620 | 9192 | 16516 | 103.66 |
| 54 | 53816 | 26616 | 9192 | 16516 | 103.65 |
| 64 | 53816 | 26616 | 9192 | 16516 | 103.65 |
| 74 | 53824 | 26616 | 9192 | 16516 | 103.66 |

Median summed RSS was 103.66 MiB. All four processes showed 0.0% CPU at
the precision of `ps` in each sample. The three helpers appeared at launch
and disappeared at quit. One pre-existing network process remained throughout
and was excluded. Summed RSS can count shared pages more than once.

### Windows gap

No native Windows desktop was available to this session. Startup, idle
memory, WebView2 behavior and CLI discovery remain unverified. The following
cross-build on macOS succeeded and produced a PE32+ x86-64 GUI executable.
Use the Windows procedure above to collect native evidence.

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -tags production \
  -ldflags='-s -w -H windowsgui' -o out/VelaProbe.exe .
```
