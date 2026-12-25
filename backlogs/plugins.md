# Plugins

[Backlog](README.md)

Install packs of workflows, prompts and agent profiles from a Git repository or a local folder, as Orca, Zed and VS Code do with their extensions. A pack holds data only. Today each workflow is imported by hand as YAML, and nothing records where it came from.

These are Vela's own plugins. They are separate from the Claude Code and Codex plugins in the [capabilities design](../docs/design/capabilities.md).

## Scope

- **Contents.** Workflows, prompts and agent profiles. Themes can follow after the [UI redesign](ui-redesign.md).
- **Manifest.** One file at the root of the pack gives its ID, name, version, minimum Vela version and list of contents. Vela refuses a pack with an unknown content type, an invalid definition, or a path or symlink that leaves the pack.
- **Pinning.** A Git source is pinned by its full commit and a content hash. A local folder may have no commit, so Vela copies it at install and pins the copy by content hash. Later changes at the source have no effect until the user updates.
- **No code execution.** Installing, updating, opening or removing a pack runs nothing from it, and a pack has no install scripts or hooks. A workflow in a pack may still contain command steps. They run only when the user starts that workflow, with the usual preview and confirmation.
- **Review before use.** Installing a pack does not approve what it contains. Its commands, prompts and paths need the review in [Trust and privacy](../docs/technical.md#trust-and-privacy), and its profiles need a review of their [permissions](../docs/design/capabilities.md). A pack cannot turn on **Edit without asking**, choose an agent executable, or change an existing profile or project default.

## What the user sees

- **Install.** The source, resolved commit, content hash and version, everything the pack adds, every command with its arguments, the full prompts, and the level and switches of each profile. Nothing is added until the user confirms.
- **Update.** The old and new version and commit, and the differences in commands, prompts and profile permissions. Anything that changed needs review again. Updates are never automatic, and canceling keeps the installed version.
- **Removal.** What will be removed, which projects and workflows use it, and any unfinished run that depends on it. Copies the user edited stay, and so does the run history.

Vela already refuses to resume a run when its profile's permissions changed. An update or removal that would cause this must say so first.

## What a run records

The run snapshot adds the plugin's ID, version, source, commit if there is one, and content hash, and whether the user edited the workflow, prompt or profile after installing it. Remove credentials from the source address before storing it. The snapshot already holds the definition, prompts and permissions, so an earlier run stays readable after the plugin is updated or removed.

## Overlap

[Prompt library and templates](prompt-library-templates.md) covers writing, browsing and reusing content inside Vela. This item covers packaging that content, where it came from and which version is installed. Both should use the same stored workflows and prompts.

## Not in scope

Later directions, each needing its own design:

- MCP servers shipped by a plugin, with a question before every call. Codex calls do not ask today.
- Tools that run as a separate process and are used as a step type, with declared permissions.
- Sandboxed UI panels.

Plugins that run code inside the Vela process are not proposed.

## Reference

Checked on 2026-12-25.

- **VS Code** runs extensions in an extension host that has the [same permissions as VS Code](https://code.visualstudio.com/docs/configure/extensions/extension-runtime-security).
- **Zed** describes an extension in [`extension.toml`](https://zed.dev/docs/extensions/developing-extensions). Extensions that need code use Rust compiled to WebAssembly, and the user can [restrict their capabilities](https://zed.dev/docs/extensions/capabilities).
- **Orca** uses `orca-plugin.json`, with [tiers](https://orca.dev/docs/plugins/overview) from data only to sandboxed panels and Node.js workers. Workers are not sandboxed and have full access to the computer. Its [catalogs](https://orca.dev/docs/plugins/publish) pin each release by commit and content hash.

**First question:** Does a project use the installed content directly, or an editable copy as with YAML import today? The answer decides what an update does to a workflow the user has changed.
