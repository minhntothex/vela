# M2.6 · Provider integration on macOS

Native smoke passed on macOS 14.8.1 x86_64 with Go 1.27.2. Each adapter
ran once using an existing login in a separate empty temporary workspace.
The prompt asked for exactly `VELA_OK` with no tools or file access. Claude
disabled built-in tools. Codex used an ephemeral, read-only App Server
thread and declined supported approval requests. Both attempts produced
the exact expected response and one terminal event for the expected key.
Both workspaces remained empty. The live and offline harnesses dispatch
through `executor.RunAdapter`, which publishes one matching terminal after
the adapter returns successfully.

| Provider | Version | Transport | Capability limits |
| --- | --- | --- | --- |
| Claude Code | 2.1.346 | Stream JSON over stdio | Host approval and questions are unverified. The adapter closes input on permission requests. |
| Codex | 0.177.3 | App Server stdio | Interactive approval is unavailable and questions are unverified. Login was confirmed separately because adapter detection leaves authentication unknown. |

Interrupt support for these versions comes from M0. The smoke only exercises
successful turns. Offline child processes cover protocol acknowledgement and
interruption, ack without completion, failure, oversized stdout, stderr
flooding and timeout with a grandchild. Both transports report a capped
stderr byte count while discarding all stderr text. The tests check that
the owned fixture processes disappear. macOS process groups cover descendants that stay
in the group. Windows and descendants that create separate groups remain outside
this evidence. The adapter can report unconfirmed cleanup through
`executor.ErrCleanup`. A caller must retain workspace ownership in that case.

Offline checks run with the internal package suite. To repeat the live
smoke, use the existing authenticated installations from PATH.

```sh
VELA_LIVE_PROVIDERS=1 CGO_ENABLED=0 go test -mod=readonly -count=1 -timeout=2m -v \
  -run '^TestLiveProviders$' ./internal/adapters
```
