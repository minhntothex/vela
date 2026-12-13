# M0.4 · Claude Code on Windows

**The native Windows missing executable probe passed.**
The remaining Claude Code trials require an authorized
Windows session with existing authentication. No Windows provider version
or behavior has been verified.

| Capability | [Observed on macOS](README.md) | Native Windows |
| --- | --- | --- |
| Launch and authentication | macOS 14.8.1 x86_64, zsh 5.9, Claude Code 2.1.346 on PATH, existing Claude.ai login | OS build, CLI version, discovery and login unknown |
| Permission modes | Help listed `manual`, `dontAsk`, `acceptEdits`, `auto`, `bypassPermissions`, `plan`. Init reported `default` for `manual`. | Modes and mapping unknown |
| Final response | One successful terminal result matched the assistant plan, exit 0 | Correlation, output and exit unknown |
| Interruption | Text deltas, acknowledgement, assistant event, terminal error, exit 1 | Stream control and exit unknown |
| Write permission | `dontAsk` and unanswered stdio request both denied Write despite exit 0. Only the stdio option exposed `can_use_tool`. | Denial and host prompting unknown |
| Missing executable | Shell lookup and executable checks returned 1. Go lookup and start both reported a missing file. | [Native Go probe](#missing-executable-without-authentication) returned error 2 at start. No child or exit state. |

Keep unverified capabilities disabled. Mark a feature unavailable for a
specific installation if its executable is missing or its required option is
rejected. A missing login blocks live tests. It leaves protocol support
unknown. Neither platform has evidence here for explicit approval or OS signals.

## Missing executable without authentication

Run the [manual Windows job](../../.github/workflows/claude-missing.yml)
or use the installed Go toolchain in PowerShell from `spikes/claude`.

```powershell
go test -count=1 -timeout=15s -v missing_test.go
```

The [standalone test](missing_test.go) checks that `claude.exe` is absent
in a fresh private test directory. It passes the absolute path to both
`exec.LookPath` and a separate `exec.Command`, so a CLI on PATH cannot
satisfy the lookup. No module, provider installation or account is needed.

- Lookup must return an empty path and an `*exec.Error` matching
  `fs.ErrNotExist`. A cached command error fails the test before start.
- `Start` must return a path error matching `fs.ErrNotExist`. On Windows
  require error 2 (file missing). Error 3 (path missing), access denied
  and other failures fail the check. Both `Process` and `ProcessState`
  must be nil. No child exit code exists.

Record the run URL, revision and sanitized test line after a native run.
Keep paths, environment values and raw errors out of the evidence.
The local macOS control (darwin/amd64, Go 1.27.2) reported `*exec.Error`
at lookup and `*fs.PathError` with errno 2 at start, with no child or exit
state. [Windows Server 2025 run 49069206530](https://github.com/minhntothex/vela/actions/runs/49069206530)
at `0c36934` passed with the same result. All authenticated cases remain pending.

```text
windows/amd64 go1.26.11 lookup=*exec.Error missing=true start=*fs.PathError missing=true errno=2 child=false exit_state=false
```

## Native procedure

1. Use an authorized Windows host with existing Claude Code authentication,
   Git Bash and jq. Use the Windows executable directly. WSL results cannot
   establish native Windows behavior. In Windows PowerShell, record the build
   and architecture with `Get-CimInstance Win32_OperatingSystem | Select-Object Version, BuildNumber, OSArchitecture`.
2. Open Git Bash in a fresh disposable directory outside any checkout. Create
   only `sample.txt` with `pear` and `apple` on separate lines. Check that Git
   finds no worktree and that the resolved executable belongs to the approved
   installation. Keep its path local.

   ```bash
   git rev-parse --is-inside-work-tree  # expect failure
   bash --version
   type -P claude.exe
   claude.exe --version
   claude.exe --help
   claude.exe auth status --json | jq '{loggedIn,authMethod}'
   ```

3. Record the shell and CLI versions, login status, advertised modes and
   relevant flag differences. Stop if authentication or isolation is missing.
   Do not change credentials, install software or relax permissions.
4. Run the [M0.2 commands](README.md#reproduce) in Git Bash. The array and
   pipelines work in Bash syntax. Replace each command name `claude` with
   `claude.exe` and each lookup path `./claude` with `./claude.exe`.
   Keep the prompts, argument boundaries and closed stdin for text mode.
   Inspect events locally with terminal logging off. Use
   `printf 'exit=%s\n' "$?"` immediately after each CLI pipeline and each
   lookup check, before testing the marker. Keep stderr separate. Stop a
   hung attempt at 60 seconds and record a timeout separately.
5. For `interrupt`, confirm a text delta preceded the `stop-1` acknowledgement.
   For `permission-eof`, first run without `--permission-prompt-tool stdio`
   as a control, then with it. Record the control separately. Leave the
   permission request unanswered until stdin closes. If the stream closed
   too early, adjust the delay and run a fresh attempt. Record a missing
   request as a difference. Check that `marker.txt` is absent
   before and after each Write attempt. Stop on an unexpected write.
   Record the missing-path checks separately from a process exit.

## Evidence and offline review

After a native run, record version differences and actual outcomes above.
Use [macos.json](macos.json) as the field guide for a new `windows.json`.
Keep one process per attempt. Preserve event order, terminal fields, denial
names, marker checks and the reviewed synthetic plan. Replace session IDs
consistently, retaining mismatches. Omit raw paths, credentials, identifiers,
thinking content, partial text and raw logs. Remove the disposable workspace.

Run from this directory. The second command requires an actual Windows capture.

```sh
jq -e -f check.jq macos.json
jq -e -f check.jq windows.json
```

`true` and exit 0 indicate a match to the recorded macOS behavior. A different
result needs review. Preserve differences, including unsupported flags, missing
events and distinct exit codes. Never fill gaps with macOS values. The check
cannot establish the host OS or authenticate a capture.

- Expect one session and one terminal result per launch. Only the completed
  plan supplies downstream text. Check its two steps by hand.
- An interrupt acknowledgement leaves the attempt open. Discard partial text
  even when another assistant event follows.
- Both denied writes must block downstream work when the marker is required.
  Check for a Write denial, tool error and absent file despite exit 0.
- Missing-path checks produce no Claude events or child exit. The CLI remains
  unavailable at that path.

## Permission regression checks

In the macOS capture, `deny` starts in `dontAsk` mode. Write fails without
a request. `permission-eof` starts in `default` mode and emits a Write
`can_use_tool` request between the Write tool use and the tool error.
Keep any different Windows sequence in the native capture for review.

Run each pipeline separately from this directory. Each changes the macOS
capture in memory and should print `false` with exit 1.

```sh
# Wrong initial mode for permission-eof
jq '.[3].events[0].permissionMode = "dontAsk"' macos.json | jq -e -f check.jq

# Request after the tool error
jq '.[3].events |= (.[:2] + .[3:5] + [.[2]] + .[5:])' macos.json | jq -e -f check.jq

# Unexpected request in deny
jq '.[3].events[2] as $request | .[2].events |= (.[:2] + [$request] + .[2:])' macos.json | jq -e -f check.jq

# Request before Write
jq '.[3].events |= ([.[0], .[2], .[1]] + .[3:])' macos.json | jq -e -f check.jq
```
