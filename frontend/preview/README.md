# Browser preview

The real screens in a normal browser, with invented data and no backend. It cannot start an agent, run a command or touch Vela's database, and it is not part of the production build.

```sh
pnpm --dir frontend exec vite --config preview/vite.config.ts
```

Open <http://127.0.0.1:5199/>. The index lists every case with a light and a dark link, and with links that show it in a window of 640×520 or 1200×800. State is held in memory, so reloading a case resets it.

## Cases

A link is `app.html?case=NAME&theme=light|dark`. `frame.html?case=NAME&theme=light|dark&size=640x520|1200x800` shows the same inside a window of that size, for a browser that cannot be made that small.

| Case | Opens |
|---|---|
| `approval` | Approval waiting, with evidence and artifacts |
| `question` | Agent question with a 4 KiB command |
| `failed` | Failed run with two attempts, ready to retry |
| `loop-limit` | Loop that used all its rounds |
| `usage-limit` | Run paused at a usage limit that changed files, with a long message |
| `usage-limit-unknown` | Run out of credits, reset time unknown |
| `usage-limit-protected` | Usage limit on a step behind an approval, so the run failed |
| `long-log` | Running step with 100,000 log lines, read in pages, still growing |
| `completed` | Completed run with a skipped step |
| `compare` | Comparison of two runs with every kind of step and result. For slow and failing reads, add `#/compare/e5607d18aa..04ab9f3c65` to the link of `slow` or `errors` |
| `overview`, `library`, `history`, `projects`, `agents`, `settings` | That screen, with a filled app |
| `empty` | No projects, profiles, workflows or runs |
| `errors` | Every backend call fails |
| `slow` | Every backend call takes two seconds |
| `loading` | First loads never finish, so their placeholders stay |

All cases except `empty` share the same data, so the sidebar leads to the rest of it.

An address after the link opens that page of the case, for example `app.html?case=library#/workflows/new`.

## Not simulated

These show a message in the bottom strip, and the screen shows its own error:

- saving an artifact or a log to a file;
- importing YAML, saving edited YAML and checking YAML;
- reopening an expired approval.

These answer, but not as the desktop app would:

- **Validate** always passes and there are no workflow warnings.
- The run preview shows prompts with their `{{ }}` references unfilled.
- A comparison shows the same invented inputs, steps and contents for any two runs.
- Runs are scripted: each step takes a few seconds and succeeds. Conditions are not evaluated, and a loop never passes, so it stops at its limit.
- **Choose folder…** returns a made-up path. Trust, cleanup, CLI checks and Git branches are invented.
- There are no operating system notifications, only the ones inside the window.

The bottom strip takes 20 px, so the app is 20 px shorter than the browser window. Inside a frame the app gets the whole size, and the strip shows only while it has a message.

The `library` case holds a workflow, **Publish notes**, whose run preview has an approval warning to acknowledge.

## Checks

```sh
pnpm --dir frontend test                             # includes the tests in preview/
pnpm --dir frontend exec tsc --noEmit -p preview     # fixtures against the generated bindings
```

`pnpm typecheck` covers only `src`. Run the second command after the bindings change: it names any function whose fixture is missing or no longer fits.
