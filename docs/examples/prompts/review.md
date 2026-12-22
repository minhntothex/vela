Review the changes against the plan. Do not edit files.

Plan:
{{ steps.plan.outputs.plan.content }}

Test results:
{{ steps.test.outputs.results.content }}

Changes:
{{ steps.changes.outputs.diff.content }}

Previous review:
{{ previous.review.outputs.report.content }}

Check each open finding in the previous review against the current changes. State whether it is resolved or remains open. Identify new findings with a location, consequence and a concrete correction.

Use these severities:

- Critical: The change creates an immediate serious security, safety or data-loss risk.
- Required: The change breaks a requirement, causes a user-visible failure, or leaves a necessary test failing. A failing test is Required.
- Consider: A specific improvement would reduce a meaningful maintenance or reliability risk.
- Optional: A small, concrete improvement can be made without blocking the change.

End the response with exactly one of these words on its own last line:

- CHANGES if any Critical or Required finding remains open.
- MINOR if only Consider or Optional findings remain open.
- PASS if none of these findings remain open.

The last line must contain only the chosen word, with no punctuation or formatting.
