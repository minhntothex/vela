# UI redesign: first round of changes

[Delivery plan](plan.md) · [Steps and status](../../steps.md#ui-redesign)

The user previewed the real screens on 2026-12-24 and asked for the changes below. Where this page and the plan differ, this page wins. Harbor's colors, type and spacing stay.

## What was decided

### Whole app

1. **Version** follows the wordmark in the sidebar: `Vela v2.0.0`, or `2.0.0` where the prefix does not fit. The rail shows neither.
2. **Loading** shows skeletons. No "Loading…" text, no spinner. A button that is working keeps its label, is disabled and has `aria-busy`. Readers still hear one "Loading" from visually hidden text.
3. **Failures** look the same everywhere. See [One pattern for loading, failure and empty](#one-pattern-for-loading-failure-and-empty).
4. **Routes.** Every page has an address, details included. See [Routes](#routes).
5. **No selected project.** The header shows no project. A project is chosen only when a workflow is run, and every run belongs to its own project. Approve, retry, resume and the rest work without selecting anything.
6. **Project logo** stands beside the project name wherever one is shown. Vela looks for it in the project folder. Without one it shows a briefcase icon. There is no image picker.
7. **Sidebar** has no theme switch. Settings keeps it.

### Screens

8. **Overview and Executions** show no run ID column. The run page still shows the ID.
9. **Executions.** The filters and the paging stay in place and only the table scrolls. The project filter shows logos. The run page's progress bar has one segment per step, in step order, in the color of its state, so a skipped step is not drawn as completed.
10. **Projects.** No **Select**. Each row has a logo and opens the project's page.
11. **Workflows.** The hover highlight covers the whole row, actions included. Import, Duplicate, Export and Delete open dialogs over the list.
12. **Workflow page**
    - **Form** and **YAML** are a two-part switch. An unsaved form must still be saved before YAML opens.
    - **Workflow settings** is a button in the workflow header that opens its own panel, with the description, inputs and loops. It no longer sits above the step form.
    - A workflow can have a **description**, shown in the list and the header.
    - The Steps header reads `Steps · 6`. At its right are an **Edit** icon button and an **Add step** icon button. Under it, as a description: "Drag to reorder or use ⌥ ↑ / ↓".
    - **Edit** turns edit mode on and off. Rows can be dragged only in edit mode, and the handles show only then. ⌥↑ and ⌥↓ always work. The Move up and Move down buttons go.
    - **Add step** opens a menu: Agent, Command, Approval.
    - Every step row has a ⋮ menu: Duplicate, Disable or Enable, Delete. The step header keeps the same three actions, named the same. Delete has the danger color in both.
    - The Step ID field goes. The ID is the title under `Step x of y · Agent`, and is edited there.
    - The **Output** title and its state share one baseline.
    - Adding an input shows no "Input name" label. The field keeps an accessible name and a placeholder.
    - **Run** opens a menu of the projects, with logos and a search field. Choosing one opens the existing review and preview; nothing starts from the menu.
13. **Agents.** The page of one profile is headed with that profile only, not with "Agent profiles". A check shows one line in place of "Capabilities unknown until checked.", such as `Codex 0.180.0 · Signed in`, in the success or the error color and with an icon.
14. **Also load** starts with everything on except MCP servers. This applies to new profiles only. Skills exist only for Codex. A step without a profile still loads nothing.
15. **MCP servers** are chosen one by one, for both agents. See [MCP servers](#mcp-servers).

## One pattern for loading, failure and empty

One shared component decides what an area shows. The four states exclude each other:

| State | Shows |
|---|---|
| First load | Skeleton in the shape of the content |
| First load failed | Error color, icon, "Could not load X." with the safe reason if there is one, and **Try again**. No empty message beside it |
| Loaded, nothing there | The empty message |
| Loaded | The content. If a later refresh fails, the content stays and the error stands above it |

- An action that fails shows its reason beside the control, in the error color, with `role="alert"`.
- The warning color is for advice about something that has not failed: permissions, bypassed approvals, warnings of the workflow.
- No failed call is silent. Today the project and workflow filters of Executions turn a failure into an empty list. Where nothing can be done, such as cancelling a preview that is being closed, a comment says so.
- Reasons still pass through `safeBackendReason`. No raw backend text.

## Routes

The existing hash scheme grows. No router package.

| Address | Page |
|---|---|
| `#/overview` | Overview |
| `#/projects`, `#/projects/new`, `#/projects/:id` | List, new project, project |
| `#/workflows`, `#/workflows/new`, `#/workflows/:id` | List, new workflow, workflow |
| `#/executions`, `#/executions/:id` | List, run |
| `#/agents`, `#/agents/new`, `#/agents/:id` | List, new profile, profile |
| `#/settings` | Settings |

- `#/runs/:id` still opens the run, because notifications use it. An unknown address opens Overview; an ID that no longer exists shows the failure state with a way back to its list.
- The app still opens on Workflows. Links push history, so Back and Forward work.
- An unsaved workflow survives a visit to another screen, as it does now. Opening another workflow, the list or a new one while it is unsaved asks first, also through Back and through an edited address.
- Focus goes to the heading or first control of the new page, and returns to the row on the way back.
- The navigation items stay `<button>`, and `main footer .connected` stays: the smokes and the performance profile use them.

## Runs without a selected project

- The project of a request or of the stored run is the only project that counts. Drop only the comparison with the selected project. Every other check stays: the review is trusted for that project and version, the catalog still holds that version, the workspace and the lease are unchanged, the project still exists.
- Trust given for one project never counts for another.
- The places are `planFrom`, `planExisting`, the control previews, both rechecks before a start, `SaveReviewedSnapshot` and the claim transaction.
- Suggestions for `project.context` in the editor come from the project this workflow last ran in, or offer none.
- The database column stays unused. No migration.

## Project logo

- The backend looks at a short fixed list of places: `logo`, `icon`, `favicon` and `apple-touch-icon` as SVG, PNG, ICO, JPEG or WebP, in the root and in `public`, `static`, `assets`, `docs`, `src/assets`, `app`, `src/app`, `build`, `.github`.
- Only a regular file inside the project, opened without following links, at most 256 KiB, whose content matches its type.
- It is returned as a data address and shown with `<img>`, where a script inside an SVG cannot run. SVG is never put into the page.
- It is not part of the project's record: saving a project invalidates its reviews.

## MCP servers

- A profile holds a list of server names besides the present switch. Switch on and no list means every server, as before, in stored profiles and in stored runs. Nothing changes for an existing profile until it is edited.
- **Claude Code** gets a private copy of `.mcp.json` that holds only the chosen servers.
- **Codex** gets every other configured server turned off by name, with plugins, apps, computer use and browser use off, and Vela verifies before the turn that only chosen servers are there. Servers that are not in the `mcp_servers` table, such as those of apps, cannot be chosen one by one; the page says so.
- The page offers the names found in the `.mcp.json` of the added projects for Claude Code, and in the Codex configuration for Codex, plus chosen names that are no longer found. Only names leave the backend, never commands, addresses or variables.
- A chosen server that a project does not have is left out. The preview and the log say which.
- The preview and the confirmation name the servers. The page repeats that Codex does not ask before an MCP call and runs it outside the sandbox.
- A run records its servers. Resume, retry, approve and continue refuse a changed list, as they do for the other switches.

## Step ID

- Enter or leaving the field commits, Escape restores. An empty, invalid or taken ID is not committed and says why.
- Committing also updates whole reference segments, never parts of words, in prompts, arguments, conditions, approval targets, evidence, loop bounds and loop endings, `previous` references, and a prompt draft that is not in use.
- A prompt file is never changed. If a step uses one, the page says that references in files must be updated by hand.

## Description

Optional text of at most 500 characters, `description` in YAML. It is left out when empty, so stored versions keep their digest. Changing it makes a new version, which needs a review like any other. Vela v1.4.3 and earlier refuse a YAML file that has it.

## Steps

Each builds on the merged result of those it follows. Two run at a time, never on the same files.

| Step | After | Owner | Files | Contents |
|---|---|---|---|---|
| U10 | U9 | C3 | `internal/**` except the MCP parts, `cmd/desktop/*_test.go`, bindings, `components/ProjectIcon.tsx` | Runs bound to their own project, last project of a workflow, logo, description. `SelectProject` and `ActiveProject` stay until U17 |
| U11 | U9 | C4 | `Vela.tsx`, `Screens.tsx`, `components/**` except `ProjectIcon`, new route module, split of `Management.tsx`, `frontend/preview/**` | Routes, version, sidebar, header without project; shared skeleton, load state, notice, dialog and menu |
| U12 | U10 | C3 | `internal/adapters/**`, the capability and profile code in `internal/app` and `internal/storage`, bindings | MCP servers one by one, in the backend |
| U13 | U10, U11 | C4 | `features/workflows/**` except the editor's parts, preview fixtures | List, dialogs, Run menu with its project picker, Run dialog |
| U14 | U13 | C4 | `Editor.tsx`, `Fields.tsx`, `RepeatSteps.tsx`, `PromptField.tsx`, `Conditions.tsx`, `definition.ts`, workflow header | Workflow page |
| U15 | U11, U12 | C3 | Projects, Agents and Settings files, their fixtures | Items 10, 13, 14, 15 and the pattern on these pages |
| U16 | U13, U15 | C3 | `features/executions/**`, `features/overview/**`, `features/monitor/**`, their fixtures | Items 8 and 9, and the pattern on these pages |
| U17 | U14, U16 | C4 | What is left | Removal of the selection from API, bindings, fixtures and tests; user documentation; keyboard, contrast and narrow-window review |

## Tests

- A test, `cmd/desktop/smoke.js` or a preview fixture may change only where a decision above changes what it checks. The report lists each one with its reason. No assertion about safety, trust, focus or errors is weakened.
- The backend tests that expect a refusal for another selected project are replaced: two projects can be run and controlled side by side, trust in one does not count for the other, a ticket for one cannot start in the other, and a removed project is refused.
- The full Go tests, the interface tests and the four window smokes run after every merge. The performance profile waits until U17 is merged. VoiceOver is in the backlog.
