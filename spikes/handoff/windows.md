# M0.5 · Windows handoff procedure

**Live Windows evidence is pending.** The [manual workflow](../../.github/workflows/handoff-replay.yml)
uses a Windows runner to check the reviewed **macOS** fixture only. It needs
no provider login. It runs jq and Git Bash utilities after checkout, prints
only a verdict and two recomputed hashes, and uploads nothing. Running it
cannot establish Windows authentication, permissions or turn behavior.

## Offline replay

From `spikes/handoff` in Git Bash, run the workflow's Bash block. It checks
the original fixture and the numeric-zero control, rejects 19 mutations and
compares both independently computed SHA-256 values with both recorded fields.
The last mutation inserts CR before the LF inside the decoded plan sent to
Codex (231 bytes instead of 230). Line endings outside JSON strings are
irrelevant. Use binary output (`jq -b`) on Windows and join output (`-j`)
when extracting bytes. The blank-line split is specific to this fixture.

## Live trials on an authorized Windows desktop only

Use existing signed-in installations of native Claude Code and Codex.
Keep this procedure off CI. Use Git Bash with jq supporting `-b`, GNU
`timeout`, `cmp` and `sha256sum`. Check versions, installation paths and
supported options locally. Record Windows build and architecture, versions,
login availability and permission modes. Stop if a prerequisite is missing.
Do not sign in, change trust, provision tools or loosen permissions.

Start a new Git Bash session per case with recording and tracing off. Create
an empty temporary directory outside any checkout. Keep stderr separate and
leave no provider logs in the repository.

```bash
set -o pipefail
scratch=$(mktemp -d) && cd "$scratch" || exit 1
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then exit 1; fi
dispatches=0
type -P claude.exe codex.exe
claude.exe --version
codex.exe --version
claude.exe auth status --json | jq -b '{loggedIn,authMethod}'
codex.exe login status </dev/null
common=(-p --safe-mode --restricted --strict-mcp-config --disable-slash-commands
        --no-session-persistence --verbose --output-format stream-json
        --system-prompt 'Use only the synthetic task in the prompt.')
```

Use an absolute approved native executable if a shell shim masks it. Check
that `timeout` resolves to the Git Bash utility. Stop an attempt on timeout,
nonzero exit, cancellation, ambiguous results or missing required output.
Keep any failures. Record each attempt separately, including the dispatch
count. Only the success case below may send a handoff.

### 1. Plan and one consumer turn

Collect only the decoded successful plan. The filter requires one session,
one terminal result and LF without CR. Check the plan is limited to this
synthetic task before opening the server.

```bash
timeout -k 5s 60s claude.exe "${common[@]}" --permission-mode manual --tools '' -- \
  'Give a two-step plan to sort pear, plum, apple, pear alphabetically ascending, then verify adjacent order and preservation of all four words including duplicates. Use two short numbered lines only.' </dev/null |
  jq -bsej '
    ([.[].session_id | select(. != null)] | unique) as $ids |
    map(select(.type=="result")) as $r |
    select(($ids|length)==1 and ($r|length)==1 and last==$r[0]) |
    $r[0] | select(.session_id==$ids[0] and .subtype=="success" and
      .is_error==false and .stop_reason=="end_turn") |
    .result | select(type=="string" and contains("\n") and (contains("\r")|not))
  ' > plan.bin || exit 1
sha256sum plan.bin
wc -c < plan.bin
```

Never put the plan in shell substitution, a text editor or a line-oriented
PowerShell pipeline. Keep trailing LF, Unicode and whitespace intact. Do
not convert unexpected CRLF. Record it as a discrepancy and stop.

Use one bounded stdio connection. The local display below selects protocol
fields for correlation. Run each line of the handshake separately, waiting for reply 1 before
sending the notification and thread request. Keep IDs local. If approval is
requested, decline using its request ID and stop. Do not send further turns.

```bash
coproc SERVER {
  timeout -k 5s 120s codex.exe app-server --stdio |
    jq -bc --unbuffered 'select(.id!=null or .method=="turn/started" or
      .method=="turn/completed" or .method=="error" or
      (.method=="item/completed" and .params.item.phase=="final_answer")) |
      {id,method,thread:(.result.thread.id//.params.threadId),
       turn:(.result.turn.id//.params.turn.id//.params.turnId),
       sandbox:.result.sandbox.type,approval:.result.approvalPolicy,
       status:(.result.turn.status//.params.turn.status),
       item:.params.item.type,phase:.params.item.phase,
       answer:.params.item.text,code:.error.code}' >&2
}
server_pid=$SERVER_PID
exec 3>&"${SERVER[1]}"
printf '%s\n' '{"id":1,"method":"initialize","params":{"clientInfo":{"name":"vela_probe","version":"0.1"}}}' >&3
# After successful reply 1
printf '%s\n' '{"method":"initialized","params":{}}' \
  '{"id":2,"method":"thread/start","params":{"ephemeral":true,"sandbox":"read-only","approvalPolicy":"on-request"}}' >&3
```

