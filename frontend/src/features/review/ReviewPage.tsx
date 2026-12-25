import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { GetRunSnapshot } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import { PrepareChange } from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { ChangeReview } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { LoadState, useLoad } from '../../components/LoadState'
import { useFocusBack } from '../../components/navigation'
import { PageHeader } from '../../components/PageHeader'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { go } from '../../route'
import { facts, note, panel, Section } from '../shared'
import { ApprovalForm, type PublishOutcome } from './ApprovalForm'
import { FileRow } from './FileRow'

// Serialize PrepareChange so overlapping effects (such as React StrictMode in development)
// cannot overwrite the backend's active token out of order.
let prepareQueue: Promise<unknown> = Promise.resolve()
function prepareSerialized(runId: string): Promise<ChangeReview> {
  const next = prepareQueue.then(() => PrepareChange(runId))
  prepareQueue = next.catch(() => {})
  return next
}

function defaultIdentity(review: ChangeReview): string {
  if (review.identity.source === 'project' && review.identity.id) return 'id:' + review.identity.id
  if (review.identity.source === 'git') return 'git'
  return ''
}

function pushResultLabel(result: string): string {
  if (result === 'pushed') return 'Pushed'
  if (result === 'unknown') return 'Not known'
  return 'Failed'
}

function firstLine(message: string): string {
  return message.split(/\r?\n/)[0] ?? ''
}

function ResultBanner({ outcome }: { outcome: PublishOutcome }) {
  const box = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => box.current?.focus(), [outcome])
  if (outcome.kind === 'commit') {
    const { branch, remote, result } = outcome
    return <div ref={box} className="block rounded-xl border border-border bg-card px-4 py-3 text-[13px] before:hidden" role="status" tabIndex={-1}>
      <p className="m-0 font-medium">
        Committed <span className="font-mono">{result.commit.slice(0, 7)}</span> on <span className="font-mono">{branch}</span>.
      </p>
      {remote && (
        result.pushed ? (
          <p className="mt-1 mb-0">Pushed to <span className="font-mono">{remote}</span>.</p>
        ) : result.pushResult === 'unknown' ? (
          <p className="mt-1 mb-0 text-warning">
            Push result is not known. {result.pushMessage || 'It may have arrived on the remote; pushing again is safe.'}
          </p>
        ) : (
          <p className="mt-1 mb-0 text-destructive">
            Push failed. {result.pushMessage}
          </p>
        )
      )}
      {result.indexNotice && <p className="mt-1 mb-0 text-warning">{result.indexNotice}</p>}
      {result.recordError && <p className="mt-1 mb-0 text-destructive">{result.recordError}</p>}
    </div>
  }
  const { result } = outcome
  return <div ref={box} className="block rounded-xl border border-border bg-card px-4 py-3 text-[13px] before:hidden" role="status" tabIndex={-1}>
    {result.pushed ? (
      <p className="m-0 font-medium">
        Pushed <span className="font-mono">{result.commit.slice(0, 7)}</span> to <span className="font-mono">{result.remote}</span>.
      </p>
    ) : result.result === 'unknown' ? (
      <p className="m-0 text-warning">
        Push result is not known for <span className="font-mono">{result.commit.slice(0, 7)}</span> to{' '}
        <span className="font-mono">{result.remote}</span>. {result.message || 'It may have arrived on the remote; pushing again is safe.'}
      </p>
    ) : (
      <p className="m-0 text-destructive">
        Push failed for <span className="font-mono">{result.commit.slice(0, 7)}</span> to{' '}
        <span className="font-mono">{result.remote}</span>. {result.message}
      </p>
    )}
  </div>
}

