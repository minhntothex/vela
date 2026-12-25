import { useCallback, useId, useState } from 'react'
import { ChangeFile } from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { ChangeFileItem } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Icon } from '../../components/Icon'
import { LoadState, useLoad } from '../../components/LoadState'
import { Skeleton } from '../../components/Skeleton'
import { LineView } from '../compare/LineView'

const KINDS: Record<string, string> = {
  added: 'Added',
  deleted: 'Deleted',
  modified: 'Modified',
  renamed: 'Renamed',
  type: 'Type changed',
  type_changed: 'Type changed',
}

const bytes = (n: number) => n.toLocaleString() + ' bytes'

function modeNote(oldMode: string, newMode: string): string {
  if (!oldMode || !newMode || oldMode === newMode || oldMode === '000000' || newMode === '000000') return ''
  if (oldMode === '100644' && newMode === '100755') return 'Now executable'
  if (oldMode === '100755' && newMode === '100644') return 'No longer executable'
  return `${oldMode} → ${newMode}`
}

function hunkHeading(oldStart: number, newStart: number): string {
  if (oldStart === newStart || oldStart === 0) return `Line ${newStart}`
  if (newStart === 0) return `Line ${oldStart}`
  return `Line ${oldStart} → ${newStart}`
}

function FileDiffBody({ token, path }: { token: string; path: string }) {
  const read = useCallback(() => ChangeFile(token, path), [token, path])
  const query = useLoad(read)
  return <div className="border-t border-border bg-background/40 px-4 py-2.5">
    <LoadState query={query} name="this file's difference" skeleton={<Skeleton shape="lines" count={3} />}>
      {diff => {
        const hunks = diff.hunks ?? []
        if (!diff.binary && hunks.length === 0) {
          return <p className="m-0 text-xs text-muted-foreground">File content did not change.</p>
        }
        return <div className="flex flex-col gap-2">
          {hunks.map((hunk, i) => <div key={i} className="overflow-x-auto rounded-md border border-border bg-card">
            <div className="border-b border-border bg-muted/50 px-3 py-1 font-mono text-[11px] text-muted-foreground">
              {hunkHeading(hunk.oldStart, hunk.newStart)}
            </div>
            <LineView
              blocks={(hunk.blocks ?? []).map(b => ({ op: b.op, lines: b.lines ?? [] }))}
              whole={diff.hidden === 0}
            />
          </div>)}
          {diff.hidden > 0 && <p className="m-0 text-xs text-muted-foreground">
            {diff.hidden === 1 ? '1 more line is' : `${diff.hidden.toLocaleString()} more lines are`} not shown.
          </p>}
        </div>
      }}
    </LoadState>
  </div>
}

export function FileRow({ token, file }: { token: string; file: ChangeFileItem }) {
  const [open, setOpen] = useState(false)
  const [opened, setOpened] = useState(false)
  const id = useId()
  const label = file.oldPath ? `${file.oldPath} → ${file.path}` : file.path
  const kind = KINDS[file.kind] ?? file.kind
  const mode = modeNote(file.oldMode, file.newMode)

  const summary = <span className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-3 gap-y-1">
    <span className="min-w-0 grow basis-48">
      <span className="font-mono text-xs font-medium break-all" title={label}>{label}</span>
      <span className="ml-2 text-xs text-muted-foreground">{kind}</span>
      {mode && <span className="ml-2 text-xs text-muted-foreground">· {mode}</span>}
    </span>
    <span className="flex flex-none items-center gap-2 font-mono text-xs">
      {file.binary ? (
        <span className="text-muted-foreground">
          Binary · {bytes(file.oldSize ?? 0)} → {bytes(file.newSize ?? 0)}
        </span>
      ) : (
        <>
          <span className="text-success">+{file.added ?? 0}</span>
          <span className="text-destructive">−{file.removed ?? 0}</span>
        </>
      )}
    </span>
  </span>

  if (file.binary) {
    return <div className="relative border-b border-border px-4 py-2.5 last:border-b-0">
      <div className="flex min-h-7 items-center gap-3 pl-[26px]">
        {summary}
      </div>
    </div>
  }

  return <div className="relative border-b border-border last:border-b-0">
    <h4 className="m-0">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => { setOpen(v => !v); setOpened(true) }}
        className="m-0 flex min-h-11 w-full items-center justify-start gap-3 rounded-none px-4 py-2 text-left font-normal text-foreground hover:bg-foreground/4 focus-visible:-outline-offset-2"
      >
        <span className={'flex flex-none text-muted-foreground' + (open ? ' rotate-90' : '')}>
          <Icon name="right" size={14} />
        </span>
        {summary}
      </button>
    </h4>
    <div id={id} hidden={!open}>
      {opened && <FileDiffBody token={token} path={file.path} />}
    </div>
  </div>
}
