import { useEffect, useState } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import type { GitIdentity } from '../bindings/github.com/minhntothex/vela/internal/app/models'
import type { CommitIdentity, Profile, Project } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { LoadFailed, LoadState, useLoad } from '../components/LoadState'
import { useFocusNext } from '../components/navigation'
import { ProjectIcon } from '../components/ProjectIcon'
import { Skeleton } from '../components/Skeleton'
import { Button, flush } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Select } from '../components/ui/select'
import { Textarea } from '../components/ui/textarea'
import { cn } from '../lib/utils'
import { at, go, useRoute } from '../route'
import { skeletonInPanel } from './executions/RunRow'
import { actions, box, column, Environment, explanation, firstTitle, Folder, formFields, grow, listPanel, lonePanel, note, PROJECTS_CHANGED, refs, Remove, Row, RowName, seam, Section, toggle, useAction } from './shared'

async function projects() { return (await api.ListProjects()) ?? [] }

// The last three on Overview, each opening its project. `open` leads to the list.
export function RecentProjects({ projects, open }: { projects: Project[]; open: () => void }) {
  if (!projects.length) return <div className="flex px-4 py-2"><Button type="button" variant="link" className={flush} onClick={open}>Manage projects</Button></div>
  return projects.slice(-3).reverse().map(p =>
    <button type="button" key={p.id} onClick={() => go('Projects', p.id)}
      className="m-0 flex min-h-[52px] w-full items-center justify-start gap-3 rounded-none border-b border-border px-4 py-2 text-left font-normal text-foreground last:border-b-0 hover:enabled:bg-foreground/4 focus-visible:-outline-offset-2">
      <ProjectIcon projectID={p.id} />
      <span className="min-w-0 flex-1">
        <strong className="block truncate text-[14px] font-medium" title={p.name}>{p.name}</strong>
        <small className="block truncate font-mono" title={p.root}>{p.root}</small>
      </span>
      <Icon name="right" size={14} /></button>)
}

const blankProject: Project = { id: '', name: '', root: '', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} }

type IdentityList = { items: CommitIdentity[]; failed: boolean }
type GitLookup = { status: 'loading' } | { status: 'ok'; value: GitIdentity } | { status: 'error' }

