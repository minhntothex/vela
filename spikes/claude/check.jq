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

def denied:
  completed and .marker_exists == false and
  any(.events[] | select(.type == "user") | .message.content[];
      .type == "tool_result" and .is_error == true) and
  any(.events[-1].permission_denials[]; .tool_name == "Write");

(map(.attempt) | sort) == ["deny","interrupt","missing","permission-eof","plan"] and
all(.[] | select(.attempt != "missing"); one_turn) and
(INDEX(.attempt) |
  (.plan | plan) and (.interrupt | interrupted) and
  (.deny | denied and .events[0].permissionMode == "dontAsk") and
  (."permission-eof" | denied and any(.events[];
    .type == "control_request" and .request.subtype == "can_use_tool" and .request.tool_name == "Write")) and
  (.missing | .lookup_exit == 1 and .executable_test_exit == 1 and .exit == null and .events == []))
