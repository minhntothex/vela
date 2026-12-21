# Agent capability profiles

[Backlog](README.md)

Let a profile choose what its agent may do. V1 starts Claude Code with `--safe-mode`, `--restricted` and `--strict-mcp-config`, and starts Codex in a read-only sandbox. Skills, `CLAUDE.md`, MCP servers, shell tools and workspace writes are all off. That is the right default, but a step that must edit code, run tests or read an issue tracker cannot run.

## Scope

- A named permission level per profile, shown in the profile form and in the run preview for every step. Each level lists exactly what it enables. The lowest level is today's read-only behavior and stays the default.
- Separate switches for project customizations: skills and plugins, `CLAUDE.md` and `AGENTS.md`, and MCP servers. All default to off. Context files stay available for explicit control.
- Role rules become enforceable. "Only the implementer edits code" is met by giving every other step a read-only profile.
- Model and effort overrides for a single run in the run dialog, recorded with the run, without changing the profile.
- Enabling any level above read-only needs an explicit confirmation, appears in the preview, and is stored with the run snapshot.

## Not in scope

A default that grants full access, or a level inferred from prompt text.

**First question:** Which CLI flags and sandbox settings correspond to each level, and what can the adapter verify at start? The Codex adapter already rejects a sandbox other than the one it requested.
