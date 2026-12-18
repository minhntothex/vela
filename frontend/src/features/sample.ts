// Synthetic display data for the desktop shell. Never pass it to a service.
export const projects = [
  { name: 'atlas-api', branch: 'feature/pagination', language: 'Go', profile: 'Local development' },
  { name: 'atlas-web', branch: 'main', language: 'TypeScript', profile: 'Read only' },
  { name: 'atlas-docs', branch: 'docs/quickstart', language: 'Markdown', profile: 'Read only' },
]

export const runs = [
  { id: 128, workflow: 'Feature delivery', project: 'atlas-api', status: 'Awaiting approval', when: 'Just now', duration: '4m 18s' },
  { id: 127, workflow: 'Code review', project: 'atlas-web', status: 'Running', when: '5 min ago', duration: '1m 02s' },
  { id: 126, workflow: 'Feature delivery', project: 'atlas-api', status: 'Completed', when: '24 min ago', duration: '6m 31s' },
  { id: 125, workflow: 'Documentation check', project: 'atlas-docs', status: 'Failed', when: '1 hour ago', duration: '32s' },
  { id: 124, workflow: 'Code review', project: 'atlas-api', status: 'Completed', when: 'Yesterday', duration: '2m 49s' },
]

export const agents = [
  { name: 'Claude' as const, title: 'Claude Code', version: '2.1.346', profile: 'Read only' },
  { name: 'Codex' as const, title: 'Codex', version: '0.177.3', profile: 'Local development' },
]

type Step = {
  name: string
  tool: 'Claude' | 'Codex' | 'Command' | 'Approval'
  description: string
  fields: [string, string][]
  prompt?: string
  output?: string
  duration?: string
  artifact?: string
}

export const steps: Step[] = [
  {
    name: 'Plan the change', tool: 'Claude', description: 'Claude Code',
    fields: [['Profile', 'Read only'], ['Permission mode', 'Read only']],
    prompt: 'Inspect the project and propose a testable plan for this task.\nDo not change files. Return the plan in Markdown.\n\n{{ inputs.task }}',
    output: 'Add cursor pagination to the projects endpoint. Cover invalid cursors, empty results and the final page in tests.',
    duration: '38s', artifact: 'plan.md',
  },
  {
    name: 'Implement changes', tool: 'Codex', description: 'Codex',
    fields: [['Profile', 'Local development'], ['Permission mode', 'Workspace write']],
    prompt: 'Implement the following plan with tests. Do not commit or push.\n\n{{ steps.plan.outputs.plan.content }}',
    output: 'Added cursor pagination to GET /projects and covered the boundary cases in tests.\n\nUpdated  projects/handler.go\nAdded    projects/pagination_test.go',
    duration: '2m 36s',
  },
  {
    name: 'Run tests', tool: 'Command', description: 'go test -v ./...',
    fields: [['Executable', 'go'], ['Arguments', 'test   -v   ./...'], ['Accepted exit codes', '0'], ['Working directory', 'Project root']],
    output: '--- PASS: TestPagination (0.01s)\n--- PASS: TestInvalidCursor (0.00s)\nPASS\nok    atlas-api/projects',
    duration: '9s', artifact: 'tests.txt',
  },
  {
    name: 'Review changes', tool: 'Claude', description: 'Claude Code',
    fields: [['Profile', 'Read only'], ['Permission mode', 'Read only']],
    prompt: 'Review the workspace changes against the plan. Do not edit files. Identify blocking issues and missing tests.\n\nPlan: {{ steps.plan.outputs.plan.content }}\nTest output: {{ steps.test.outputs.results.content }}',
    output: 'No blocking issues found. The tests cover invalid cursors and the final page.',
    artifact: 'review.md', duration: '55s',
  },
  {
    name: 'Approve summary', tool: 'Approval', description: 'Manual decision',
    fields: [['Action', 'Show the local diff summary'], ['Target', 'Show diff summary'], ['Reason', 'Inspect the test result and review before finishing.'], ['Evidence', 'tests.txt, review.md']],
  },
  {
    name: 'Show diff summary', tool: 'Command', description: 'git diff --stat',
    fields: [['Executable', 'git'], ['Arguments', 'diff   --stat'], ['Accepted exit codes', '0'], ['Working directory', 'Project root']],
  },
]
