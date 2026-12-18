# Native Rust UI with GPUI

[Backlog](README.md)

Replace the WebView and React frontend with a native Rust UI built on GPUI.

**First question:** Does the WebView miss the M7.2 budgets (launch, idle cost, 100,000-line log scrolling), and can the Go backend bridge to Rust without a rewrite or a new IPC layer? Measure with a spike under `spikes/gpui/` first.

**Known trade-offs**

- GPUI is Rust and the backend is Go, so the UI needs FFI or IPC, or the backend moves to Rust.
- The existing `frontend/`, its generated bindings, and its tests would be replaced.
- GPUI API stability, Windows support, accessibility, and IME handling need checking.
- Upside: GPU rendering and lower idle memory than a WebView.
