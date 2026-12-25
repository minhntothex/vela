# M7.2 Release Performance Profile (macOS)

[Verification and budgets](testing.md) · [Implementation plan](plan.md) · [macOS desktop build](../cmd/desktop/README.md)

This document records the M7.2 performance baseline on macOS. Windows measurements are deferred under the active platform decision.

M7.2 measures only and makes no product-behavior changes. Measured bottlenecks are recorded below for M7.3.

## Environment and build metadata

| Field | Value |
|---|---|
| Date | 2026-12-20 |
| Platform | macOS only (Windows deferred) |
| Hardware | MacBookPro16,1 · Intel Core i9-9880H @ 2.30 GHz (8 physical cores / 16 logical threads) · 16 GiB RAM (`17,179,869,184` bytes) |
| Operating system | macOS 14.8.1 (Build `23J30`) · `darwin/amd64` (`x86_64`) |
| System WebKit | `19618` (`19618.3.11.11.5`) |
| Go / Node / pnpm | `go1.27.2 darwin/amd64` · `Node v22.21.1` · `pnpm 8.15.9` |
| Frontend toolchain | `Vite 8.4.2` · `Vitest 5.1.2` |
| Base build revision | `dd263a0e0fd672a573dd64b59e30303642c74e2f` (`dd263a0`) |
| Release build command | `pnpm --dir frontend build` followed by `go build -mod=readonly -tags production -trimpath -ldflags='-s -w -extldflags=-mmacosx-version-min=14.0' -o "$TMPDIR/Vela" ./cmd/desktop` |

## Budget status summary

