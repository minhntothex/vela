# Standalone CLI, background runner, and local API

[Backlog](README.md)

Standalone CLI, persistent background runner, and local API.

## Output formats

A short default view that ends with the next step to take, `--json` for one line, and `--full --json` for the complete record. A failure exits non-zero and writes a stable error code to stderr.

## Related

[Vela CLI, phase 1](vela-cli-phase-1.md) and [phase 2](vela-cli-phase-2.md) add a `vela` command that talks to the running app. Running without the app belongs to this item.

**First question:** How should independent clients share run ownership and reconnect?
