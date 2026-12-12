# Compare one sanitized capture with the M0.2 observations.
def one_turn:
  .events as $events |
  $events[0].session_id as $session |
  ($session | type == "string" and length > 0) and
  ($events[0].type == "system" and $events[0].subtype == "init") and
  all($events[];
    .session_id == $session or
    (.session_id == null and (.type == "control_request" or .type == "control_response"))) and
  ([$events[] | select(.type == "result")] == [$events[-1]]);

def completed:
  .exit == 0 and (.events[-1] |
    .subtype == "success" and .is_error == false and .stop_reason == "end_turn");

def plan:
  .events[-1].result as $text |
  completed and ($text | type == "string" and test("\\S")) and
  any(.events[] | select(.type == "assistant") | .message.content[];
      .type == "text" and .text == $text);

def interrupted:
  (.events | map(.type == "control_response" and .response.request_id == "stop-1" and
                 .response.subtype == "success") | index(true)) as $ack |
  .exit == 1 and $ack != null and
  (.events[-1] | .subtype == "error_during_execution" and .is_error == true and .result == null) and
  any(.events[:$ack][]; .type == "stream_event" and .event.delta.type == "text_delta") and
  any(.events[$ack+1:][]; .type == "assistant");

# Ignore unrelated stream events while preserving the permission exchange.
def permission_events:
  [.events[] |
    if .type == "assistant" then
      .message.content[] | select(.type == "tool_use") | "use:\(.name)"
    elif .type == "control_request" and .request.subtype == "can_use_tool" then
      "request:\(.request.tool_name)"
    elif .type == "user" then
      .message.content[] | select(.type == "tool_result" and .is_error == true) | "error"
    else empty end];

def denied($mode; $sequence):
  completed and .marker_exists == false and
  .events[0].permissionMode == $mode and permission_events == $sequence and
  any(.events[-1].permission_denials[]; .tool_name == "Write");

(map(.attempt) | sort) == ["deny","interrupt","missing","permission-eof","plan"] and
all(.[] | select(.attempt != "missing"); one_turn) and
(INDEX(.attempt) |
  (.plan | plan) and (.interrupt | interrupted) and
  (.deny | denied("dontAsk"; ["use:Write", "error"])) and
  (."permission-eof" | denied("default"; ["use:Write", "request:Write", "error"])) and
  (.missing | .lookup_exit == 1 and .executable_test_exit == 1 and .exit == null and .events == []))