export function ReviewPage({ runId }: { runId: string }) {
  const read = useCallback(() => prepareSerialized(runId), [runId])
  const query = useLoad(read)
  const focusBack = useFocusBack(Boolean(query.loading))
  const refreshButton = useRef<HTMLButtonElement>(null)

  const [workflowName, setWorkflowName] = useState('')
  const [message, setMessage] = useState('')
  const [identityChoice, setIdentityChoice] = useState('')
  const [remote, setRemote] = useState('')
  const [outcome, setOutcome] = useState<PublishOutcome | null>(null)
  const initializedRef = useRef(false)

  useEffect(() => {
    let active = true
    void GetRunSnapshot(runId).then(
      detail => { if (active && detail?.workflowName) setWorkflowName(detail.workflowName) },
      () => {},
    )
    return () => { active = false }
  }, [runId])

  // Preserve chosen identity and remote across refreshes as long as they still exist.
  useEffect(() => {
    const review = query.data
    if (!review) return
    if (!initializedRef.current) {
      initializedRef.current = true
      setIdentityChoice(defaultIdentity(review))
      setRemote('')
      return
    }
    setIdentityChoice(prev => {
      if (prev === 'git' && review.gitIdentity) return prev
      if (prev.startsWith('id:') && (review.identities ?? []).some(item => item.id === prev.slice(3))) return prev
      return defaultIdentity(review)
    })
    setRemote(prev => {
      if (!prev) return ''
      const match = (review.remotes ?? []).find(item => item.name === prev && item.canPush)
      return match ? prev : ''
    })
  }, [query.data])

  function handleRefresh() {
    focusBack(refreshButton.current)
    query.refresh()
  }

  function handleOutcome(next: PublishOutcome) {
    setOutcome(next)
    if (next.kind === 'commit') setMessage('')
    query.refresh()
  }

  const review = query.data
  const files = review?.files ?? []
  const totalAdded = files.reduce((sum, f) => sum + (f.added ?? 0), 0)
  const totalRemoved = files.reduce((sum, f) => sum + (f.removed ?? 0), 0)
  const recordedCommits = review?.recordedCommits ?? []
  const recordedPushes = review?.recordedPushes ?? []
  const recordedHashes = new Set(recordedCommits.map(c => c.commitHash))
  const stepCommits = (review?.commits ?? []).filter(c => !recordedHashes.has(c.hash))
  const stepCommitsExtra = Math.max(0, (review?.commitsTotal ?? 0) - (review?.commits?.length ?? 0))
  const nothingToCommit = Boolean(review && review.unchanged && (review.commitsTotal ?? 0) === 0)

  return <>
    <div className="flex-none">
      <PageHeader>
        <Button variant="link" data-back onClick={() => go('Executions', runId)}>← Run</Button>
      </PageHeader>
      <PageHeader className="pt-1 narrow:pt-1">
        <h2>Review changes</h2>
        {workflowName && <span className="min-w-0 wrap-anywhere">{workflowName}</span>}
        <Button
          ref={refreshButton}
          type="button"
          variant="ghost"
          className="text-muted-foreground"
          disabled={query.loading}
          aria-busy={query.loading || undefined}
          onClick={handleRefresh}
        >
          Refresh
        </Button>
      </PageHeader>
    </div>
    <section className="page scroll" aria-label="Review changes">
      <LoadState
        query={query}
        name="the change review"
        skeleton={<div className={panel + ' px-4 py-3'}><Skeleton shape="lines" count={5} /></div>}
      >
        {data => <div className="flex max-w-[960px] flex-col">
          <div className={panel}>
            <dl className={facts}>
              <div>
                <dt>Branch</dt>
                <dd className="break-all font-mono">{data.branch}</dd>
              </div>
              <div>
                <dt>Base commit</dt>
                <dd className="font-mono" title={data.base}>{data.base.slice(0, 7)}</dd>
              </div>
            </dl>
          </div>

          {outcome && <div className="mt-4"><ResultBanner outcome={outcome} /></div>}

          {(recordedCommits.length > 0 || recordedPushes.length > 0) && <>
            <Section title="Published by Vela" />
            <div className={panel + ' divide-y divide-border text-xs'}>
              {recordedCommits.map(c => (
                <div key={c.commitHash + c.createdAt} className="flex flex-col gap-0.5 px-4 py-2.5">
                  <div className="flex flex-wrap items-baseline gap-x-2">
                    <span className="font-mono font-medium" title={c.commitHash}>{c.commitHash.slice(0, 7)}</span>
                    <span className="font-medium text-foreground">{firstLine(c.message)}</span>
                  </div>
                  <div className="flex flex-wrap gap-x-2 text-muted-foreground">
                    <span>{c.name} &lt;{c.email}&gt;</span>
                    <span>·</span>
                    <span className="font-mono">{new Date(c.createdAt).toLocaleString()}</span>
                  </div>
                </div>
              ))}
              {recordedPushes.map((p, i) => (
                <div key={p.commitHash + p.remote + p.createdAt + i} className="flex flex-col gap-0.5 px-4 py-2.5">
                  <div className="flex flex-wrap items-baseline gap-x-2">
                    <span className="font-mono font-medium" title={p.commitHash}>{p.commitHash.slice(0, 7)}</span>
                    <span>→</span>
                    <span className="font-mono">{p.remote}</span>
                    <span className={p.result === 'pushed' ? 'font-medium text-success' : p.result === 'unknown' ? 'font-medium text-warning' : 'font-medium text-destructive'}>
                      {pushResultLabel(p.result)}
                    </span>
                  </div>
                  {p.result === 'unknown' && (
                    <p className="m-0 text-muted-foreground">
                      It may have arrived on the remote; pushing again is safe.
                    </p>
                  )}
                </div>
              ))}
            </div>
          </>}

          {stepCommits.length > 0 && <>
            <Section title="Commits made by steps" />
            <p className={note + ' mb-2'}>Vela did not make these commits.</p>
            <div className={panel + ' divide-y divide-border text-xs'}>
              {stepCommits.map(c => (
                <div key={c.hash} className="flex flex-col gap-0.5 px-4 py-2.5">
                  <div className="flex flex-wrap items-baseline gap-x-2">
                    <span className="font-mono font-medium" title={c.hash}>{c.hash.slice(0, 7)}</span>
                    <span className="font-medium text-foreground">{c.subject}</span>
                  </div>
                  <div className="text-muted-foreground">{c.name} &lt;{c.email}&gt;</div>
                </div>
              ))}
              {stepCommitsExtra > 0 && (
                <div className="px-4 py-2 text-muted-foreground">(+{stepCommitsExtra} more)</div>
              )}
            </div>
          </>}

          {nothingToCommit ? (
            <div className={panel + ' mt-4 px-4 py-4 text-[13px] text-muted-foreground'}>
              There is nothing to commit.
            </div>
          ) : (
            <>
              {data.filesTotal > 0 && <Section title={`Changes · ${data.filesTotal} ${data.filesTotal === 1 ? 'file' : 'files'} (+${totalAdded} −${totalRemoved})`} />}
              {files.length > 0 && (
                <div className={panel}>
                  {files.map(file => (
                    <FileRow key={`${data.token}:${file.path}`} token={data.token} file={file} />
                  ))}
                </div>
              )}

              <ApprovalForm
                review={data}
                message={message}
                setMessage={setMessage}
                identityChoice={identityChoice}
                setIdentityChoice={setIdentityChoice}
                remote={remote}
                setRemote={setRemote}
                onOutcome={handleOutcome}
                onRefresh={handleRefresh}
              />
            </>
          )}
        </div>}
      </LoadState>
    </section>
  </>
}