function ProjectForm({ project, profiles, identities, close }: {
  project: Project
  profiles: Profile[]
  identities: IdentityList
  close: () => void
}) {
  const [root, setRoot] = useState(project.root)
  const [identityId, setIdentityId] = useState(project.commitIdentityId ?? '')
  const [worktreeByDefault, setWorktreeByDefault] = useState(Boolean(project.worktreeByDefault))
  const [gitLookup, setGitLookup] = useState<GitLookup>({ status: 'loading' })
  const { busy, run, notice } = useAction()

  useEffect(() => {
    if (!project.id || identityId !== '') return
    let cancelled = false
    setGitLookup({ status: 'loading' })
    api.ProjectGitIdentity(project.id).then(
      value => { if (!cancelled) setGitLookup({ status: 'ok', value }) },
      () => { if (!cancelled) setGitLookup({ status: 'error' }) },
    )
    return () => { cancelled = true }
  }, [project.id, identityId])

  const missingChosen = Boolean(identityId) && !identities.items.some(item => item.id === identityId)

  return <form className={firstTitle} onSubmit={event => {
    event.preventDefault()
    const data = Object.fromEntries(new FormData(event.currentTarget)) as Record<string, string>
    run(async () => {
      const entries = data.context.split('\n').filter(row => row.trim()).map(row => {
        const i = row.indexOf('=')
        if (i < 1) throw Error()
        return [row.slice(0, i).trim(), row.slice(i + 1).trim()]
      })
      const contextFiles = Object.fromEntries(entries)
      if (Object.keys(contextFiles).length !== entries.length) throw Error()
      await api.SaveProject({ ...project, root, name: data.name.trim(), workingDirectory: data.dir,
        defaultProfileId: data.profile, commitIdentityId: identityId || undefined,
        worktreeByDefault: worktreeByDefault || undefined, environmentRefs: refs(data.env), contextFiles })
      window.dispatchEvent(new Event(PROJECTS_CHANGED))
      close()
    }, 'Check the name, folder, relative paths, context entries and variable names.')
  }}>
    <Section title={project.id
      ? <span className="flex items-center gap-2 text-[19px]" title={project.name}><ProjectIcon projectID={project.id} /><span className="min-w-0 truncate">{project.name}</span></span>
      : <span className="text-[19px]">New project</span>} />
    <div className={formFields}>
      <Label className="col-span-full">Project name<Input required autoFocus name="name" defaultValue={project.name} /></Label>
      <Folder label="Project folder" value={root} update={setRoot} />
      <Label>Working directory<Input className="font-mono text-xs" name="dir" defaultValue={project.workingDirectory} /></Label>
      <Label>Default profile<Select name="profile" defaultValue={project.defaultProfileId}>
        <option value="">No default</option>{profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </Select></Label>
      <Label className="col-span-full">Commit identity<Select name="identity" value={identityId} onChange={e => setIdentityId(e.target.value)}>
        <option value="">What Git uses</option>
        {missingChosen && <option value={identityId}>{identities.failed ? 'Current identity (list unavailable)' : 'Current identity'}</option>}
        {identities.items.map(item => <option key={item.id} value={item.id}>{`${item.name} <${item.email}>`}</option>)}
      </Select>
      {identities.failed && <small>Could not load commit identities.</small>}
      {project.id && identityId === '' && gitLookup.status === 'ok' && <small>
        {gitLookup.value.found
          ? `Git uses ${gitLookup.value.name} <${gitLookup.value.email}> here.`
          : 'Git has no name and email here. Set them in Git or choose an identity.'}
      </small>}
      {project.id && identityId === '' && gitLookup.status === 'error' && <small>Could not read Git&apos;s name and email.</small>}
      </Label>
      <div className="col-span-full">
        <Label className={toggle}>
          <input type="checkbox" className={box} checked={worktreeByDefault}
            aria-describedby="project-worktree-note"
            onChange={e => setWorktreeByDefault(e.target.checked)} />
          Start runs in their own Git worktree
        </Label>
        <small id="project-worktree-note" className={explanation}>
          The run dialog can change it for each run. Needs a Git repository.
        </small>
      </div>
      <hr className={seam} />
      <Label className="col-span-full">Context files<Textarea name="context" rows={3} placeholder="rules=docs/rules.md"
        defaultValue={Object.entries(project.contextFiles ?? {}).map(([k, v]) => k + '=' + v).join('\n')} />
        <small>One name=relative/path per line, relative to the working directory.</small></Label>
      <Environment names={project.environmentRefs} />
      {notice}
      <div className={actions}><Button type="button" variant="outline" disabled={busy} onClick={close}>Cancel</Button>
        <Button disabled={busy || !root} aria-busy={busy || undefined}>Save project</Button></div>
    </div>
  </form>
}

function ProjectRow({ project, removing }: { project: Project; removing: () => void }) {
  const { busy, run, notice } = useAction()
  return <Row>
    <ProjectIcon projectID={project.id} />
    <div className={grow}>
      <RowName name={project.name} detail={project.root} row={'projects/' + project.id} disabled={busy} open={() => go('Projects', project.id)} />
      <small className="block truncate font-mono">{project.root}</small>
    </div>
    <Remove name={project.name} busy={busy} remove={() => {
      removing()
      void run(async () => {
        await api.RemoveProject(project.id)
        window.dispatchEvent(new Event(PROJECTS_CHANGED))
      }, 'Could not remove project.')
    }} />
    {notice && <div className="basis-full">{notice}</div>}
  </Row>
}

async function projectData() {
  const [list, profiles, prefs, identities] = await Promise.all([
    projects(),
    api.ListProfiles(),
    api.Settings(),
    api.ListCommitIdentities().then(
      items => ({ items: items ?? [], failed: false }),
      () => ({ items: [] as CommitIdentity[], failed: true }),
    ),
  ])
  return { list, profiles: profiles ?? [], defaultRoot: prefs.defaultWorkspace, identities }
}

// The list, or at `#/projects/new` and `#/projects/:id` the form of one project.
export function Projects() {
  const { id } = useRoute()
  const query = useLoad(projectData, PROJECTS_CHANGED)
  const focusNext = useFocusNext()
  // A save that ends after the user left the form must not bring them back.
  const close = () => { if (at('Projects', id)) go('Projects') }
  const back = <Button type="button" variant="link" data-page-start onClick={() => go('Projects')}>Back to projects</Button>

  if (id) return <div className={cn(column, lonePanel, '[&>div]:mt-1')}>
    <LoadState query={query} name="the project" skeleton={<Skeleton shape="lines" count={6} />} back={back}>
      {data => {
        const project = id === 'new' ? { ...blankProject, root: data.defaultRoot } : data.list.find(p => p.id === id)
        if (!project) return <LoadFailed name="the project" refresh={query.refresh} back={back} />
        return <ProjectForm key={id} project={project} profiles={data.profiles} identities={data.identities} close={close} />
      }}
    </LoadState>
  </div>

  return <div className={cn(column, firstTitle)}>
    <Section title="Local workspaces">
      {query.data && <Button type="button" data-row="projects/new" onClick={() => go('Projects', 'new')}>Add project</Button>}
    </Section>
    <p className={note + ' mb-2'}>Removing a project leaves its files on disk.</p>
    <div className={cn(listPanel, skeletonInPanel)}>
      <LoadState query={query} name="projects" skeleton={<Skeleton />}
        empty={data => !data.list.length && 'Add a project to run workflows in it.'}>
        {data => data.list.map(p => <ProjectRow key={p.id} project={p}
          removing={() => focusNext('.management [data-row="projects/new"]')} />)}
      </LoadState>
    </div>
  </div>
}
