# Vela desktop on macOS

Run from the repository root. The frontend uses pnpm 8.15.9. The headless
desktop tests use an in-memory filesystem and require no frontend build.

```sh
CGO_ENABLED=0 go test -mod=readonly ./internal/desktop
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend typecheck
pnpm --dir frontend test
pnpm --dir frontend build
go build -mod=readonly -tags production -trimpath \
  -ldflags='-s -w -extldflags=-mmacosx-version-min=14.0' \
  -o "$TMPDIR/Vela" ./cmd/desktop
```

The production executable embeds `frontend/dist`. Running `go run ./cmd/desktop`
from the repository root reads that directory from disk. Rebuild the frontend
after changing React or the generated client.

## Native smoke test

In a logged-in macOS graphical session, run this after the Vite build.

```sh
go test -mod=readonly -count=1 -v -tags 'production,desktop_smoke' \
  -ldflags='-extldflags=-mmacosx-version-min=14.0' ./cmd/desktop
```

The test uses a temporary database, artifact store and Go module. It builds
`testdata/scheduler` from the checkout and restricts the child search path to
fixture executables. The Go wrapper runs an offline synthetic test. Neither
provider is contacted. The smoke host substitutes a test-only confirmation
callback restricted to that project and those fixture executables.

The test-only WebView driver in `smoke.js` fills the editor from the parsed
[sample](../../docs/examples/feature.yaml), moves the producer out of order,
checks that the editor blocks saving, restores order, validates and saves.
It exports YAML, imports a new copy, supplies the required input, explicitly
trusts that version and checks for pending output before starting.

Within 60 seconds, the test requires the native platform and architecture,
two exact canonical YAML matches, the imported version at the approval
checkpoint, three artifacts and zero protected attempts. The parent checks
the exact plan bytes in the implementation prompt, test output in review
and the four expected fixture starts. It stops before a decision.

The same command also runs `TestRenderedConditions` as a second window, 640
points wide. It imports a three-step workflow and leaves its optional input
empty. The preview must show the skipped step, the unchecked command and the
approval bypass, and Start stays disabled until the warning is acknowledged.
The run must complete with no approval requested, the monitor must show the
recorded reasons and no compared value, and the parent requires that only the
final command started. It stops after previewing **Run again**.

A third window runs `TestRenderedLoops`. It imports a workflow with a loop of up
to three rounds and checks that the loop's editor fields are visible and do not
overflow. The preview must show the loop, its upper bounds, the step that edits
without asking and a separate row for the first round. The workflow runs twice
with a `verdict` script written by the test and the offline Claude fixture. One
run passes in round 2 and shows round 3 as not needed. The other pauses at its
limit with the last verdict and report, offers only **Continue with last result**
and **Cancel run**, and is continued. The parent requires five fixture starts,
one for each agent turn. The window checks layout in the DOM and takes no
screenshot.

A fourth window runs `TestRenderedQuestion` with
[`testdata/asker`](testdata/asker/main.go) as the Claude fixture. It opens a **Run commands** profile with project instructions, changes
its model and effort for one run, previews twice and starts. The fixture asks about a 4 KiB command with many blank lines. While the
question waits, the window checks that **Allow tool** and **Deny tool** are
inside the window and can be hit, that the command has its own scroll and the
overflow note shows, at 1200x800 and at 640x520, the minimum window size, and
the text contrast in both themes. It also reads from AppKit that the window
cannot be dragged smaller than 640x520, then allows the command. No drag is
simulated: resizes made by code are not held to the minimum. Pictures of the
profile form, the dialog, the preview and the question are written to
`vela-smoke-pictures` in the temporary folder, replacing those of the previous
run.

On macOS 14.8.1 x86_64 with Go 1.27.2 and Node 22.21.1, three consecutive
launches reported `DOM: Vela | Desktop connected · darwin/amd64`. As a negative
control, changing only the Go architecture field to `smoke-control` produced
`darwin/smoke-control` in the WebView and failed the assertion. The service
was restored before the final build.

## Regenerate bindings

After changing the bound Go API, regenerate the checked-in TypeScript client.
Keep handwritten code outside the generator's output directory.

```sh
go run github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0 generate bindings \
  -ts -i -names -noevents -noindex -d frontend/src/bindings ./cmd/desktop
find frontend/src/bindings -name '*.ts' -print0 | xargs -0 sed -i '' '1{N;s|^// .*\n\(// This file is automatically generated\. DO NOT EDIT\)$|\1|;}'
sed -i '' 's/[[:space:]]*$//' frontend/src/bindings/time/models.ts
```

On macOS the first sed command removes the extra first-line comment only when
the second line is the exact English Wails warning. It keeps that warning
and the generated code. The second removes trailing whitespace in the time model.
