import { useState, type RefObject } from 'react'
import { RemoveWorktree, ShowWorktree } from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import { Status, type RunDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Icon } from '../../components/Icon'
import { useFocusNext } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { Button } from '../../components/ui/button'
import { goReview } from '../../route'
import { safeBackendReason } from '../workflows/safeBackendReason'

const ENDED = new Set<Status>([
  Status.Completed,
  Status.Failed,
  Status.Cancelled,
])

function publishedLines(detail: RunDetail): string[] {
  const lines: string[] = []
  for (const c of detail.commits ?? []) {
    lines.push(`Committed ${c.commitHash.slice(0, 7)}`)
  }
  for (const p of detail.pushes ?? []) {
    const hash = p.commitHash.slice(0, 7)
    if (p.result === 'pushed') lines.push(`Pushed ${hash} to ${p.remote}`)
    else if (p.result === 'unknown') lines.push(`Push of ${hash} to ${p.remote} — result not known`)
    else lines.push(`Push of ${hash} to ${p.remote} failed`)
  }
  return lines
}

export function WorktreeFact({
  detail,
  open,
  triggerRef,
  onToggle,
}: {
  detail: RunDetail
  open: boolean
  triggerRef: RefObject<HTMLButtonElement | null>
  onToggle: () => void
}) {
  const worktree = detail.worktree
  if (!worktree) return null
  const records = publishedLines(detail)
  if (worktree.missing) {
    if (records.length > 0) {
      return <button
        ref={triggerRef}
        type="button"
        className="inline-flex min-w-[9ch] max-w-[30ch] shrink-[10] items-center gap-1 rounded px-1 py-0.5 text-xs text-foreground hover:bg-foreground/6 focus-visible:outline-2"
        aria-expanded={open}
        aria-controls="em-worktree-panel"
        title={`Worktree removed · ${worktree.branch}`}
        onClick={onToggle}
      >
        <span className="flex-none">Worktree removed</span>
        <span className="narrow:hidden" aria-hidden="true">·</span>
        <span className="truncate font-mono narrow:hidden">{worktree.branch}</span>
        <Icon name={open ? 'up' : 'down'} size={12} />
      </button>
    }
    return <small className="inline-flex flex-none items-center gap-1" title={worktree.branch}>
      <span className="flex-none">Worktree removed</span>
      <span className="narrow:hidden" aria-hidden="true">·</span>
      <span className="font-mono narrow:hidden">{worktree.branch}</span>
    </small>
  }
  return <button
    ref={triggerRef}
    type="button"
    className="inline-flex min-w-[9ch] max-w-[26ch] shrink-[10] items-center gap-1 rounded px-1 py-0.5 font-mono text-xs text-foreground hover:bg-foreground/6 focus-visible:outline-2"
    aria-expanded={open}
    aria-controls="em-worktree-panel"
    title={worktree.branch}
    onClick={onToggle}
  >
    <span className="truncate">{worktree.branch}</span>
    <Icon name={open ? 'up' : 'down'} size={12} />
  </button>
}

export function WorktreePanel({
  detail,
  open,
  onClose,
  onRunChanged,
}: {
  detail: RunDetail
  open: boolean
  onClose: (returnFocus?: boolean) => void
  onRunChanged: () => void
}) {
  const [removing, setRemoving] = useState(false)
  const [error, setError] = useState('')
  const [removedNotice, setRemovedNotice] = useState('')
  const focusNext = useFocusNext()

  const worktree = detail.worktree
  if (!worktree) return null

  const canAct = ENDED.has(detail.status)
  const records = publishedLines(detail)

  async function handleShow() {
    setError('')
    try {
      await ShowWorktree(detail.runId)
    } catch (err) {
      setError(safeBackendReason(err) ?? 'Could not open the worktree in Finder.')
    }
  }

  async function handleRemove() {
    if (removing) return
    // The button is disabled while the question is open, and a disabled button loses the focus.
    const button = document.activeElement
    setRemoving(true)
    setError('')
    try {
      const res = await RemoveWorktree(detail.runId)
      const message = res.branchKept
        ? `Worktree removed. Branch ${res.branch} was kept.`
        : `Worktree removed. Branch ${res.branch} was removed because it had no commits of its own.`
      setRemovedNotice(message)
      focusNext('.em-worktree-notice', button)
      onClose(false)
      onRunChanged()
    } catch (err) {
      const reason = safeBackendReason(err)
      if (reason === 'Confirmation was cancelled.') return
      setError(reason ?? 'The worktree could not be removed.')
    } finally {
      setRemoving(false)
    }
  }

  if (worktree.missing) {
    if (!removedNotice && (!open || records.length === 0)) return null
    return <>
      {removedNotice && (
        <div className="em-worktree-notice flex flex-none items-center px-4 py-2.5 text-[13px] text-foreground before:hidden max-[701px]:py-2" role="status" tabIndex={-1}>
          {removedNotice}
        </div>
      )}
      {open && records.length > 0 && (
        <section
          id="em-worktree-panel"
          aria-label="Worktree"
          className="flex flex-none flex-col items-start gap-1 px-4 py-3 text-xs max-[701px]:py-2"
          onKeyDown={event => {
            if (event.key === 'Escape') {
              event.preventDefault()
              onClose(true)
            }
          }}
        >
          <ul className="m-0 list-none space-y-1 p-0 font-mono">
            {records.map((line, i) => <li key={i}>{line}</li>)}
          </ul>
        </section>
      )}
    </>
  }

  if (!open) {
    if (!removedNotice) return null
    return <div className="em-worktree-notice flex flex-none items-center px-4 py-2.5 text-[13px] text-foreground before:hidden max-[701px]:py-2" role="status" tabIndex={-1}>
      {removedNotice}
    </div>
  }

  return <section
    id="em-worktree-panel"
    aria-label="Worktree"
    className="flex flex-none flex-col items-start gap-2.5 px-4 py-3 text-[13px] max-[701px]:py-2"
    onKeyDown={event => {
      if (event.key === 'Escape') {
        event.preventDefault()
        onClose(true)
      }
    }}
  >
    <dl className="grid w-full grid-cols-[minmax(80px,auto)_minmax(0,1fr)] gap-x-4 gap-y-1 text-xs">
      <dt className="text-muted-foreground">Folder</dt>
      <dd className="truncate font-mono" title={worktree.folder}>{worktree.folder}</dd>
      <dt className="text-muted-foreground">Base commit</dt>
      <dd className="font-mono" title={worktree.base}>{worktree.base.slice(0, 7)}</dd>
    </dl>
    {records.length > 0 && (
      <ul className="m-0 list-none space-y-1 p-0 font-mono text-xs text-muted-foreground">
        {records.map((line, i) => <li key={i}>{line}</li>)}
      </ul>
    )}
    <div className="flex flex-wrap items-center gap-2">
      {canAct && <Button
        type="button"
        variant="outline"
        data-row={'review/' + detail.runId}
        disabled={removing}
        onClick={() => goReview(detail.runId)}
      >
        Review changes
      </Button>}
      <Button type="button" variant="outline" disabled={removing} onClick={() => void handleShow()}>
        Show in Finder
      </Button>
      {canAct && <Button
        type="button"
        variant="destructive"
        disabled={removing}
        aria-busy={removing || undefined}
        onClick={() => void handleRemove()}
      >
        Remove worktree
      </Button>}
    </div>
    {error && <Notice>{error}</Notice>}
  </section>
}
