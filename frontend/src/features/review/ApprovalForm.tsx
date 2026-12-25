import { useRef, useState } from 'react'
import { CommitChange, PushChange } from '../../bindings/github.com/minhntothex/vela/internal/app/runs'
import type { ChangeReview, CommitChangeResult, PushChangeResult } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Notice } from '../../components/Notice'
import { useFocusBack } from '../../components/navigation'
import { Button } from '../../components/ui/button'
import { Label } from '../../components/ui/label'
import { Select } from '../../components/ui/select'
import { Textarea } from '../../components/ui/textarea'
import { go } from '../../route'
import { note, panel, Section } from '../shared'
import { safeBackendReason } from '../workflows/safeBackendReason'

export type PublishOutcome =
  | { kind: 'commit'; branch: string; remote: string; result: CommitChangeResult }
  | { kind: 'push'; result: PushChangeResult }

const STALE_PATTERN = /out of date|changed since|Refresh/i

export function ApprovalForm({
  review,
  message,
  setMessage,
  identityChoice,
  setIdentityChoice,
  remote,
  setRemote,
  onOutcome,
  onRefresh,
}: {
  review: ChangeReview
  message: string
  setMessage: (value: string) => void
  identityChoice: string
  setIdentityChoice: (value: string) => void
  remote: string
  setRemote: (value: string) => void
  onOutcome: (outcome: PublishOutcome) => void
  onRefresh: () => void
}) {
  const [busy, setBusy] = useState<'commit' | 'push' | ''>('')
  const [error, setError] = useState<{ message: string; stale: boolean } | null>(null)
  const focusBack = useFocusBack(busy !== '')
  const commitBtnRef = useRef<HTMLButtonElement>(null)
  const pushBtnRef = useRef<HTMLButtonElement>(null)

  const canCommitMode = !review.unchanged
  const commitsTotal = review.commitsTotal ?? 0
  const remotes = review.remotes ?? []
  const identities = review.identities ?? []
  const chosenRemote = remotes.find(item => item.name === remote && item.canPush)
  const hasAnyIdentity = Boolean(review.gitIdentity || identities.length > 0)

  const commitBlockReason = !message.trim()
    ? 'Enter a commit message.'
    : !identityChoice
      ? (hasAnyIdentity ? 'Choose a commit identity.' : 'Add a commit identity before committing.')
      : ''

  const disabledRemotes = remotes.filter(r => !r.canPush && r.pushReason)
  const unpushedTotal = chosenRemote?.unpushedBeforeBase ?? 0
  const unpushedList = chosenRemote?.unpushedCommits ?? []
  const unpushedExtra = Math.max(0, unpushedTotal - unpushedList.length)

  async function handleCommit(event: React.FormEvent) {
    event.preventDefault()
    if (busy || !canCommitMode || commitBlockReason) return
    focusBack(commitBtnRef.current)
    setBusy('commit')
    setError(null)
    const identityId = identityChoice.startsWith('id:') ? identityChoice.slice(3) : undefined
    const targetRemote = chosenRemote?.name || undefined
    try {
      const result = await CommitChange({
        token: review.token,
        message,
        ...(identityId ? { identityId } : {}),
        ...(targetRemote ? { remote: targetRemote } : {}),
      })
      setBusy('')
      onOutcome({ kind: 'commit', branch: review.branch, remote: targetRemote ?? '', result })
    } catch (err) {
      setBusy('')
      const reason = safeBackendReason(err)
      if (reason === 'Confirmation was cancelled.') return
      const text = reason ?? 'The commit could not be completed.'
      setError({ message: text, stale: STALE_PATTERN.test(text) })
    }
  }

  async function handlePush() {
    if (busy || !chosenRemote || commitsTotal === 0) return
    focusBack(pushBtnRef.current)
    setBusy('push')
    setError(null)
    try {
      const result = await PushChange({ token: review.token, remote: chosenRemote.name })
      setBusy('')
      onOutcome({ kind: 'push', result })
    } catch (err) {
      setBusy('')
      const reason = safeBackendReason(err)
      if (reason === 'Confirmation was cancelled.') return
      const text = reason ?? 'The push could not be completed.'
      setError({ message: text, stale: STALE_PATTERN.test(text) })
    }
  }

  const identityNote = identityChoice === 'git'
    ? 'From Git in this worktree.'
    : review.identity.source === 'project' && identityChoice === 'id:' + review.identity.id
      ? 'Chosen in the project.'
      : identityChoice.startsWith('id:')
        ? 'Saved commit identity.'
        : 'Choose a commit identity.'

  const pushingNow = busy === 'push' || (busy === 'commit' && Boolean(chosenRemote))

  return <section aria-label={canCommitMode ? 'Commit and push' : 'Push commits'}>
    <Section title={canCommitMode ? 'Approve and commit' : 'Push commits'} />
    <form className={panel + ' flex flex-col gap-4 px-4 py-4'} onSubmit={event => void handleCommit(event)}>
      {canCommitMode && <>
        <Label>
          Commit message
          <Textarea
            required
            rows={3}
            disabled={busy !== ''}
            value={message}
            onChange={e => setMessage(e.target.value)}
            placeholder="Describe this change"
          />
        </Label>
        <div>
          {hasAnyIdentity ? (
            <Label>
              Author
              <Select
                required
                disabled={busy !== ''}
                value={identityChoice}
                onChange={e => setIdentityChoice(e.target.value)}
              >
                {(review.identity.source === 'none' || identityChoice === '') && (
                  <option value="">Choose an identity…</option>
                )}
                {identities.map(item => (
                  <option key={item.id} value={'id:' + item.id}>
                    {`${item.name} <${item.email}>`}
                  </option>
                ))}
                {review.gitIdentity && (
                  <option value="git">
                    {`From Git: ${review.gitIdentity.name} <${review.gitIdentity.email}>`}
                  </option>
                )}
              </Select>
              <small>{identityNote}</small>
            </Label>
          ) : (
            <p className={note}>
              No commit identity is configured. Add one in{' '}
              <Button type="button" variant="link" className="h-auto p-0 align-baseline" onClick={() => go('Settings')}>
                Settings
              </Button>{' '}
              or set user.name and user.email in Git.
            </p>
          )}
        </div>
      </>}

      <Label>
        Push
        <Select disabled={busy !== ''} value={remote} onChange={e => setRemote(e.target.value)}>
          <option value="">Do not push</option>
          {remotes.map(item => (
            <option key={item.name} value={item.name} disabled={!item.canPush}>
              {`${item.name} · ${item.url}`}
            </option>
          ))}
        </Select>
      </Label>

      <div className="flex flex-col gap-1.5 text-xs text-muted-foreground empty:hidden">
        {disabledRemotes.map(item => (
          <p key={item.name} className="m-0">
            <span className="font-mono text-foreground">{item.name}</span>: {item.pushReason}
          </p>
        ))}
        {!!review.hooks?.length && (
          <p className="m-0">
            Repository hooks ({review.hooks.join(', ')}) exist and do not run.
          </p>
        )}
        {review.hasLfs && !disabledRemotes.some(item => item.pushReason?.includes('Git LFS')) && (
          <p className="m-0">
            This change has files stored by Git LFS. Push this branch from a terminal so LFS uploads their content.
          </p>
        )}
        {unpushedTotal > 0 && chosenRemote && (
          <div className="rounded-md border border-border bg-muted/40 px-3 py-2">
            <p className="m-0 text-foreground">
              Pushing to <span className="font-mono">{chosenRemote.name}</span> also sends{' '}
              {unpushedTotal === 1 ? '1 earlier commit' : `${unpushedTotal} earlier commits`} before the base that Vela did not check:
            </p>
            {unpushedList.length > 0 && (
              <ul className="mt-1.5 mb-0 list-none space-y-1 p-0">
                {unpushedList.map(c => (
                  <li key={c.hash} className="flex flex-wrap gap-x-2">
                    <span className="font-mono">{c.hash.slice(0, 7)}</span>
                    <span className="text-foreground">{c.subject}</span>
                    <span>{c.name} &lt;{c.email}&gt;</span>
                  </li>
                ))}
                {unpushedExtra > 0 && <li>(+{unpushedExtra} more)</li>}
              </ul>
            )}
          </div>
        )}
        {(review.filesHidden ?? 0) > 0 && (
          <p className="m-0">
            {review.filesHidden === 1 ? '1 file is' : `${review.filesHidden} files are`} not listed above. The commit includes{' '}
            {review.filesHidden === 1 ? 'it' : 'them'}, and {review.filesHidden === 1 ? 'it was' : 'they were'} not checked by eye.
          </p>
        )}
        {canCommitMode && (
          <p className="m-0">
            After the commit, this run can no longer be rerun from a step. Run again starts a new one.
          </p>
        )}
      </div>

      {pushingNow && (
        <p className="m-0 text-xs text-muted-foreground before:hidden" role="status">
          Pushing can take several minutes and continues if you leave this page.
        </p>
      )}

      {error && (
        <div className="flex flex-wrap items-center gap-3">
          <Notice>{error.message}</Notice>
          {error.stale && (
            <Button type="button" variant="outline" onClick={() => { setError(null); onRefresh() }}>
              Refresh
            </Button>
          )}
        </div>
      )}

      <div className="flex flex-wrap items-center justify-end gap-3 border-t border-border pt-3">
        {canCommitMode ? (
          <>
            {commitBlockReason && (
              <small id="review-commit-reason" className="mr-auto text-muted-foreground">
                {commitBlockReason}
              </small>
            )}
            {commitsTotal > 0 && chosenRemote && (
              <Button
                ref={pushBtnRef}
                type="button"
                variant="outline"
                disabled={busy !== ''}
                aria-busy={busy === 'push' || undefined}
                onClick={() => void handlePush()}
              >
                Push existing commits only…
              </Button>
            )}
            <Button
              ref={commitBtnRef}
              type="submit"
              disabled={busy !== '' || Boolean(commitBlockReason)}
              aria-busy={busy === 'commit' || undefined}
              aria-describedby={commitBlockReason ? 'review-commit-reason' : undefined}
            >
              {chosenRemote ? 'Commit and push…' : 'Commit…'}
            </Button>
          </>
        ) : (
          <>
            {!chosenRemote && (
              <small id="review-push-reason" className="mr-auto text-muted-foreground">
                Choose a remote to push.
              </small>
            )}
            <Button
              ref={pushBtnRef}
              type="button"
              disabled={busy !== '' || !chosenRemote}
              aria-busy={busy === 'push' || undefined}
              aria-describedby={!chosenRemote ? 'review-push-reason' : undefined}
              onClick={() => void handlePush()}
            >
              Push…
            </Button>
          </>
        )}
      </div>
    </form>
  </section>
}
