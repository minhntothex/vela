# Conditions delivery plan

[Approved behavior](conditions.md) · [Team workflow](../../AGENTS.md) · [Testing](../testing.md)

The starting point is v1.1.0 at `e1e3798`. velaX0 plans, reviews and integrates. velaC0 advises on analysis or disputed design questions when needed. X1 and X2 work on separate branches. Both implementation sessions use gpt-6.1-terra with xhigh effort. Provider tests inside Vela follow the separate live testing policy.

Since 2026-12-22, veloC0x (Claude) temporarily stands in for velaX0 while Codex is out of quota. velaC1x and velaC2x, headless Claude Sonnet 5.6 at high effort, stand in for X1 and X2 on the same branches and worktrees.

## Contracts and safety checks

- Use one optional `when` sequence on any step. Omission means unconditional. Conditions are ANDed in order. Require a nonempty list when explicitly supplied in YAML. Reject null entries, unknown keys, duplicate fields, wrong scalar types, unknown tests, malformed references and nesting. Preserve old definitions and their canonical output.
- Go uses `Step.When []Condition` and `Condition{Ref string, Test string, Value *string}`. The editor uses the corresponding capitalized keys and null for an omitted value. Preserve the distinction between no value and an explicit empty string. Use bare references without template braces.
- Require a string value for equals, not_equals and contains. Compare case-sensitive literal strings without substitution, trimming or normalization. Only present and absent trim whitespace. Forbid a value on those two tests. Reject invalid references even if an earlier test would be false.
- Allow declared inputs, named project context and earlier enabled output content. Use the existing reference parser. Resolve context against reviewed bytes using the existing integrity checks. Disallow path selectors and arbitrary file reads. Optional missing inputs use empty text. Missing required inputs still fail.
- Record an empty result only for text from a declared output of a producer demonstrably skipped by its condition. A missing or corrupt artifact, missing evidence, manual skip, disabled producer, failed attempt or unreadable context never earns this exception. Warn on potentially empty references in templates and conditions without blocking save. Keep shell and path restrictions intact.
- A gate precedes its target. Only use a target condition to omit the gate when the outcome is provable at the gate. Recheck at the target. If a target condition needs an intervening producer, keep the gate and report the ordering limitation for review. Never assume a future value is empty. Distinguish a gate skipped by its own condition from a gate skipped because its target cannot run. Only the former can exempt a running target. Require proof for every gate, including on resume and rerun. Preview must expose conditional bypass before confirmation.
- Keep reasons short, bounded and safe. Store reference, test and outcome. Redact sensitive values before any persistence, logs or display. Omit raw compared data where safety cannot be established. Never persist context or prompt contents as diagnostics.

## Assignments and acceptance

Each row requires explicit dispatch. Only the first two rows may begin from the plan commit. All other rows use an accepted integrated base.

| Step | Owner | After | Scope and observable result |
|---|---|---|---|
| C1.1a | X1 | Approved design | Go workflow definition, YAML round trip, reference checks, advisory collection and pure evaluation in internal/workflow. No execution or bindings. |
| C1.2a | X2 | Approved design | Isolated controlled condition editor and tests. Use local structural props, no backend or parent edits. |
| C1.1b | X1 | C1.1a | Durable decisions, guarded step advancement, replay and approval checks across storage and engine. Coordinate any migration before editing. |
| C1.1c-editor-api | X2 | C1.1a-gate | App validation warnings, reference choices, generated Wails bindings and typed fixtures. Independent of storage and execution. |
| C1.1c-history | X2 | C1.1b storage | Recorded condition decision on the run detail DTO, regenerated bindings and fixtures. Independent of the engine. |
| C1.1c | X1 | C1.1b, C1.1c-editor-api, C1.1c-history | Run and control preview DTOs. Regenerate bindings and adapt callers. |
| C1.2b-authoring | X2 | C1.2a, C1.1c-editor-api | Connect the panel, YAML and warnings. |
| C1.2b | X2 | C1.2b-authoring, C1.1c | Connect approval preview, history and monitor. Update workflow guide and runnable example. |
| C1.3 | X1 | C1.2b | Integrated acceptance with isolated data. Separate live smoke only after offline review and authorization. |

### C1.1a

1. Add optional fields without changing the workflow version. Test existing samples and exported YAML before and after a parse and marshal cycle. Cover quoted empty strings, whitespace, literal braces and Unicode.
2. Apply the same constraints to parsed YAML and structured Go definitions. Exercise aliases, merges, unknown fields, nulls, invalid producers, self and forward references, all three step kinds and disabled steps.
3. Return warnings separately from errors with consumer ID, producer and output. Include inline prompts, arguments and conditions. Provide a path for frozen file prompts where content is available. Do not read files in editor validation.
4. Test every operator, ordered AND, false versus error, optional values, preservation of compared bytes and safe error text. Keep the resolver injectable. No engine dispatch in this slice.

