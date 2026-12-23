# Native Rust UI with GPUI

[Backlog](README.md)

Dropped by the user on 2026-12-23. The idea was to replace the WebView and React frontend with a native Rust UI built on GPUI, for GPU rendering and lower memory.

**Why it stopped**

- The current app already meets its [budgets](../docs/perf.md#budget-status-summary) for launch, memory and scrolling, so the gain would be small.
- The interface and its tests would be written again. Multi-line text with an input method, the VoiceOver caret, dialogs and notifications would need code of our own or a bridge.
- GPUI is before 1.0 and changes often, and a crash on Macs with a Touch Bar was still open.

**What the spike showed**

- A Go backend process can serve a separate UI process over standard input and output fast enough: a round trip took 0.13 ms at p95, and log events 2.8 ms at 200 a second.
- The GPUI window was never seen drawing. Every run happened with the screen locked, so rendering, accessibility and Vietnamese input were not checked.

The code is in two local branches that were not pushed, `gpui-spike` and `gpui-host`. Reopen only if the WebView misses a budget that cannot be fixed.
