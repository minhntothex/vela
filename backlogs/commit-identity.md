# Commit identity

[Backlog](README.md)

Choose the name and email that a commit made by Vela carries. The global git config often holds a work name and email, while personal repositories need a personal one. A repository without its own setting then gets commits with the wrong identity, and correcting them after a push means rewriting history.

A commit identity is a name and email pair. It is separate from an agent profile.

## Scope

- **Identities.** Keep several name and email pairs in Vela, and add, edit or remove them.
- **Project default.** Pick one identity per project. Without a choice, use what git would use in that repository, including its local and conditional settings. If git has no name or email there, say so before the run starts, and never invent one.
- **Shown before use.** Show the name, the email and where they come from in the run preview, and again on the diff approval before a commit. The approval covers the identity it shows. If the identity changes afterwards, ask again.
- **Applied per commit.** Use the identity as both author and committer, for that commit only. Vela never edits any git config file, whether system, global, repository or worktree.
- **Recorded.** Keep the name and email with the run, so that later edits to an identity or a project default do not change what an earlier run shows.

The commit and its approval belong to [Git and PR integrations](git-and-pr-integrations.md#worktrees-and-approved-commits).

## Not in scope

- Which account or SSH key pushes. The name and email on a commit do not decide that, so a push can still use another account.
- Commit signing.

**First question:** Does the chosen identity also apply to commits that an agent or a command step makes itself, or only to the commit Vela makes after the diff approval?