Budgets come from [verification and budgets](testing.md#proposed-budgets). See the [native harness](../cmd/desktop/PROFILE.md) for the test protocol.

| Budget item | Target | Status | Evidence |
|---|---|---|---|
| Cold launch to first usable screen | ≤ 1.5 s | Met, one sample | 1.30 s from the Finder double-click to the connected screen after a restart. |
| Idle app memory including WebView | ≤ 150 MB | Estimate | Median summed RSS 125.34 MiB with three likely WebKit helpers. |
| Idle CPU after settling | < 1% of one core | Estimate | 0.0% at the sampling precision of ps. |
| Interaction to visible feedback | p95 ≤ 100 ms | Native fixture | All five per-pass p95 values were ≤ 37 ms for sidebar and tab selection. History search is tracked separately. |
| Log received to visible row | p95 ≤ 150 ms | Native fixture | Per-pass p95 44–46 ms for 200 samples per pass. |
| Log scrolling on a 60 Hz display | Aim for 60 FPS with 100,000 lines | Native fixture | 57.89–60.02 FPS with a worst single interval of 155 ms. |
| Searchable history | 10,000 runs with paginated reads | Measured headless | Keyset pages (first & 50 pages deep) p95 `2.481–2.541 ms`; project+status filter p95 `2.531 ms`; pending decisions p95 `35.505 ms`; rare substring query p95 `76.3 ms` after `53b9a7c` (was `184.757 ms`) |

## First native WebView pass

On 2026-12-20 the [isolated production-tagged harness](../cmd/desktop/PROFILE.md) at `a760b80` reported 1,020 ms from child launch to the connected frame. The 30 synthetic interactions had a p95 of 34 ms. For 200 streamed lines the p95 from log write to a visible row was 44 ms. Scrolling 100,000 lines averaged 60.02 FPS over 601 frame intervals with a median of 17 ms and p95 of 18 ms. One pass establishes a preliminary baseline only. The harness omits startup recovery and notifications. Cold Finder startup, real display presentation and idle process memory were not measured.

## Cold Finder launch

On 2026-12-20 a release bundle built from `ea6d221` (production tag, without `-s -w`) was opened from Finder about six minutes after a restart, on the same Intel Mac, with a load average near 2.4 and no earlier launch since boot. A 60 FPS screen recording showed the file selected at 6.25 s, a blank window at 7.33 s and the Workflows screen with `Desktop connected` at 7.55 s: **1.30 s**. The app data was empty. This is one sample, not the ten that the method below asks for, and the recording itself added some load.

## Repeated measurements

Five production-tagged passes at `0641572` used the same Intel Mac and the command in [PROFILE.md](../cmd/desktop/PROFILE.md). Each pass started a fresh process, clicked 30 controls, observed 200 streamed rows and scrolled for 10 seconds. The first interaction p95 had its fractional digits redacted by the log collector.

| Pass | Connected (ms) | Interaction p95 (ms) | Log p95 (ms) | Frame p95 / max (ms) | FPS |
|---|---:|---:|---:|---:|---:|
| 1 | 1239 | <35 | 45 | 18 / 29 | 59.95 |
| 2 | 1136 | 37 | 44 | 19 / 23 | 59.99 |
| 3 | 1000 | 35 | 46 | 19 / 32 | 59.70 |
| 4 | 1019 | 35 | 44 | 18 / 24 | 60.02 |
| 5 | 1107 | 35 | 44 | 19 / 155 | 57.89 |

The separate VelaE2E instance from the source tree of `f1a441a` was idle on execution history for seven samples spaced ten seconds apart. Summed RSS in KiB was 128336, 128336, 128348, 128348, 128348, 128444 and 128384. The WebContent, Networking and GPU helpers were attributed by matching launch times within one second, without verified process ownership. The profiling harness was active separately. Repeat with verified ownership and no concurrent profiling for release sign-off.

## Redesigned interface

These passes ran before the [Console look](design/ui-redesign/console.md) replaced the first redesign, which changed fonts, colors and page layouts. The [current look](#current-look) was measured after them.

On 2026-12-24 the v2.0.0 interface at `bf2d73b` completed four passes of the [native harness](../cmd/desktop/PROFILE.md) on the same Intel Mac, with a load average near 5 and the Mac in use. Each pass had the same work as above.

| Pass | Connected (ms) | Interaction p95 (ms) | Log p95 (ms) | Frame p95 / max (ms) | FPS |
|---|---:|---:|---:|---:|---:|
| 1 | 1038 | 34 | 43 | 18 / 128 | 58.62 |
| 2 | 975 | 36 | 43 | 18 / 106 | 59.19 |
| 3 | 1196 | 48 | 43 | 18 / 103 | 59.20 |
| 4 | 1285 | 36 | 43 | 18 / 93 | 59.30 |

Earlier passes found a fault: the log stopped following its tail when its area grew, for example after **Load older** went away. It is fixed in `bf2d73b`. Before the four passes, four others gave no result within their time limit. The cause is not confirmed; WebKit stops drawing a covered window, and the Mac was in use. For the four passes the harness had a temporary shorter limit and a fallback report of the window's state, which was never needed. Pass 1 also counted frames.

### Current look

On 2026-12-25 the v2.0.0 interface at `92f14a2` completed all five passes on the same Intel Mac with the Mac in use and a load average between 3.5 and 6.7. Each pass had the same work as above.

| Pass | Connected (ms) | Interaction p95 (ms) | Log p95 (ms) | Frame p95 / max (ms) | FPS |
|---|---:|---:|---:|---:|---:|
| 1 | 1148 | 39 | 44 | 22 / 136 | 56.30 |
| 2 | 1168 | 50 | 44 | 18 / 111 | 58.81 |
| 3 | 940 | 49 | 43 | 25 / 180 | 54.17 |
| 4 | 994 | 36 | 44 | 18 / 113 | 57.20 |
| 5 | 1306 | 39 | 44 | 18 / 113 | 59.30 |

Interaction and log latency meet their budgets. "Connected" is not a cold launch, which was not measured again. Scrolling stays under the 60 FPS goal, with lower values than the first redesign in most passes. Other programs were using the processor, so this does not show whether the look costs frames. The interface before the redesign gave no result to compare: both of its passes ended without a complete report. Three passes the evening before ran out of time because the screen was locked.

## Headless measurements

### 1. Release bundle and binary size

Collected after `pnpm --dir frontend build` and `go build -mod=readonly -tags production -trimpath -ldflags='-s -w -extldflags=-mmacosx-version-min=14.0' -o /tmp/vela-m72-release ./cmd/desktop` at revision `dd263a0`:

| Artifact | Raw size | Gzip size | Notes |
|---|---:|---:|---|
| `frontend/dist/index.html` | `387 B` (`0.38 kB`) | `0.26 kB` | Entry HTML |
| `frontend/dist/assets/index-D4jS5SSb.css` | `30,880 B` (`30.88 kB`) | `6.57 kB` | Combined application & monitor CSS |
| `frontend/dist/assets/index-BCgJmXsr.js` | `355,493 B` (`355.49 kB`) | `106.95 kB` | 79 modules, Vite production bundle |
| **Total `frontend/dist`** | **`386,760 B` (`377.70 KiB`)** | **`113.78 kB`** | Embedded into Go binary via `-tags production` |
| **Release binary (`Vela`, `darwin/amd64`)** | **`15,569,640 B` (`14.85 MiB`)** | — | Stripped (`-s -w -trimpath`), embeds `frontend/dist` and pure-Go SQLite |

### 2. Log received-to-publish latency (backend)

Reproduce:

```sh
VELA_PERF=1 go test -tags production -count=1 -v -run '^TestM72LogReceivedToPublishLatency$' ./internal/perf
```

Fixture: `artifacts.LogWriter` with 2 synthetic redaction secrets -> `events.Hub` with default production `HubConfig{}` (`FlushInterval: 25ms`, `MaxBatchItems: 64`, `MaxPendingLogs: 512`, `ChannelSize: 8`) -> `events.Subscription.C()`.

| Scenario | Fixture | Samples | Min | Median (p50) | p95 | Max | Extra |
|---|---|---:|---:|---:|---:|---:|---|
| Steady stream | 200 lines × 119 B, paced 10 ms apart (stdout/stderr mix) | 200 lines | `0.841 ms` | `14.385 ms` | `26.047 ms` | `26.409 ms` | `dropped=0` |
| Burst stream | 10,000 lines × ~118 B (~1.18 MB raw) back-to-back | 155 batches | `0.490 ms` | `0.621 ms` | `0.907 ms` | `25.984 ms` | `received=10000`, `dropped=0`, write `100.081 ms`, total `125.654 ms` (~`79,584 lines/s`) |

Notes:
- Steady-stream latency is bounded by the `25 ms` hub flush timer (`median ≈ 14.4 ms`, `p95 ≈ 26.0 ms`), leaving ~`124 ms` of headroom inside the `150 ms` end-to-end budget for Wails IPC emit + WebView render.
- Burst traffic triggers immediate `MaxBatchItems` (64) flushes (`p95 < 1 ms` per batch) with zero dropped chunks while a live consumer drains `sub.C()`.

### 3. Paginated history with 10,000 runs

Reproduce:

```sh
VELA_PERF=1 go test -tags production -count=1 -v -run '^TestM72PaginatedHistory10kRuns$' ./internal/perf
```

Fixture: 10,000 runs across 2 projects and 2 workflows (3-step pipeline with approval gate and 1-step audit; mix of completed, failed, cancelled, paused, and 20 active `awaiting_approval` runs with open gates), stored in SQLite (`8,863,744 B` / `8.45 MiB`, `wal_bytes=0`, seeded in `740.693 ms`), queried through `app.Executions.ListRuns` after 5 warmups.

| Query | Filter / scope | Samples | Min | Median (p50) | p95 | Max | Returned |
|---|---|---:|---:|---:|---:|---:|---|
| First page (unfiltered) | `Limit: 50` | 50 | `1.989 ms` | `2.077 ms` | `2.481 ms` | `2.579 ms` | 50 items |
| Deep keyset pagination | 50 sequential pages (`Limit: 50`, 2,500 runs deep via `NextCursor`) | 50 | `1.920 ms` | `2.040 ms` | `2.541 ms` | `3.320 ms` | 50 items/page, 2,500 unique runs |
| Project + status filter | `ProjectID: projA`, `Statuses: [failed]`, `Limit: 50` | 50 | `1.924 ms` | `2.034 ms` | `2.531 ms` | `2.753 ms` | 50 items |
| Broad substring query | `Query: "Deploy Pipeline"`, `Limit: 50` | 50 | `2.074 ms` | `2.307 ms` | `2.944 ms` | `3.017 ms` | 50 items |
| Pending decisions only | `PendingDecisionOnly: true`, `Limit: 50` | 50 | `28.861 ms` | `30.668 ms` | `35.505 ms` | `36.043 ms` | 20 items |
| **Rare substring query (exact ID)** | `Query: "run-05000"`, `Limit: 50` | 50 | `172.672 ms` | `178.002 ms` | **`184.757 ms`** | `196.288 ms` | 1 item |

### 4. Snapshot and log read latency with 100,000 lines

Reproduce:

```sh
VELA_PERF=1 go test -tags production -count=1 -v -run '^TestM72SnapshotAndLogRead100kLines$' ./internal/perf
```

Fixture: 3-step completed run with 3 persisted artifacts and 1 attempt log (`events.jsonl`) containing `100,000` lines (`19,777,426 B` / `18.86 MiB`, written via `artifacts.LogWriter` with 2 synthetic secrets in `636.107 ms`), queried through `app.Executions` after 5 warmups.

| Operation | Parameters | Samples | Min | Median (p50) | p95 | Max | Notes |
|---|---|---:|---:|---:|---:|---:|---|
| `GetRunSnapshot` | 3 steps, 3 artifacts | 50 | `0.743 ms` | `0.859 ms` | `1.156 ms` | `1.310 ms` | Independent of log file size |
| `ReadAttemptLogs` (initial tail) | `Cursor: -1`, `Limit: 200`, `MaxBytes: 256 KiB`, `Backward: true` | 50 | `0.638 ms` | `0.654 ms` | `1.045 ms` | `1.428 ms` | Matches `LiveMonitor` initial open |
| `ReadAttemptLogs` (load older) | 50 sequential backward pages (`Limit: 200`, `MaxBytes: 256 KiB`) | 50 | `0.649 ms` | `0.661 ms` | `1.179 ms` | `1.274 ms` | Flat latency walking upward |
| `ReadAttemptLogs` (forward catch-up) | Record-aligned midpoint (line 50,000), `Limit: 500`, `MaxBytes: 512 KiB` | 50 | `0.914 ms` | `1.094 ms` | `1.624 ms` | `1.936 ms` | Matches `LiveMonitor.catchUpLogs` |
| `ReadAttemptLogs` (search tail hit) | `Query: "needle-99500"`, `Backward: true`, `Limit: 200` | 50 | `27.228 ms` | `28.008 ms` | `30.212 ms` | `32.474 ms` | `matches=1`, `truncated=true` (scans full 4 MiB cap seeking up to 200 hits) |
| `ReadAttemptLogs` (search miss) | `Query: "nonexistent-needle-xyz"`, `Backward: true`, `Limit: 200` | 50 | `26.762 ms` | `27.879 ms` | `29.322 ms` | `30.193 ms` | `matches=0`, `truncated=true`, bounded by `4 MiB` scan cap |

### 5. Frontend virtualized log render cost in jsdom (not a frame time)

> [!WARNING]
> **Not a frame time:** Vitest + jsdom runs React reconciliation and simulated DOM updates in Node.js with **no CSS layout, style calculation, text rasterization, or GPU compositing**. These numbers measure JavaScript/React virtualization overhead only; real 60 Hz frame times must be measured in WKWebView (see [GUI runbook §4](#4-log-scrolling-and-end-to-end-streaming-with-100000-lines)).

Reproduce:

```sh
pnpm --dir frontend test
```

Test file: [LiveLog.perf.test.tsx](../frontend/src/features/monitor/LiveLog.perf.test.tsx) (`100,000` `LogEntry` items in memory; bounded virtual window rendered `18` `.em-line` DOM nodes at default 288 px viewport height + 6-row overscan).

| Operation (jsdom only) | Samples | Min | Median (p50) | p95 | Max | Notes |
|---|---:|---:|---:|---:|---:|---|
| Initial mount (`100,000` entries) | 15 | `12.020 ms` | `18.197 ms` | `95.452 ms` | `95.452 ms` | Max/p95 is sample 1 cold JIT/mount spike; steady mounts are ~12–18 ms; only 18 DOM rows rendered |
| Scroll-offset update (`fireEvent.scroll` across 0..max) | 60 | `6.461 ms` | `11.091 ms` | `19.680 ms` | `28.331 ms` | Includes jsdom event dispatch + React re-render of 18 rows |
| Live tail append (+20 entries on `100,000`, `follow=true`) | 30 | `4.946 ms` | `8.076 ms` | `13.333 ms` | `22.445 ms` | Array concat + React reconciliation |

## M7.3 results on macOS

On the same Intel Mac, using the changes based on `cfc3ed1`, the production history test in section 3 returned one match for `run-05000`. The median fell from 178.002 to 74.903 ms. Each measurement used 5 warmups and 50 samples.

| History operation | M7.2 p95 (ms) | M7.3 p95 (ms) |
|---|---:|---:|
| Rare substring | 184.757 | 80.569 |
| Broad substring | 2.944 | 3.436 |
| First page | 2.481 | 2.772 |
| Page 50 | 2.541 | 2.879 |
| Project and status | 2.531 | 2.909 |
| Pending decisions | 35.505 | 37.757 |

Text search scans the six searchable fields and computes the remaining summary fields only for returned rows in the same transaction. Go still handles Unicode lowercasing and literal substring matching. The rare scan remains linear. All six backend timings met the 100 ms budget at 10,000 runs. These measurements exclude IPC and rendering.

History, replay, run detail, checkpoints and cleanup previews now use read-only transactions. The pinned SQLite driver starts these with `BEGIN`, leaving `BEGIN IMMEDIATE` in place for writes, including cleanup confirmation and recovery. The store lock and five-second busy timeout are unchanged. No schema or journal conversion is needed for existing databases. The fixture reported zero WAL bytes. For file backups, close all instances cleanly first. A long read can still delay a writer's commit.

The M7.1 harness previously failed with `SQLITE_BUSY` under the race detector. On the revised code, 5 of 5 trials passed in 1.99–2.69 s each. Each trial committed 6 runs, 12 attempts and 36 events with zero reader errors and zero remaining descendants. The storage suite also verified reads during an uncommitted write, migration and reopen, stale cleanup rejection, history preservation and multi-instance exclusion.

```sh
GOPROXY=off go test -race -count=5 -v -run '^TestM71ConcurrencyHarness$' ./internal/app
GOPROXY=off go test -count=1 ./internal/storage
```

## M7.2 bottlenecks and proposed follow-up

Independent macOS Intel rerun on 2026-12-20 on the source tree of `d9a478d` used the production-tagged 10,000-run history test above. Across 50 samples per operation, first-page p95 was 3.324 ms, pending decisions p95 was 35.436 ms, and searching for one exact ID through the substring filter reached 212.745 ms p95 (179.035 ms median). The rare-match miss reproduced. These are backend timings only.

1. **History substring search on 10,000 runs exceeds 100 ms target (`p95 = 184.757 ms`)**:
   - **Observed**: Searching for a rare match (`Query: "run-05000"`) takes `178.002 ms` median / `184.757 ms` p95 in `app.Executions.ListRuns`, exceeding the `p95 ≤ 100 ms` interaction budget before adding Wails IPC or React render time.
   - **Likely bottleneck**: In [internal/storage/history_darwin.go](../internal/storage/history_darwin.go), when `queryLower != ""`, `ListRuns` omits `LIMIT` from the SQL query and executes ~10 correlated subqueries per row across all 10,000 `workflow_runs` rows while filtering in Go (`matchesRunQuery`).
   - **Follow-up for M7.3**: Push case-insensitive text filtering into SQL before running per-row summary subqueries (e.g., denormalized/indexed search columns or a two-phase candidate query + `LIMIT`) and add supporting indexes.
2. **Pending-decisions filter scans all runs (`p95 = 35.505 ms` at 10,000 runs)**:
   - **Observed**: `PendingDecisionOnly: true` takes `30.668 ms` median / `35.505 ms` p95 (within 100 ms at 10k runs, but scales linearly with history size).
   - **Likely bottleneck**: `workflow_runs.status` is unindexed, so filtering `EXISTS(...)` against `active_gates` / `permission_requests` scans the full `workflow_runs` table.
   - **Follow-up for M7.3**: Add an index on `workflow_runs(status)` or drive `PendingDecisionOnly` from the sparse pending `approvals` / `permission_requests` tables.
3. **Tail search hit scans the full 4 MiB cap (`p95 = 30.212 ms`)**:
   - **Observed**: Searching `needle-99500` (500 lines from the tail of an `18.86 MiB` file) still takes `28.008 ms` median because `ReadLogs` scans backward through the entire `defaultLogScanBytes` (`4 MiB`) window looking for up to `Limit: 200` matches.
   - **Follow-up for M7.3**: Acceptable under 100 ms for explicit queries, though debouncing the search input in `LiveMonitor` (if not already debounced) would avoid overlapping 30 ms scans on rapid typing.

---

## GUI measurement runbook for `velaC0`

Run all GUI measurements against the macOS release binary in a logged-in macOS graphical session with no other heavy background workloads. Separate Vela + WebKit helper resource usage from any agent CLI processes.

### Common setup

Build the release binary and capture WebKit + hardware metadata:

```sh
pnpm --dir frontend build
go build -mod=readonly -tags production -trimpath \
  -ldflags='-s -w -extldflags=-mmacosx-version-min=14.0' \
  -o "$TMPDIR/Vela" ./cmd/desktop

sw_vers
sysctl -n hw.model machdep.cpu.brand_string hw.physicalcpu hw.logicalcpu hw.memsize
defaults read /System/Library/Frameworks/WebKit.framework/Versions/A/Resources/Info.plist CFBundleShortVersionString
defaults read /System/Library/Frameworks/WebKit.framework/Versions/A/Resources/Info.plist CFBundleVersion
git rev-parse HEAD
```

Use an isolated `HOME` (e.g., `PERF_HOME="$(mktemp -d)"`) so measurements do not touch personal data.

### 1. Cold launch to first usable screen

**Target**: `≤ 1.5 s` (distinguish cold vs warm starts; collect 10 launches; report median and p95).

1. **Warm starts (10 samples)**: launch `$TMPDIR/Vela` with `HOME="$PERF_HOME"` and wait until the main window renders `Desktop connected` (verify visually or via the `desktop_smoke` harness). Record `t_start` (`python3 -c 'import time; print(time.monotonic())'`) immediately before `open` / exec and `t_ready` when `Desktop connected` appears (or capture `performance.timing` / `performance.now()` inside Web Inspector right when `[role="status"].connected` mounts, plus the pre-exec host timestamp).
   Helper script for repeatable launch-to-window timing:
   ```sh
   # Run 10 warm launches; for cold starts, purge disk cache (`sudo purge` if available)
   # or copy the binary to a fresh path between runs and wait for WindowServer idle.
   for i in $(seq 1 10); do
     t0=$(python3 -c 'import time; print(f"{time.time():.6f}")')
     HOME="$PERF_HOME" "$TMPDIR/Vela" &
     pid=$!
     # Wait until WindowServer reports a visible Vela window (or confirm visually and record t1):
     python3 - "$pid" "$t0" <<'PY'
   import subprocess, sys, time
   pid, t0 = sys.argv[1], float(sys.argv[2])
   while True:
       out = subprocess.check_output(["osascript", "-e", 'tell application "System Events" to count (windows of (first process whose unix id is ' + pid + '))'], text=True).strip()
       if out.isdigit() and int(out) > 0:
           print(f"launch_to_window_ms={(time.time() - t0)*1000:.1f}")
           break
       time.sleep(0.01)
   PY
     # Read time-to-connected in Web Inspector Console:
     #   performance.getEntriesByType('navigation')[0].domInteractive
     # Then quit Vela cleanly before the next sample:
     kill -TERM "$pid" && wait "$pid" 2>/dev/null || true
     sleep 1
   done
   ```
2. Record **cold start** separately from **warm start** (first launch after `sudo purge` or reboot, vs subsequent launches), and report `min`, `median (p50)`, `p95`, and `max` across all samples.

### 2. Idle app memory including WebView and idle CPU

**Targets**: Idle memory `≤ 150 MB` (app + WebView combined, excluding agent CLIs); idle CPU `< 1%` of one core over a quiet 60-second window after settling.

1. Launch `HOME="$PERF_HOME" "$TMPDIR/Vela"` to the default `Workflows` screen (no active runs, no agent processes).
2. Let the app settle untouched for **30 seconds**.
3. Sample `Vela` and all child `com.apple.WebKit.*` processes once per second for **60 seconds** (`60` samples):
   ```sh
   VELA_PID=$(pgrep -n '^Vela$')
   echo "Sampling Vela PID=$VELA_PID and WebKit children for 60s..."
   python3 - "$VELA_PID" <<'PY'
   import subprocess, sys, time, statistics

   root = int(sys.argv[1])
   def tree_pids(root_pid):
       out = subprocess.check_output(["ps", "-axo", "pid=,ppid=,comm="], text=True)
       children = {}
       comms = {}
       for line in out.splitlines():
           parts = line.strip().split(None, 2)
           if len(parts) < 3:
               continue
           p, pp, c = int(parts[0]), int(parts[1]), parts[2]
           children.setdefault(pp, []).append(p)
           comms[p] = c
       seen, stack = [], [root_pid]
       while stack:
           cur = stack.pop()
           if cur in comms:
               seen.append(cur)
               stack.extend(children.get(cur, []))
       return seen

   rss_samples, cpu_samples = [], []
   for _ in range(60):
       pids = tree_pids(root)
       out = subprocess.check_output(["ps", "-o", "pid=,rss=,%cpu=,comm=", "-p", ",".join(map(str, pids))], text=True)
       total_kb = 0
       total_cpu = 0.0
       for line in out.splitlines():
           parts = line.strip().split(None, 3)
           if len(parts) < 4:
               continue
           total_kb += int(parts[1])
           total_cpu += float(parts[2])
       rss_samples.append(total_kb / 1024.0)
       cpu_samples.append(total_cpu)
       time.sleep(1.0)

   rss_s = sorted(rss_samples)
   cpu_s = sorted(cpu_samples)
   p95 = lambda arr: arr[max(0, min(len(arr)-1, int(len(arr)*0.95 + 0.999999) - 1))]
   print(f"RSS_MB  samples=60 min={rss_s[0]:.1f} median={statistics.median(rss_s):.1f} p95={p95(rss_s):.1f} max={rss_s[-1]:.1f}")
   print(f"CPU_PCT samples=60 min={cpu_s[0]:.2f} median={statistics.median(cpu_s):.2f} p95={p95(cpu_s):.2f} max={cpu_s[-1]:.2f}")
   PY
   ```
4. For macOS physical footprint (matches Activity Monitor's Memory column more closely than RSS), also run once at the start and end of the 60-second idle window:
   ```sh
   footprint -p "$VELA_PID" --children
   ```
   Record the total `phys_footprint` for `Vela` + `com.apple.WebKit.*` helpers.

### 3. Interaction to visible feedback

**Target**: `p95 ≤ 100 ms`.

1. Open Web Inspector in the running macOS release build (or run against a debug-inspector-enabled production build / Instruments Time Profiler) on a database containing a realistic workflow and run history.
2. Paste this double-`requestAnimationFrame` click-to-paint probe in Web Inspector Console (measures from `click` event dispatch to the browser frame after layout/paint):
   ```js
   (() => {
     const samples = [];
     window.__velaInteractionSamples = samples;
     window.addEventListener('click', (ev) => {
       const target = ev.target?.closest('button, [role="tab"], select')?.textContent?.trim()?.slice(0, 32) || ev.target?.tagName;
       const t0 = performance.now();
       requestAnimationFrame(() => requestAnimationFrame(() => {
         samples.push({ target, ms: Number((performance.now() - t0).toFixed(2)) });
       }));
     }, true);
     window.__velaInteractionStats = () => {
       const s = samples.map(x => x.ms).sort((a, b) => a - b);
       const n = s.length;
       const p95 = s[Math.min(n - 1, Math.ceil(0.95 * n) - 1)];
       const median = n % 2 ? s[(n - 1) / 2] : (s[n / 2 - 1] + s[n / 2]) / 2;
       console.table({ samples: n, min: s[0], median, p95, max: s[n - 1] });
     };
   })();
   ```
3. Exercise at least **30 interactions** across:
   - Sidebar navigation switches (`Workflows`, `Executions`, `Projects`, `Agents`, `Settings`)
   - Selecting different steps in `LiveMonitor`
   - Switching `Logs` / `Resolved inputs` / `Artifacts` tabs
   - Applying history filters on the `Executions` screen
4. Run `__velaInteractionStats()` and record `samples`, `min`, `median`, `p95`, and `max`.

### 4. Log scrolling and end-to-end streaming with 100,000 lines

**Targets**:
- Log scrolling on a 60 Hz display: aim for `60 FPS` (`≤ 16.67 ms` frame time) with `100,000` lines.
- Log received to visible row: `p95 ≤ 150 ms`.

#### A. 100,000-line scroll frame times

1. Run a workflow step that prints 100,000 lines to stdout (e.g., command step `/bin/sh -c 'awk "BEGIN{for(i=1;i<=100000;i++) printf \"line=%06d status=ok payload=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\\n\", i}"'`), open the completed attempt in `LiveMonitor`, and load or keep the 100,000-line log fixture active in the viewport (`~1085×750` or `1200×800` window).
2. In Web Inspector Console, start a 10-second `requestAnimationFrame` frame-time recorder:
   ```js
   (() => {
     const deltas = [];
     let last = performance.now();
     const end = last + 10000;
     function tick(now) {
       deltas.push(now - last);
       last = now;
       if (now < end) requestAnimationFrame(tick);
       else {
         const s = deltas.slice(1).sort((a, b) => a - b);
         const n = s.length;
         const p95 = s[Math.min(n - 1, Math.ceil(0.95 * n) - 1)];
         const median = n % 2 ? s[(n - 1) / 2] : (s[n / 2 - 1] + s[n / 2]) / 2;
         const over16 = s.filter(x => x > 16.67).length;
         console.table({
           frames: n,
           min_ms: Number(s[0].toFixed(2)),
           median_ms: Number(median.toFixed(2)),
           p95_ms: Number(p95.toFixed(2)),
           max_ms: Number(s[n - 1].toFixed(2)),
           over_16_67ms: over16,
           pct_at_60fps: Number((((n - over16) / n) * 100).toFixed(1)),
         });
       }
     }
     requestAnimationFrame(tick);
   })();
   ```
3. Immediately perform continuous trackpad/wheel scrolling and scrollbar dragging inside the log panel for the full 10 seconds. Record `frames`, `min`, `median`, `p95`, `max`, and `% ≤ 16.67 ms`. Optionally corroborate with Xcode Instruments **Core Animation** template attached to `Vela`.

#### B. End-to-end log received to visible row (GUI)

1. Run a command step that emits wall-clock millisecond timestamps at 10–20 lines/sec for 10 seconds:
   ```sh
   python3 -u -c 'import time; [print(f"T_EMIT={time.time()*1000:.3f} seq={i}") or time.sleep(0.05) for i in range(200)]'
   ```
2. Before starting the run, attach a `MutationObserver` on `.em-viewport` in Web Inspector Console that parses `T_EMIT=<epoch_ms>` on newly painted `.em-line` nodes and records `Date.now() - tEmit` inside `requestAnimationFrame`:
   ```js
   (() => {
     const latencies = [];
     const seen = new Set();
     const obs = new MutationObserver(() => {
       requestAnimationFrame(() => {
         const now = Date.now();
         for (const el of document.querySelectorAll('.em-line')) {
           const m = /T_EMIT=([0-9.]+) seq=(\d+)/.exec(el.textContent || '');
           if (m && !seen.has(m[2])) {
             seen.add(m[2]);
             latencies.push(now - Number(m[1]));
           }
         }
       });
     });
     obs.observe(document.body, { childList: true, subtree: true });
     window.__velaLogLatencyStats = () => {
       obs.disconnect();
       const s = [...latencies].sort((a, b) => a - b);
       const n = s.length;
       const p95 = s[Math.min(n - 1, Math.ceil(0.95 * n) - 1)];
       const median = n % 2 ? s[(n - 1) / 2] : (s[n / 2 - 1] + s[n / 2]) / 2;
       console.table({ samples: n, min_ms: s[0], median_ms: median, p95_ms: p95, max_ms: s[n - 1] });
     };
   })();
   ```
3. After the step completes, call `__velaLogLatencyStats()` and record `samples`, `min`, `median`, `p95`, and `max` against the `p95 ≤ 150 ms` target.
