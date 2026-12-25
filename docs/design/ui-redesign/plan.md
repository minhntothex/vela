# UI redesign: delivery plan

[Design studies](README.md) · [Steps and status](../../steps.md#ui-redesign) · [Roadmap](../../../backlogs/roadmap.md)

v2.0.0 gives the existing React app a new look with Tailwind CSS and shadcn/ui. It was built as Harbor first (U1 to U17). On 2026-12-24 the user chose the [Console look](console.md) instead (U18 to U24), and that page wins over this one and over the first round of changes. The backend and what each screen can do changed only where the user asked for it: see the [first round of changes](change-round-1.md), which wins over this page.

## Source of the design

The app now follows [console.md](console.md) and its [mockup](console.html). This section records what the Harbor steps were built from.

- Shell and live monitor: [harbor-v3.html](harbor-v3.html), approved.
- Other screens: [harbor-v4.html](harbor-v4.html), approved provisionally on 2026-12-23. It is a static drawing with little interaction, so the user will ask for changes while previewing the real screens.
- Colors: [shared tokens](README.md#shared-tokens) with [palette A](README.md#a--wave). Wordmark: Mochi ink.

The drawings leave out much of the app: YAML view, conditions, loops, the limit decision, agent questions, permission levels, models for one run, the Run dialog, narrow windows and most errors.

- In the app but not drawn: keep it and style it in the same system.
- Drawn but without data in the app: leave it out. The Git branch of the active project does have data; a run has none.
- One addition is approved: **⌘B** or **Ctrl+B** toggles the sidebar.

## Rules for every step

1. Except where a change request says otherwise, behavior, wording of errors, keyboard access, focus order and accessible names stay the same.
2. Tests and window smokes find elements by class, role and name. Keep `.wf*`, `.em*`, `.wf-run`, `.management`, `.choices`, `.state`, `.run-id`, `.step-heading h3`, `.condition-line`, `.toast`, `.brand`, `main h1`, `main [role=status]` and `main[data-theme]` in the markup, even where they no longer carry styles. Edit a test or `cmd/desktop/smoke.js` only where a change request changes what it checks, and say so. If one checks only the old look, report it.
3. Page titles stay `h2`. The `h1` still reads "Vela" as text, next to the drawn wordmark. The connection status stays visible. Settings keeps Appearance and Keyboard shortcuts.
4. Native `<select>`, `<dialog>` and `<details>` stay, except where a list shows project logos. Add a shadcn/ui component only when a screen uses it. No animation or icon package.
5. The window can shrink to 640×520. Nothing overflows sideways, the sidebar becomes a rail, the step list becomes a select, and **Allow tool** and **Deny tool** stay in view.
6. Text contrast is at least 4.5:1 in both themes. Focus is always visible. State is never shown by color alone.
7. The app works after every step. Screens not yet moved keep their old layout with the new colors.
8. No personal paths, real project names or credentials in fixtures.

## Foundation decisions

- **Layers.** `theme.css` is imported first in `main.tsx`. It declares `@layer theme, base, components, utilities` and imports Tailwind with its reset. Element defaults sit in `base`. The only other stylesheet, `monitor.css`, sits in `components`, so utilities beat both.
- **Tokens.** As in shadcn/ui, `--muted` and `--accent` are surface fills and `--primary` is the action color. `theme.test.ts` holds text at 4.5:1 and control borders at 3:1, so `--input` is stronger than the other hairlines. Its values are in the [Console tokens](console.md#tokens).
- **Theme.** The tokens sit on `:root`, with the dark column under `.dark`. `main[data-theme]` stays, and the resolved theme is mirrored to the document element. System follows macOS while the app is open. Tailwind's `dark:` uses the same switch.
- **Components** live in `frontend/src/components/ui`, with `components.json` for later additions.

## Layout decisions

The shell and the other screens are described as built. The Harbor values that came before are in [harbor-v3.html](harbor-v3.html).

- **Shell.** Sidebar 196 px, rail 52 px. The panel button sits at the sidebar foot above the connection status; below 1000 px the sidebar is always the rail and the button is hidden. The version follows the wordmark.
- **Monitor.** (Harbor. In the Console look the decision sits above the steps at every width.) Steps on the left, the inspector in the middle, a decision column on the right. The column appears only when an approval, a question, a permission request or a loop limit is waiting. Below 1000 px it stacks above the inspector, as it does now. Logs, Resolved inputs and Artifacts stay tabs. The drawing shows the log below the report; that would change behavior, so it waits for a change request.
- **Workflows.** Steps on the left, the form in the middle, outputs in the existing resizable panel.
- **Other screens.** One scrolling column. Lists, forms and settings sit in panels, divided by hairlines.
- **Log rows.** `LiveLog.tsx` draws only the visible rows from a fixed row height. The row height in CSS and the constant change together or not at all.

## Browser preview

A page for review and for collecting change requests. It runs the real screens in a browser with invented data and no backend, so it cannot start an agent, run a command or touch Vela's database.

```sh
pnpm --dir frontend exec vite --config preview/vite.config.ts
```

It listens on `127.0.0.1` only, replaces the generated function modules with fixtures, and is not part of the production build. Links open each case directly: approval waiting, agent question, failed run, loop limit, long log, completed run, empty app, and backend errors.

## Work split

| Step | Files owned |
|---|---|
| U1 Foundation | `package.json`, lockfile, `vite.config.ts`, `tsconfig.json`, `components.json`, `main.tsx`, `style.css`, `src/lib`, `src/components/ui`, token names and layer wrapper in every old CSS file |
| U2 Browser preview | `frontend/preview/**` |
| U3 Shell | `Vela.tsx`, `Screens.tsx`, `src/components/**`, the theme and workspace parts of `Management.tsx`, headers of all screens |
| U4 Monitor | `features/monitor/**` |
| U5 Workflows | `features/workflows/**`, `Editor.tsx`, `ModelFields.tsx`; notifications in `Vela.tsx` and `executions.css`; `.page` in `style.css` |
| U6 Executions and overview | `features/executions/**`, `features/overview/**` |
| U7 Management | `Management.tsx`, `management.css`, Settings part of `Screens.tsx` |
| U8 Cleanup | what is left of `style.css`, old tokens, unused classes without a test or smoke |
| U18 Console foundation | `theme.css`, `theme.test.ts`, `package.json`, lockfile, `components/ui/**`, `StepProgress.tsx`, fonts and their licenses, and in every other file only color, weight and font classes |
| U19 Shell | `Vela.tsx`, `Screens.tsx`, `components/*.tsx`, notifications |
| U20 Run page | `features/monitor/**` |
| U21 Executions and Overview | `features/executions/**`, `features/overview/**` |
| U22 Workflows | `features/workflows/**`, `Editor.tsx`, `ModelFields.tsx` |
| U23 Projects, Agents, Settings | `Projects.tsx`, `Agents.tsx`, `Settings.tsx`, `shared.tsx` |
| U24 Final checks | documentation, what the checks turn up |

A step that needs a file owned by another running step asks first. Each screen step deletes its own old stylesheet.

## Checks

Every step:

```sh
pnpm --dir frontend typecheck
pnpm --dir frontend test
pnpm --dir frontend build
git diff --check
```

The integrator then looks at the preview at 1200×800 and 640×520 in both themes, and runs the four [window smokes](../../../cmd/desktop/README.md#native-smoke-test) from U3 on. All four passed on v1.4.3 before the work started.

U9 repeats all Go and interface tests, the smokes, keyboard use of every screen, and the [performance profile](../../perf.md) against the budgets. VoiceOver is in the backlog.

## Change requests

The user's requests while previewing are listed here, with a decision and the step that carries them. One that adds or changes behavior is agreed with the user first.

| Date | Request | Decision |
|---|---|---|
| 2026-12-24 | Fifteen changes to the app and its screens, with loading, failures, routes, project logos and MCP servers | Agreed. [First round of changes](change-round-1.md), U10 to U17 |
| 2026-12-24 | The look still feels generated | Agreed. [Console look](console.md), U18 to U24 |

## Release

v2.0.0 is released and installed only after the user has previewed it and agrees.
