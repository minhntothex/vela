# Session continuity

[Backlog](README.md)

Let a later step continue an earlier agent session. V1 starts every step cold: Claude Code runs with `--no-session-persistence` and Codex uses an ephemeral thread. An implementer fixing review findings does not remember its earlier work except through text in the prompt.

## Scope

- An optional per-step setting that resumes the session of an earlier step in the same run, for example a fix step continuing the implement session.
- Store the session identifier with the attempt, and record in the run snapshot that the step resumed a session.
- Fall back to a cold start with a visible notice when the CLI cannot resume, or fail the step if the workflow requires continuity.
- State how long session transcripts are kept and where. Do not store them in the run history by default.

**First question:** How can a resumed session stay bounded and auditable? The frozen definition, prompt capture and artifact checks assume one clean prompt per attempt.
