import type { GitIdentity, Review, Workflow, WorkflowSummary, WorkflowWarning } from '../../src/bindings/github.com/minhntothex/vela/internal/app/models'
import type { CommitIdentity, Preferences, Profile, Project } from '../../src/bindings/github.com/minhntothex/vela/internal/storage/models'
import type { Definition } from '../../src/bindings/github.com/minhntothex/vela/internal/workflow/models'
import { nextID, notSimulated, serve, world } from '../world'

function find(id: string): Workflow {
  const workflow = world.workflows.find(item => item.id === id)
  if (!workflow) throw new Error('record unavailable, changed or in use')
  return workflow
}

// Replaces the item with the same ID, or adds it under a new one.
function upsert<T extends { id: string }>(list: T[], item: T, prefix: string): T {
  const saved = { ...item, id: item.id || nextID(prefix) }
  const index = list.findIndex(other => other.id === saved.id)
  if (index < 0) list.push(saved)
  else list[index] = saved
  return saved
}

export const ListProjects = serve((): Project[] => world.projects)
export const SaveProject = serve((p: Project): Project => upsert(world.projects, p, 'project'))
export const RemoveProject = serve((id: string): void => {
  world.projects = world.projects.filter(item => item.id !== id)
})

// One made-up project has a logo and the others have none, so that both can be seen.
const logo = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">'
  + '<rect width="24" height="24" rx="6" fill="#6d4bd8"/><path d="M6 17 12 6l6 11h-3l-3-6-3 6z" fill="#fff"/></svg>'
export const ProjectLogo = serve((id: string): string =>
  id === 'atlas' ? 'data:image/svg+xml,' + encodeURIComponent(logo) : '')

export const ListProfiles = serve((): Profile[] => world.profiles)
export const SaveProfile = serve((p: Profile): Profile => upsert(world.profiles, p, 'profile'))
export const RemoveProfile = serve((id: string): void => {
  if (world.projects.some(item => item.defaultProfileId === id)) throw new Error('record unavailable, changed or in use')
  world.profiles = world.profiles.filter(item => item.id !== id)
})

function joinNames(names: string[]) {
  if (names.length === 1) return names[0]
  if (names.length === 2) return `${names[0]} and ${names[1]}`
  return `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`
}

export const ListCommitIdentities = serve((): CommitIdentity[] =>
  [...world.commitIdentities].sort((a, b) => a.name.localeCompare(b.name) || a.email.localeCompare(b.email)))
export const SaveCommitIdentity = serve((item: CommitIdentity): CommitIdentity => {
  const next = { id: item.id, name: item.name.trim(), email: item.email.trim() }
  if (!next.name || !next.email) throw new Error('Enter both a name and an email.')
  if (new TextEncoder().encode(next.name).length > 200 || new TextEncoder().encode(next.email).length > 200) {
    throw new Error('Shorten the name and email to 200 bytes or fewer.')
  }
  if (/[<>\p{Cc}]/u.test(next.name) || /[<>\p{Cc}]/u.test(next.email)) {
    throw new Error('Use single-line UTF-8 text without angle brackets or control characters.')
  }
  if (!next.email.includes('@')) throw new Error('Enter an email address containing @.')
  if (next.id && !world.commitIdentities.some(existing => existing.id === next.id)) {
    throw new Error('This identity no longer exists. Reopen Settings.')
  }
  if (world.commitIdentities.some(existing => existing.id !== next.id && existing.name === next.name && existing.email === next.email)) {
    throw new Error('This name and email are already in the list.')
  }
  return upsert(world.commitIdentities, next, 'identity')
})
export const RemoveCommitIdentity = serve((id: string): void => {
  const used = world.projects.filter(item => item.commitIdentityId === id).map(item => item.name)
  if (used.length) throw new Error(`Used by ${joinNames(used)}. Choose another identity there first.`)
  world.commitIdentities = world.commitIdentities.filter(item => item.id !== id)
})
export const ProjectGitIdentity = serve((projectID: string): GitIdentity =>
  world.gitIdentities.get(projectID) ?? { name: '', email: '', found: false })

