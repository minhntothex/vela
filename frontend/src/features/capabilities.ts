// Words for the stored agent, level and switch values.
export const AGENTS: Record<string, string> = { codex: 'Codex', claude: 'Claude Code', agy: 'Antigravity' }

// Agents that may open runtime tool permission requests during an attempt.
export const PERMISSION_AGENTS = new Set(['claude', 'agy'])

export const LEVELS: Record<string, string> = {
  'read-only': 'Read-only',
  'read-files': 'Read files',
  'workspace-write': 'Workspace write',
  'run-commands': 'Run commands',
}

export const SWITCHES = { projectInstructions: 'Project instructions', mcpServers: 'MCP servers', skills: 'Skills' } as const

export type Switch = keyof typeof SWITCHES
