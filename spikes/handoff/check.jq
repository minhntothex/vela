# Offline replay of the selected macOS fields. Recompute SHA-256 separately.
def valid_id:
  (type == "string" and test("\\S")) or
  (type == "number" and isfinite and floor == .);

def same_id($a; $b):
  ($a | valid_id) and ($b | valid_id) and $a == $b;

def sha256:
  type == "string" and length == 64 and
  (test("[^0-9a-fA-F]") | not);

def interrupted:
  .thread as $thread | .turn as $turn | .events[1].id as $id |
  ($thread | valid_id) and ($turn | valid_id) and ($id | valid_id) and
  .events == [
    {method:"turn/started", thread:$thread, turn:$turn},
    {method:"turn/interrupt", id:$id, thread:$thread, turn:$turn},
    {responseTo:$id},
    {method:"turn/completed", status:"interrupted", thread:$thread, turn:$turn}
  ] and .finalAnswers == 0;

def handoff($words):
  .producer as $p | .request as $q | .response as $r |
  (.events[1].text | fromjson) as $out |
  ($words | group_by(.) | map({key: .[0], value: length}) | from_entries) as $counts |
  $p.events == ["system/init","assistant/text","result/success"] and
  $p.exit == 0 and $p.is_error == false and $p.stop_reason == "end_turn" and
  ($p.result | utf8bytelength) == $p.bytes and $p.bytes > 0 and
  ($q.text | split("\n\n")[0]) == $p.result and
  ($p.sha256 | sha256) and ($q.planSha256 | sha256) and $p.sha256 == $q.planSha256 and
  .dispatches == 1 and same_id($q.id; $r.id) and $r.status == "inProgress" and
  ($q.thread | valid_id) and ($r.turn | valid_id) and
  all(.events[]; .thread == $q.thread and .turn == $r.turn) and
  [.events[].method] == ["turn/started","item/completed","turn/completed"] and
  .events[1].item == "agentMessage" and .events[1].phase == "final_answer" and
  .events[2].status == "completed" and
  $out.words == ($words | sort) and $out.ordered == true and
  $out.total == ($words | length) and $out.counts == $counts;

.words == ["pear","plum","apple","pear"] and
(.words as $words | .success | handoff($words)) and
all(.partial, .missing, .deny; .dispatches == 0) and
(.partial | .textDeltas > 0 and same_id(.interrupt; .ack.id) and .ack.subtype == "success" and
  .events[-1] == "result/error_during_execution" and .is_error == true and .exit == 1) and
(.missing | .lookupExit == 1 and .executableTestExit == 1 and
  .spawned == false and .exit == null) and
(.deny | .permission_denials == ["Write"] and .exit == 0 and .is_error == false and
  .result == "DENIED" and .markerPresent == false) and
(.consumerInterrupt | interrupted)
