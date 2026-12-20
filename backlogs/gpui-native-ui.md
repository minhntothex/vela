# Native Rust UI with GPUI

[Backlog](README.md)

Replace the WebView and React frontend with a native Rust UI built on GPUI. Planned for v2.0.0 as the base of the [UI redesign](ui-redesign.md).

**First question:** How does the Rust UI reach the Go backend: FFI, a local IPC layer, or a backend rewrite? Build a spike under `spikes/gpui/` with one monitor screen and that bridge. Check accessibility and Vietnamese input, and compare launch, idle memory and 100,000-line log scrolling with the [budgets](../docs/testing.md).

**Known trade-offs**

- GPUI is Rust and the backend is Go, so the UI needs FFI or IPC, or the backend moves to Rust.
- The existing `frontend/`, its generated bindings, and its tests would be replaced.
- GPUI API stability, Windows support, accessibility, and IME handling need checking.
- Upside: GPU rendering and lower idle memory than a WebView.