export const Settings = serve((): Preferences => world.settings, true)
export const SaveSettings = serve((p: Preferences): void => { world.settings = p })

export const ListWorkflows = serve((): WorkflowSummary[] =>
  world.workflows.map(({ id, versionId, definition }) => ({ id, versionId, name: definition.Name, description: definition.Description })))
export const GetWorkflow = serve((id: string): Workflow => find(id))
export const SaveWorkflow = serve((w: Workflow): Workflow =>
  upsert(world.workflows, { ...w, versionId: nextID('version') }, 'workflow'))
export const DuplicateWorkflow = serve((id: string, name: string): Workflow => {
  const copy = structuredClone(find(id))
  copy.definition.Name = name
  return upsert(world.workflows, { ...copy, id: '', versionId: nextID('version') }, 'workflow')
})
export const RemoveWorkflow = serve((id: string, _versionID: string): void => {
  world.workflows = world.workflows.filter(item => item.id !== id)
})

// Enough YAML for the YAML view and the export: the stored keys in snake case.
function yaml(value: unknown, indent: string): string {
  const inner = indent + '  '
  if (typeof value === 'string' && value.includes('\n')) return ' |\n' + value.trimEnd().replace(/^/gm, inner)
  if (typeof value !== 'object' || value === null) return ' ' + JSON.stringify(value)
  if (Array.isArray(value)) {
    return value.map(item => '\n' + indent + '- ' + yaml(item, inner).trimStart()).join('')
  }
  return Object.entries(value)
    .filter(([, item]) => item !== null && item !== '' && item !== false && item !== 0)
    // A timeout is stored in nanoseconds and written in seconds.
    .map(([key, item]) => `\n${indent}${key.replace(/([a-z])([A-Z])/g, '$1_$2').toLowerCase()}:${
      key === 'Timeout' ? ` ${Number(item) / 1e9}s` : yaml(item, inner)}`)
    .join('')
}

export const ExportWorkflow = serve((id: string): string => yaml(find(id).definition, '').trimStart() + '\n')

export const ImportWorkflow = serve((_source: string): Workflow => notSimulated('importing YAML'))
export const SaveWorkflowYAML = serve((_id: string, _versionID: string, _source: string): Workflow => notSimulated('saving edited YAML'))
export const ValidateWorkflowYAML = serve((_source: string): void => notSimulated('checking YAML'))
export const WorkflowYAMLWarnings = serve((_source: string): WorkflowWarning[] => [])
export const ValidateWorkflow = serve((_d: Definition): void => {})
export const WorkflowWarnings = serve((_d: Definition): WorkflowWarning[] => [])

function outputsBefore(d: Definition, index: number) {
  return (d.Steps ?? []).slice(0, index).flatMap(step =>
    Object.keys(step.Outputs ?? {}).map(name => `steps.${step.ID}.outputs.${name}.content`))
}
const inputs = (d: Definition) => Object.keys(d.Inputs ?? {}).map(name => `inputs.${name}`)

export const PromptReferences = serve((d: Definition, index: number, _workflowID: string): string[] =>
  [...inputs(d), ...outputsBefore(d, index)].map(reference => `{{ ${reference} }}`))
export const ConditionReferences = serve((d: Definition, index: number, _workflowID: string): string[] =>
  [...inputs(d), ...outputsBefore(d, index)])

export const ReviewWorkflow = serve((projectID: string, id: string): Review => {
  const project = world.projects.find(item => item.id === projectID)!
  const workflow = find(id)
  return { project, workflow, workspace: project.root, digest: 'digest-' + workflow.versionId,
    trusted: world.trusted.has(projectID + ':' + workflow.versionId) }
})
export const ConfirmWorkflow = serve((projectID: string, _id: string, versionID: string, _digest: string): void => {
  world.trusted.add(projectID + ':' + versionID)
})
export const RevokeWorkflow = serve((projectID: string, versionID: string): void => { world.trusted.delete(projectID + ':' + versionID) })
