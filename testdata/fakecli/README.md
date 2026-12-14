# Synthetic CLI fixtures

Build once from the repository root. Run the binary directly so the caller
owns the fixture process and no `go run` wrapper changes the process tree.
The JSON lines are synthetic and independent of any provider protocol.

```sh
CGO_ENABLED=0 go build -mod=readonly -o "$TMPDIR/vela-fakecli" ./testdata/fakecli
"$TMPDIR/vela-fakecli" success
"$TMPDIR/vela-fakecli" malformed
"$TMPDIR/vela-fakecli" stderr-flood 2>/dev/null
```

| Argument | Behavior |
| --- | --- |
| `success` | Writes an acknowledgement and one successful result to stdout. |
| `malformed` | Writes a truncated JSON result line and exits zero. |
| `stderr-flood` | Writes 1 MiB to stderr in 1,024 lines before the stdout result. Drain both streams concurrently. |
| `timeout` | Emits a ready line, then blocks without a result. |
| `grandchild` | Starts the same binary as a child and waits. That child ignores SIGTERM, emits its own ready line and keeps both output streams open. |

The first three modes exit zero. Invalid arguments exit 2. For the blocking
cases, start the fixture in its own process group. Wait for a JSON line with
`type` equal to `ready` and numeric `pid` and `ppid` fields. In `grandchild`,
`ppid` must match the launched process. Use the group you created for cleanup.
Both blocking cases have a one-minute failsafe that exits unsuccessfully.

Run the bounded macOS tests for those cases instead of leaving them running
in a terminal. Replace the subtest name to select any of the five modes.

```sh
CGO_ENABLED=0 go test -mod=readonly -count=1 -run TestFakeCLI/timeout ./internal/process
CGO_ENABLED=0 go test -mod=readonly -count=1 -run TestFakeCLI/grandchild ./internal/process
```
