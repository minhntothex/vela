# Console look

[Mockup](console.html) · [Delivery plan](plan.md) · [First round of changes](change-round-1.md) · [Steps and status](../../steps.md#ui-redesign)

The user chose this look on 2026-12-24 over Harbor. It changes how the app looks and where things sit inside a page. What the app does, its routes, wording, keyboard use, logo, sidebar entries and everything in the first round of changes stay.

When documents disagree: this page, then the first round of changes, then the delivery plan. The rules for every step in the plan still hold. Harbor's colors, radii and drawings no longer do.

The mockup shows Executions, the run page and the workflow page with invented data. Where it is silent, use the same parts. Where it shows less than the app has, keep what the app has.

## Two colors with a meaning

- **Amber is the person:** the primary button, the selected navigation icon, the number of the chosen step, links, focus, and everything that waits for the user (approval, question, permission, loop limit, paused).
- **Blue is the machine at work:** a run, step or attempt that is running, and live activity.
- Green, red and gray are for completed, failed and skipped. They mark status only.
- A state always has its icon and its word. Color alone never says it.
- No other hue, no gradient, no glow.

## Tokens

The values in `theme.css` stay hexadecimal, because `theme.test.ts` reads them.

| Token | Use | Light | Dark |
|---|---|---|---|
| `--background` | page | `#faf8f4` | `#0d1013` |
| `--card`, new | panels, tables, dialogs, menus, fields | `#fefefc` | `#15191c` |
| `--sidebar` | sidebar | `#f2f0ea` | `#06080b` |
| `--muted`, `--accent` | selected row, chosen segment, wells, hover of an outlined button | `#ece9e3` | `#06080b` |
| `--foreground`, `--accent-foreground` | text | `#17130f` | `#eceff2` |
| `--muted-foreground` | second text | `#5a5450` | `#9da2a8` |
| `--border` | seams and hairlines | `#d7d4ce` | `#2d3135` |
| `--input` | edge of a control | `#7e7974` | `#676c73` |
| `--primary`, `--ring`, `--warning` | the person | `#8f5000` | `#f7b83d` |
| `--primary-foreground` | text on the primary button | `#fefcf7` | `#1c0e00` |
| `--running`, new | the machine | `#0062ac` | `#6ebcfc` |
| `--success` | completed | `#1d6835` | `#61cb7c` |
| `--destructive` | failed, dangerous | `#b32228` | `#f97770` |

In the dark theme `--input` is below 3:1 on a red or amber tint, so the button of an error bar and the Open run button of a notification take `--muted-foreground` for their edge.

The log is dark in both themes: its container has the class `dark`, the `--muted` fill and its own text color, so every token inside it takes its dark value. `--ring` is declared in `.dark` too, because a value that refers to another token is settled where it is declared.

## Type

- **Hanken Grotesk** for everything a person reads, **Geist Mono** for what a machine wrote: log, prompts, YAML, commands, paths, run IDs, times and counts in columns. Never mono for a label, a heading or a button.
- Both are variable fonts under the SIL Open Font License, with Vietnamese letters. They ship inside the app, which loads nothing from the network.
- Weight 400 for text and 500 for headings, names, labels and buttons. No 600 or 700. Page title 22 px, title of a panel 19 px, text 14 px, controls and table cells 13 px, table heads and notes 12 px.
- Figures in columns are tabular. No capitals with wide spacing, no small label above a heading.

## Surfaces

- A panel is `--card` inside a 1 px `--border`, radius 10 px. Controls have 6 px.
- Parts that belong together are one panel divided by 1 px seams, not separate cards with gaps. Never a panel inside a panel.
- No shadow, except under a menu or dialog that floats over the page.
- Selected means the `--muted` fill inside a panel. In the sidebar, which has nearly that color, it is `--card` with a 1 px `--border` and an amber icon. No colored stripe at the side.
- Hover changes a fill. Nothing moves or lifts.

## Parts

- **Buttons:** 32 px high. One amber primary button on a page. The rest are outlined on `--card`. Dangerous ones have red text.
- **Segments** (Form and YAML, Logs, Inputs and Artifacts): joined cells with seams in one frame. The chosen cell has the `--muted` fill and a 2 px `--foreground` line at its foot.
- **Fields:** `--card`, a 1 px `--input` edge.
- **Run strip:** one frame, full width, one cell for each step in step order. A cell has the step name, a 13% tint of its state color and a 2 px line of that color at its foot. Steps not started have neither. The current step's name is in `--foreground` weight 500.
  Paused and waiting steps are amber, interrupted ones red like failed. Cancelled keeps its stripes and skipped its gray line, so the two are not confused.
  With many steps a cell too narrow for its name shows only its color, with the name in its title, and the current step keeps room for its name. The strip never scrolls and never widens the page.
- **Step list and content:** one panel with a seam between them, still resizable. The chosen step has the `--muted` fill and an amber number.
- **Tables:** the markup of a list stays a list, laid out in columns that line up. Column heads in `--muted-foreground`, hairlines between rows, times and counts in mono. A row that waits for the user has a 9% amber tint.

## Pages

- **Executions:** a table with Workflow, Project, Step, Started, Time and Status. A failed row shows its reason under the workflow name, on one line, with the full text in its title. Below 1000 px: Workflow with project and start under it, Time, Status. Only the table scrolls.
- **Run:** title with status and controls, facts, run strip, then the decision, then the step panel. The decision sits across the page above the steps at every width, in place of the column on the right: the question and evidence on the left, the answer on the right. It never takes more height than it does today in a narrow window, and scrolls inside with its buttons in view.
- **Workflow:** as today after the first round of changes, in the new parts. The step list and form are one panel. In the form, the step ID stands below the line "Step x of y · Agent", as the user asked; this is the one small label above a heading. The way back reads "← Workflows", with the arrow drawn in CSS so that the button keeps its text.
- **Overview, Workflows, Projects, Agents, Settings:** the same tables, panels and fields. The layout stays.

In a narrow window the pages keep what they do today: the rail below 1000 px, and the step select where there is one.
