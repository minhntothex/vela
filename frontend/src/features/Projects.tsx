import { useState } from 'react'
import * as api from '../bindings/github.com/minhntothex/vela/internal/app/management'
import type { Profile, Project } from '../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../components/Icon'
import { LoadFailed, LoadState, useLoad } from '../components/LoadState'
import { useFocusNext } from '../components/navigation'
import { Skeleton } from '../components/Skeleton'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Select } from '../components/ui/select'
import { Textarea } from '../components/ui/textarea'
import { at, go, useRoute } from '../route'
import { actions, column, Environment, Folder, formFields, grow, line, note, PROJECTS_CHANGED, refs, Remove, Section, useAction } from './shared'

async function projects() {
  const [list, active] = await Promise.all([api.ListProjects(), api.ActiveProject()])
  return { list: list ?? [], active }
}

export function RecentProjects({ open }: { open: () => void }) {
  const { data } = useLoad(projects, PROJECTS_CHANGED)
  return <>{data?.list.length ? data.list.slice(-3).reverse().map(p =>
    <button type="button" key={p.id} onClick={open}
      className="m-0 flex min-h-[52px] w-full items-center justify-start gap-3 rounded-none border-b border-border px-1 py-[7px] text-left font-normal text-foreground hover:enabled:bg-muted">
      <strong className="block min-w-0 flex-1 truncate font-[550]" title={p.name}>{p.name}</strong>
      <small className="block max-w-[55%] truncate" title={p.id === data.active ? undefined : p.workingDirectory}>{p.id === data.active ? 'Active' : p.workingDirectory}</small>
      <Icon name="right" size={14} /></button>) :
    <Button type="button" variant="link" className="mt-2" onClick={open}>Manage projects</Button>}</>
}

const blankProject: Project = { id: '', name: '', root: '', workingDirectory: '.', defaultProfileId: '', environmentRefs: [], contextFiles: {} }

function ProjectForm({ project, profiles, close, save }: {
  project: Project; profiles: Profile[]; close: () => void; save: (project: Project) => Promise<void>
}) {
  const [root, setRoot] = useState(project.root)
  const { busy, run, notice } = useAction()
  return <form className="mb-2" onSubmit={event => {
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
      const saved = await api.SaveProject({ ...project, root, name: data.name.trim(), workingDirectory: data.dir,
        defaultProfileId: data.profile, environmentRefs: refs(data.env), contextFiles })
      await save(saved)
    }, 'Check the name, folder, relative paths, context entries and variable names.')
  }}>
    <Section title={project.id ? 'Edit project' : 'Add project'} />
    <div className={formFields}>
      <Label className="col-span-full">Project name<Input required autoFocus name="name" defaultValue={project.name} /></Label>
      <Folder label="Project folder" value={root} update={setRoot} />
      <Label>Working directory<Input name="dir" defaultValue={project.workingDirectory} /></Label>
      <Label>Default profile<Select name="profile" defaultValue={project.defaultProfileId}>
        <option value="">No default</option>{profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
      </Select></Label>
      <Label className="col-span-full">Context files<Textarea name="context" rows={3} placeholder="rules=docs/rules.md"
        defaultValue={Object.entries(project.contextFiles ?? {}).map(([k, v]) => k + '=' + v).join('\n')} />
        <small>One name=relative/path per line, relative to the working directory.</small></Label>
      <Environment names={project.environmentRefs} />
      {notice}
      <div className={actions}><Button type="button" variant="outline" disabled={busy} onClick={close}>Cancel</Button>
        <Button disabled={busy || !root}>Save and select</Button></div>
    </div>
  </form>
}

async function projectData() {
  const [data, profiles, prefs] = await Promise.all([projects(), api.ListProfiles(), api.Settings()])
  return { ...data, profiles: profiles ?? [], defaultRoot: prefs.defaultWorkspace }
}

// The list, or at `#/projects/new` and `#/projects/:id` the form of one project.
export function Projects() {
  const { id } = useRoute()
  const query = useLoad(projectData, PROJECTS_CHANGED)
  const focusNext = useFocusNext()
  const { busy, run, notice } = useAction()
  // A save that ends after the user left the form must not bring them back.
  const close = () => { if (at('Projects', id)) go('Projects') }
  const back = <Button type="button" variant="link" data-page-start onClick={() => go('Projects')}>Back to projects</Button>

  if (id) return <div className={column}>
    <LoadState query={query} name="the project" skeleton={<Skeleton shape="lines" count={6} />} back={back}>
      {data => {
        const project = id === 'new' ? { ...blankProject, root: data.defaultRoot } : data.list.find(p => p.id === id)
        if (!project) return <LoadFailed name="the project" refresh={query.refresh} back={back} />
        return <ProjectForm key={id} project={project} profiles={data.profiles} close={close}
          save={async saved => {
            await run(async () => { await api.SelectProject(saved.id) }, 'Project saved. Select it from the list.')
            window.dispatchEvent(new Event(PROJECTS_CHANGED))
            close()
          }} />
      }}
    </LoadState>
    {notice}
  </div>

  return <div className={column}>
    <Section title="Local workspaces">
      {query.data && <Button type="button" data-row="projects/new" onClick={() => go('Projects', 'new')}>Add project</Button>}
    </Section>
    <p className={note + ' border-b border-border px-1 py-2'}>Removing a project leaves its files on disk.</p>
    {notice}
    <LoadState query={query} name="projects" skeleton={<Skeleton />}
      empty={data => !data.list.length && 'Add a project to run workflows in it.'}>
      {data => data.list.map(p => <article key={p.id} className={line}>
        <div className={grow}>
          <strong className="block truncate font-[550]" title={p.name}>{p.name}</strong>
          <small className="block truncate font-mono" title={p.root}>{p.root}</small>
        </div>
        {p.id === data.active ? <span className="flex items-center gap-1 text-xs font-[550] text-success"><Icon name="check" size={14} />Active</span> :
          <Button type="button" variant="outline" disabled={busy} onClick={() => run(async () => {
            await api.SelectProject(p.id)
            window.dispatchEvent(new Event(PROJECTS_CHANGED))
          }, 'Could not select project.')}>Select</Button>}
        <Button type="button" variant="outline" data-row={'projects/' + p.id} disabled={busy} onClick={() => go('Projects', p.id)}>Edit</Button>
        <Remove name={p.name} disabled={busy} remove={() => {
          focusNext('.management [data-row="projects/new"]')
          void run(async () => {
            await api.RemoveProject(p.id)
            window.dispatchEvent(new Event(PROJECTS_CHANGED))
          }, 'Could not remove project.')
        }} />
      </article>)}
    </LoadState>
  </div>
}
