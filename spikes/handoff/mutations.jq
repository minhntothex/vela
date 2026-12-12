# Two positive controls, then independent negative cases.
.,
((.success.request.id, .success.response.id, .partial.interrupt, .partial.ack.id,
  .consumerInterrupt.events[1].id, .consumerInterrupt.events[2].responseTo) = 0),

del(.success.request.id, .success.response.id),
del(.partial.interrupt, .partial.ack.id),
del(.success.producer.sha256, .success.request.planSha256),
(.consumerInterrupt.events |= [last]),

((.success.request.id, .success.response.id) = false),
((.partial.interrupt, .partial.ack.id) = "  "),
(.success.response.id = 99),
(.partial.ack.id = "other"),
((.success.producer.sha256, .success.request.planSha256) = "abcd"),
((.success.producer.sha256, .success.request.planSha256) = ("g" * 64)),
del(.consumerInterrupt.events[1].id, .consumerInterrupt.events[2].responseTo),
(.consumerInterrupt.events[2].responseTo = 99),
(.consumerInterrupt.events |= [.[0], .[2], .[1], .[3]]),
(.consumerInterrupt.events[1].turn = "other"),
(.consumerInterrupt.events[3].thread = "other"),
(.partial.dispatches = 1),
(.missing.dispatches = 1),
(.deny.dispatches = 1)