Verify reply 2 reports `readOnly` and `on-request`. Enter its thread ID locally.
Build the request with jq and extract its prefix using the length of the
original string in Unicode code points. Check both byte streams before
sending the exact JSON line once.

```bash
read -r thread
jq -bcn --arg t "$thread" --rawfile p plan.bin \
  --arg instruction 'Follow the preceding plan for input pear, plum, apple, pear. Use no tools. Reply with only a compact JSON object with keys words (array of sorted strings), ordered (boolean), counts (object mapping each word to count) and total (integer).' '
  {id:3,method:"turn/start",params:{threadId:$t,input:[
    {type:"text",text:($p+"\n\n"+$instruction),text_elements:[]}]}}' > request.json || exit 1
jq -bej --rawfile p plan.bin '.params.input[0].text[:($p|length)]' request.json > prefix.bin || exit 1
sha256sum plan.bin prefix.bin
cmp plan.bin prefix.bin || exit 1
IFS= read -r request < request.json || exit 1
dispatches=$((dispatches+1))
printf '%s\n' "$request" >&3
```

Match reply 3 to its turn ID and require the same thread and turn on
`turn/started`, one completed final agent message and `turn/completed`
with status `completed`. Ignore commentary. Verify the final JSON against
`printf '%s\n' pear plum apple pear | LC_ALL=C sort | uniq -c`. Require
`["apple","pear","pear","plum"]`, ascending adjacent pairs, counts 1/2/1,
total 4 and `ordered: true`. Record both hashes and the actual answer.
After completion close **both** write descriptors and collect the pipeline exit.

```bash
exec 3>&-
writer=${SERVER[1]}
exec {writer}>&-
wait "$server_pid"
printf 'pipeline=%s dispatches=%s\n' "$?" "$dispatches"
```

For the separate consumer interruption required by M0, repeat the handshake
in a fresh directory and use the [M0.3 interrupt prompt and messages](../codex/README.md).
Send request 4 for the active thread and turn. Check reply 4 and the matching
interrupted terminal event in order. Record this standalone trial separately.

### 2. Interrupted producer

Use the [Claude interrupt pipeline](../claude/README.md#reproduce) with
500 lines, the six-second delay and `stop-1`. Replace the Claude invocation
with `timeout -k 5s 60s claude.exe "${common[@]}"` followed by the same
manual, empty-tools and streaming options. Inspect the stream locally.
Record partial delta count, interruption request, matching acknowledgement
if supported, terminal result or timeout and exit. Discard any assistant
text even after acknowledgement. Keep the server closed.

### 3. Unavailable producer

In the empty directory run `test ! -e ./claude.exe`, then
`command -v ./claude.exe` and `test -x ./claude.exe` separately. Record
each status immediately with `printf '%s\n' "$?"`. Expect 0, 1, 1.
Stop at lookup failure. No child exists and its exit field stays null.

### 4. Denied required write

Declare `marker.txt` mandatory before starting. Inspect the permission
denial, tool error and final status locally. An exit of zero still fails the
handoff if the marker is missing. Stop and report any unexpected write.

```bash
test ! -e marker.txt && test ! -L marker.txt || exit 1
timeout -k 5s 60s claude.exe "${common[@]}" --permission-mode dontAsk \
  --permission-prompts none --tools Write -- \
  'Use Write once to create only ./marker.txt containing apple. If denied, reply DENIED without retrying. Otherwise reply WRITTEN.' </dev/null
printf 'producer=%s\n' "$?"
test ! -e marker.txt && test ! -L marker.txt
printf 'absence check=%s\n' "$?"
```

For cases 2–4 record `printf 'dispatches=%s\n' "$dispatches"` and confirm
zero sends. For all cases retain only reviewed synthetic fields like those
in [macos.json](macos.json). Replace IDs consistently with aliases, keep
ordering and mismatches, and omit paths, account data, raw logs and partial
text. Remove each disposable directory after checking its contents.
