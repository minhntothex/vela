# Standalone CLI, background runner, and local API

[Backlog](README.md)

Standalone CLI, persistent background runner, and local API.

## Output formats

A short default view that ends with the next step to take, `--json` for one line, and `--full --json` for the complete record. A failure exits non-zero and writes a stable error code to stderr.

**First question:** How should independent clients share run ownership and reconnect?
