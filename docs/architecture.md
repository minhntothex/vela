# Architecture and source layout

[Documentation](README.md) · [Technical design](technical.md)

V1 is a local, single-user modular monolith. Wails hosts the Go application and React interface in one desktop app. The engine must run in tests without a WebView. A workflow runs while the desktop process is alive.

```mermaid
flowchart TD
    UI[React views] --> W[Wails bindings]
    W --> S[Application services]
    S --> E[Sequential workflow engine]
    E --> X[Executor]
    X --> A[Codex and Claude Code adapters]
    X --> P[OS process manager]
    P --> C[Local CLI processes]
    C --> P
    E --> R[Run repository]
    R --> DB[(SQLite)]
    E --> F[Artifact and log storage]
    F --> Disk[Application data directory]
    E --> B[Buffered events]
    B --> W
    W --> UI
```

## Boundaries

- **React** owns view state such as selected attempts, filters, and scroll position. It requests actions and renders persisted state plus incremental events.
- **Wails bindings** translate typed inputs and errors. Bindings expose application operations, never arbitrary process execution from the WebView.
- **Application services** resolve project and profile settings, verify trust, validate input, and coordinate run ownership. The engine receives a fixed run definition.
- **Engine** owns step order, transitions, retries, checkpoints, and approval gates. A step can start only after its prerequisites are satisfied.
- **Executor** owns one attempt at a time. Adapters translate provider protocols. The process manager owns child lifetime, streams, timeouts, and cancellation on each OS.
- **Storage** separates structured history in SQLite from large files on disk. The UI reads both through services. Only committed state can advance the schedule.

## Source tree

The Wails template determines generated bindings and build files.

```text
vela/
├── cmd/desktop/                 # Compose dependencies and start Wails
├── internal/
│   ├── desktop/                 # Bindings, notifications, native dialogs
│   ├── app/                     # Project, workflow, profile, and run operations
│   ├── workflow/                # Schema, validation, templates
│   ├── engine/                  # Scheduler, state transitions, approvals
│   ├── executor/                # Attempt lifecycle and output validation
│   ├── adapters/
│   │   ├── codex/
│   │   └── claude/
│   ├── process/                 # OS-specific launch and termination
│   ├── storage/                 # SQLite queries and migrations
│   ├── artifacts/               # Snapshot files, logs, hashes, retention
│   ├── events/                  # Ordering, batching, and replay
│   ├── redact/                  # Secret removal from stored text
│   ├── workspace/               # Workspace ownership and fingerprints
│   └── perf/                    # Headless performance measurements
├── frontend/preview/            # Browser preview with invented data
├── frontend/src/
│   ├── features/                # overview, projects, workflows, executions, monitor, agents, settings
│   ├── components/              # Shared interface components; ui/ holds shadcn/ui
│   ├── lib/                     # Class name helper
│   └── bindings/                # Typed desktop client boundary
├── testdata/                    # Fake CLIs, protocol fixtures, example projects
├── docs/
└── backlogs/
```

## Tooling

| Area | Choice |
|---|---|
| Desktop and engine | Go, Wails v3, standard library process and context APIs |
| Frontend | React, strict TypeScript, Vite, pnpm, Tailwind CSS, shadcn/ui components on Radix |
| Local data | SQLite through modernc.org/sqlite with hand-written queries and migrations, YAML workflow exchange, Markdown prompts |
| Interface | Hanken Grotesk and Geist Mono ship inside the app. Steps are reordered with native drag and drop, and the log draws only its visible rows |
| Verification | Go tests, Vitest, React Testing Library, native window smokes and a performance profile on macOS |

Keep Wails imports at the desktop boundary. The production design needs no separate Node.js daemon or local HTTP server. Frontend build tools still use Node.js.

## Prior work to consult

| Project | Relevant material | Adaptation for Vela |
|---|---|---|
| Agent Office / Agent Mesh | `drivers/contract.mjs`, Codex turn tracking, Claude interrupt handling, fake drivers | Require a terminal result for each attempt. A prompt acknowledgement or idle session is insufficient. |
| Parley | `packages/core/src/meetings/machine.ts`, property tests, interrupted delivery claims | Invalidate stale approvals and reconcile uncertain effects before retrying. |
| Maestro | SQLite migration and reopen tests, console state handling | Test local storage and UI reconnects directly through the desktop boundary. |

These are design references. Vela should build and run without any of the three repositories.
