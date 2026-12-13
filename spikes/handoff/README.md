# M0.5 · Claude Code to Codex on macOS

[Selected live events](macos.json) cover four producer cases and one separate
consumer interruption on 13 December 2026. Windows is pending. Each case ran
in its own new scratch directory outside the repository. The existing Claude.ai
and ChatGPT logins worked. Session, thread and turn IDs are local aliases.
The trace omits account details, paths, usage, thinking, partial text and
unrelated events. Dispatch counts and file checks are probe observations.

[Windows instructions](windows.md) separate the offline replay from the
pending live provider trials.

## Live results

| Case | Producer observation | Codex turns sent |
|---|---|---:|
| Plan | One successful final result matched the assistant text. Exit 0. | 1 |
| Interrupt | 79 text deltas before acknowledgement of `stop-1`. Assistant output and an interruption notice followed. One error result, exit 1. | 0 |
| Unavailable | Missing `./claude`. Lookup and executable checks returned 1. No child or exit code. | 0 |
| Required write | Write denied under `dontAsk`. One successful result said `DENIED`, exit 0. No marker or symlink. | 0 |

The producer result and the plan prefix in the outgoing text each contained
230 UTF-8 bytes. Both SHA-256 values were
`3a20ff8b188be2d01d16f70560fe0a2d59f96c4fbdc12bd706deaa2c161437f5`.
The plan included a line feed, ≤ and ×. The JSON fixture preserves the
decoded strings without trimming or adding a newline.

Request 3 returned turn U1 in progress. On thread T1 the only completed
final answer for U1 preceded its successful terminal notification. Independent
sorting of the original input with `LC_ALL=C sort | uniq -c` gave one apple,
two pears and one plum. The answer contained exactly those four words in
ascending order, reported the same counts and confirmed adjacent order.
The separate T2/U2 interrupt received reply 4 and terminal status
`interrupted` with no final answer. Both stdio capture pipelines exited 0
after EOF. The individual server exit codes were unavailable.

## Repeat live

Use [M0.2's common Claude flags and stream formats](../claude/README.md)
and [M0.3's stdio messages](../codex/README.md). Use fresh synthetic
directories, existing authentication and a 60 s limit per producer and
120 s per server. Run once per case. Keep raw JSON local.

1. Start a dispatch counter at zero for each producer. Bind one stdout
   stream to its attempt and check that session IDs agree. Use the M0.2
   manual no-tools plan command with this prompt.

   > Give a two-step plan to sort pear, plum, apple, pear alphabetically ascending, then verify adjacent order and preservation of all four words including duplicates. Use two short numbered lines only.

2. In separate directories repeat the M0.2 interrupt (500 lines instead
   of 200, send `stop-1` after six seconds), missing executable checks and
   denied Write command. Require `marker.txt` for the write case. Check
   `test ! -e marker.txt && test ! -L marker.txt` after exit.
3. Stop before Codex on unavailable producer, cancellation, nonzero exit,
   missing or ambiguous final result, error result, empty text or missing
   required file. The probe applied these decisions in the session before
   issuing requests. Only the plan case passed. This tests the handoff
   procedure, not a production scheduler.
4. Decode the sole final `result.result` string. Append two LF characters
   and the instruction below. Check the outgoing plan prefix against the
   original bytes before dispatch. Use the original byte length if a new
   plan contains blank lines.

   > Follow the preceding plan for input pear, plum, apple, pear. Use no tools. Reply with only a compact JSON object with keys words (array of sorted strings), ordered (boolean), counts (object mapping each word to count) and total (integer).

5. Start an ephemeral read-only thread with on-request approval. Put the
   verified text into the single text input of `turn/start` and count that
   send once. Match the response by request ID and subsequent events by
   thread and turn. Verify the final answer independently. In a separate
   directory start another thread with “Without tools, write the numbers 1 through 1000 in order, one per line.”
   and interrupt the returned turn using request 4. Close stdin after
   terminal events. No failure case sends a follow-up turn.

## Offline replay

Run from `spikes/handoff`. The checker validates selected fields, including
the sorted array, counts, result correlation and dispatch counts. Both hash
commands must print the digest above. The blank-line separator is unique
in this captured plan. These checks make no provider calls.

```sh
jq -e -f check.jq macos.json
jq -j '.success.producer.result' macos.json | shasum -a 256
jq -j '.success.request.text | split("\n\n")[0]' macos.json | shasum -a 256
```

The interrupt trace uses `responseTo` for the ID returned by the server.
The checker requires the start, interrupt request, matching reply and
interrupted completion in that order. It checks that both SHA-256 strings
have 64 hex digits and match. The separate commands above recompute them.

Run the offline regression cases below. Expect `true` only if both controls
(the capture and matching numeric IDs of zero) pass and all 19 independent
mutations fail, including replacement of the plan's LF with CRLF.

```sh
jq -f mutations.jq macos.json | jq -f check.jq | \
  jq -se 'length == 21 and .[:2] == [true,true] and all(.[2:][]; . == false)'
```

Use Claude Code stream JSON for the single final result and correlated
interrupt, and Codex App Server stdio for turn IDs and explicit terminal
status. Require the declared artifacts even after a successful exit.
Prompt responses and delta counts can vary. Native Windows, recovery after
transport loss and cleanup of descendants remain unverified.
