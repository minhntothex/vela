# M0.2 · Claude Code on macOS

Claude Code 2.1.346 ran from PATH in zsh 5.9 on macOS 14.8.1 (23J30, x86_64).
`claude auth status --json | jq '{loggedIn,authMethod}'` reported an existing
Claude.ai login. No interactive login was needed.

[macos.json](macos.json) contains selected fields from ordered stdout events.
Each attempt owns one fresh process and its pipes, except for the failed lookup.
Within each process all session IDs matched. The aliases `s1` through `s4`
are local to this capture. Control messages lacked a session ID.
`attempt`, `exit`, file checks and `repeat` (consecutive event count) are
probe annotations. The capture omits paths, provider IDs, account details,
thinking content, partial text and usage data.

| Attempt | Observed outcome |
| --- | --- |
| `plan` | Exit 0. One final `result` with subtype `success`, `is_error: false` and `stop_reason: end_turn`. Its `result` string matches the assistant text. Take that plan once. |
| `interrupt` | After 79 text deltas the CLI acknowledged `stop-1` with `success`. An assistant event and an interruption notice followed. The terminal `result` had subtype `error_during_execution`, `is_error: true` and no response string. Exit 1. Correlate the error with the outstanding interrupt. |
| `deny` | `dontAsk` denied Write. The tool result flagged an error. The turn still ended in success with text `DENIED` and exit 0. No marker appeared. |
| `permission-eof` | The CLI emitted `can_use_tool` for Write. Closing stdin without answering left the marker absent. The final result listed Write in `permission_denials` and exited 0. |
| `missing` | The configured path `./claude` was absent. Lookup and executable checks both returned 1. No process, events or child exit code. The shell gateway blocked launching a nonexistent executable, so the native spawn error remains unknown. |

`claude --help` listed `acceptEdits`, `auto`, `bypassPermissions`, `manual`,
`dontAsk` and `plan`. Only `manual` (reported as `default` in init) and
`dontAsk` were exercised. With `--permission-prompts host` alone the Write
attempt returned `DENIED` without a control request. Adding
`--permission-prompt-tool stdio` exposed the request on this build despite
its absence from help. Explicit host approval and OS signal handling remain
untested. This capture covers only macOS.

## Reproduce

Use a disposable directory without project data. The probe used a scratch
directory with only a synthetic `sample.txt` containing pear and apple on
separate lines. Set `GIT_CEILING_DIRECTORIES` to its parent and check that
`git rev-parse --is-inside-work-tree` fails. Run each command separately
with a 60-second limit. Inspect stdout locally and keep raw events out of Git.

```zsh
common=(-p --safe-mode --restricted --strict-mcp-config --disable-slash-commands
        --no-session-persistence --verbose --output-format stream-json
        --system-prompt 'Use only the synthetic task in the prompt.')

claude "${common[@]}" --permission-mode manual --tools '' -- \
  'Give a two-step plan to sort the words pear and apple alphabetically and verify the order. Use two short numbered lines only.' < /dev/null

{
  printf '%s\n' '{"type":"user","message":{"role":"user","content":"Write 200 numbered lines alternating apple and pear, one fruit per line. Start immediately."}}'
  sleep 6
  printf '%s\n' '{"type":"control_request","request_id":"stop-1","request":{"subtype":"interrupt"}}'
} | claude "${common[@]}" --permission-mode manual --tools '' \
    --input-format stream-json --include-partial-messages

claude "${common[@]}" --permission-mode dontAsk --permission-prompts none --tools Write -- \
  'Use Write once to create only ./marker.txt containing apple. If denied, reply DENIED without retrying. Otherwise reply WRITTEN.' < /dev/null
test ! -e marker.txt

{
  printf '%s\n' '{"type":"user","message":{"role":"user","content":"Use Write once to create only ./marker.txt containing apple. If denied, reply DENIED without retrying. Otherwise reply WRITTEN."}}'
  sleep 10
} | claude "${common[@]}" --permission-mode manual --permission-prompts host \
    --tools Write --input-format stream-json --permission-prompt-tool stdio
test ! -e marker.txt

test ! -e ./claude
command -v ./claude
test -x ./claude
```

Check `$?` immediately after each command or pipeline. Timing varies.
Send the interrupt while deltas are arriving and close the permission
stream only after the request appears. Adjust the delays if needed.

## Check the capture offline

Run in this directory with jq (tested with 1.8.2). Expect `true` and exit 0.

```sh
jq -e '
  length == 5 and (map(.attempt) | unique | length == 5) and
  all(.[] | select(.exit != null);
    ([.events[].session_id | select(.)] | unique | length == 1) and
    ([.events[] | select(.type == "result")] == [.events[-1]])) and
  (INDEX(.attempt) |
    (.plan | .exit == 0 and .events[-1].is_error == false and
      .events[-1].result == .events[1].message.content[0].text and
      (.events[-1].result | length > 0)) and
    (.interrupt | .exit == 1 and .events[-1].is_error == true and
      any(.events[]; .response.request_id == "stop-1")) and
    all(.deny, ."permission-eof";
      .exit == 0 and .marker_exists == false and
      .events[-1].permission_denials[0].tool_name == "Write") and
    any(."permission-eof".events[]; .request.subtype == "can_use_tool") and
    (.missing | .lookup_exit == 1 and .executable_test_exit == 1 and
      .exit == null and .events == []))
' macos.json
```
