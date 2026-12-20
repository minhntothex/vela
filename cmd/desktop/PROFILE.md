# M7.2 native WebView profile

Run from the repository root in a logged-in macOS session. Keep the
1200×800 window visible and unobstructed on a 60 Hz display. Leave the
controls alone. The profile drives them and quits automatically.

```sh
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend build
VELA_PERF=1 go test -mod=readonly -tags 'production,desktop_profile' \
  -trimpath -ldflags='-s -w -extldflags=-mmacosx-version-min=14.0' \
  -run '^TestNativeProfile$' -count=5 -timeout=16m -v ./cmd/desktop
```

Use `-count=1` for a single pass. The parent launches a fresh test process
per pass and requires an `M7.2 complete` JSON report within three minutes.
The child uses a temporary home, working directory, search path, SQLite
database and artifact store. It opens the embedded production frontend
through the desktop app and window constructors. It creates a synthetic
running attempt directly in storage. No command, agent, notification or
workflow runner is needed. Keep the profile and smoke tags separate.

Record the commit, machine, macOS version, display refresh rate, power mode
and each report alongside the [performance budgets](../../docs/perf.md).
Keep the first launch separate from repeats. Times are milliseconds.
Summaries give sample count, minimum, median, nearest-rank p95 and maximum.

* **launchMs** starts just before the parent launches the child and ends
  one animation frame after the connected footer and navigation are visible.
  Seeding follows this measurement. It includes test startup and log writer
  setup. The harness omits production recovery and notifications. Measure
  cold Finder launch and idle CPU and memory separately on the release app.
* **interactionMs** covers 20 sidebar and 10 inspector tab clicks through
  visible selection feedback plus one frame. Compare p95 with 100 ms.
  Synthetic clicks exclude hardware input delay and asynchronous page
  completion. This mix does not cover history filtering or step selection.
* **logMs** starts immediately before each Go log write and ends at the
  first animation callback that can hit-test the matching row. After loading
  99,800 rows through the production tail and Load older controls, the writer
  sends 200 timestamped lines about 50 ms apart through the event hub and
  Wails bridge. Both clocks use host epoch milliseconds. Discard runs with
  clock changes. Missing samples or a final row count other than 100,000
  fail the pass. Compare p95 with 150 ms.
* **frameMs** covers ten seconds of scripted scrolling from bottom to top
  and back with 100,000 entries loaded. Record mean **fps**, **over16_67**
  (intervals above 16.67 ms) and **pctWithin16_67** against the 60 FPS goal.
  Animation callbacks and DOM hit tests approximate display timing. They
  cannot confirm compositor presentation or physical trackpad latency.

Completion validates the workload. Report budget misses even on a passing test.