### C1.2a

1. Accept a list, a list of bare reference choices, an approval flag and an onChange callback. Cover absent list, add, edit and remove including last row. The parent owns drafts.
2. Label each control, make it keyboard accessible, preserve supplied selections during edits and signal stale references. Explain that all tests must match. Show conditional approval risk explicitly.
3. Verify null versus empty string, switching tests, literal values, stale choices and multiple rows with React tests. Scope styles locally. No generated code changes.

### C1.1b and C1.1c

1. Trace disabled, skipped, pending, awaiting approval and retry transitions. Store the decision and reason atomically with the status, event and cursor or attempt claim. No attempt, process, approval request or artifact for a false step. Preserve cancellation and pause arbitration.
2. Cover last-step skip, all skipped, mixed completed and skipped, chains of empty outputs, context edits, tampering, missing evidence, multiple gates and cancellation between check and claim. Test both false-gate and false-target paths. A gate with no trustworthy decision stays protective.
3. Reopen SQLite after each boundary. Exercise rollback and concurrent continuations. Reuse recorded decisions for prior steps. A linked rerun re-evaluates from the selected boundary and never reuses an obsolete approval. Verify old databases and runs still load.
4. Check review digest changes after condition edits. Expose advisory data separately from fatal validation. Reuse the variable menu source for all step kinds. Preview each possible approval bypass with gate and target IDs. Verify generated clients and existing UI tests after regeneration.

### C1.2b and C1.3

1. Confirm editor drafts survive navigation, reorder and YAML round trips. Reject unsafe reorder and retain invalid drafts. Verify approval warnings before start and skip reasons after history reload.
2. Run the sample with and without a ticket using fake providers, including a consumer of empty text. Confirm an all-skipped run completes. Exercise the native WebView with disposable storage and verify no hidden dispatch.
3. Follow the live agent policy for the final isolated Claude test, using claude-haiku-5-5 at medium effort, at most three turns including failures. Verify actual model, skip count and dispatch count. Stop on quota, auth or model rejection. No real user workspace.
4. Review combined headless and production Go tests, race tests on changed packages, vet, frontend typecheck, tests and build, native smoke and CI. Record evidence and remaining gaps before any tag.

## Review checkpoints for gate safety

The following acceptance groups incorporate C0's review. They are pending tests, not test results.

| Cases | Owner | Required checks |
|---|---|---|
| 1–5 | X1 | One exempt gate, mixed exemptions and approvals, all exempt, normal approval, stale workspace after approval. Verify each gate independently. Keep protected retry disabled. |
| 6–9 | X1 and X2 | Reject missing, misplaced or stale exemption proof. X2 validates the gate source restriction in C1.1a-gate independently of storage. X1 tests evidence errors with and without a verified skip. |
| 10–12 | X1 | Future producer keeps the gate. Check target eligibility again. An intervening edit invalidates a required approval. A target-based skip cannot exempt a running target. |
| 13–17 | X1 | Resume checks conditions before template resolution or evidence. Exercise crash before commit, competing resumes and pause or cancellation before claim. Count events and attempts. |
| 18–23 | X1 | Copy prefix proof with provenance. Verify a second linked rerun independently of parent decisions. Preserve manual and disabled skip semantics, rewind adjacent gates, reject crossing a prior gate, reject protected retry. |
| 24–26 | X1 | Open an old pending approval after upgrade. Keep legacy snapshot JSON stable and distinguish empty from omitted literals. Definition conditions participate in scope. Runtime decisions stay outside it. |
| 27–29 | X1 | Verify explicit clean and changed results, missing optional artifacts, empty required output, exact bytes and absence of compared text from diagnostics. |
| 30 | X1 and X2 | An all-skipped run completes without attempts. Verify checkpoint, rerun eligibility, history, export and notification behavior. |

Use the same decision validation in storage, scheduler, approval revalidation and restore. Scope a record to the run, step, definition and committed event. Preserve this link when copying into a child. Never treat an unverified skipped status as an exemption. Keep conservative static protection for retry. No claim of tamper resistance against a writer controlling the entire database.

Do not use an ordinary digest of low-entropy input as a diagnostic. Store the decision and enough provenance to verify its scope without exposing the compared text. Review preview must distinguish known skips from outcomes that depend on future commands. Explain that a prior approval may expire or become stale while intervening work runs.

## Review loop

Implementers report the base, exact files, staged tree or diff, checks and risks. Stop before publication. For each finding, reproduce and correct it with a regression if agreed. If disputed, explain with evidence and an alternative, then discuss with velaX0 before changing that behavior. Re-review the corrected tree. Publish only on PM approval, verify the remote tree and parent, integrate and retest. Reopen any failing step. No automatic next assignment.
