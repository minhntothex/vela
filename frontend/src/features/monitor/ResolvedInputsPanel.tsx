import { useEffect, useState } from 'react'
import { GetResolvedStepInputs } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { ResolvedStepInputs } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { RunDetail, StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Button } from '../../components/ui/button'

export interface ResolvedInputsPanelProps {
  detail: RunDetail
  step: StepDetail
  refreshKey: number
}

export function ResolvedInputsPanel({ detail, step, refreshKey }: ResolvedInputsPanelProps) {
  const [resolved, setResolved] = useState<ResolvedStepInputs | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError('')
    GetResolvedStepInputs(detail.runId, step.stepId).then(
      data => {
        if (cancelled) return
        setResolved(data)
        setLoading(false)
      },
      () => {
        if (cancelled) return
        setResolved(null)
        setError('Unable to load resolved step inputs.')
        setLoading(false)
      },
    )
    return () => { cancelled = true }
  }, [detail.runId, step.stepId, refreshKey])

  const inputs = resolved?.inputs ?? detail.inputs ?? {}
  const entries = Object.entries(inputs).sort(([a], [b]) => a.localeCompare(b))
  const pending = resolved?.pending ?? []

  async function copyPrompt(text: string) {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text)
        setCopied(true)
        window.setTimeout(() => setCopied(false), 1800)
      }
    } catch {
      // Ignore clipboard unavailability.
    }
  }

  return <div className="em-inputs scroll flex min-h-[160px] flex-[1_0_160px] flex-col gap-3 *:flex-none" role="region" aria-label="Resolved inputs">
    <div className="em-inputs-section">
      <div className="em-toolbar">
        <strong>Frozen run inputs</strong>
        <small>Secrets redacted</small>
      </div>
      {entries.length ? <dl className="em-inputs-list">
        {entries.map(([key, value]) => <div key={key}>
          <dt>{key}</dt>
          <dd>{value ?? ''}</dd>
        </div>)}
      </dl> : <p className="em-log-empty">No run inputs.</p>}
    </div>

    {loading && <p className="em-log-empty">Resolving step inputs…</p>}
    {error && <div className="em-inline-error" role="alert">{error}</div>}

    {!loading && resolved && <>
      {resolved.truncated && <div className="em-inline-note" role="status">
        Resolved input preview was truncated to the preview size limit.
      </div>}

      {pending.length > 0 && <div className="em-inline-note" role="status">
        Pending upstream outputs: {pending.join(', ')}
      </div>}

      {resolved.skippedByCondition && <div className="em-inline-note" role="status">
        {step.skipReason === 'loop_passed' ? 'A round passed, so this step was not needed.' : 'Skipped by a condition.'} Its inputs were not resolved.
      </div>}

      {resolved.note && <div className="em-inline-note" role="status">{resolved.note}</div>}

      {resolved.feedback && <div className="em-inputs-section">
        <div className="em-toolbar"><strong>Reviewer feedback</strong></div>
        <pre className="em-inputs-code">{resolved.feedback}</pre>
      </div>}

      {resolved.prompt && <div className="em-inputs-section">
        <div className="em-toolbar">
          <strong>Resolved prompt</strong>
          <Button type="button" variant="outline" onClick={() => copyPrompt(resolved.prompt!)}>
            {copied ? 'Copied' : 'Copy prompt'}
          </Button>
        </div>
        <pre className="em-inputs-code">{resolved.prompt}</pre>
      </div>}

      {resolved.executable && <div className="em-inputs-section">
        <div className="em-toolbar"><strong>Resolved command</strong></div>
        <pre className="em-inputs-code">
          {[resolved.executable, ...(resolved.args ?? [])].join(' ')}
        </pre>
      </div>}

      {step.kind === 'approval' && <div className="em-inputs-section">
        <div className="em-toolbar"><strong>Approval target</strong></div>
        <dl className="em-inputs-list">
          {step.action && <div><dt>Action</dt><dd>{step.action}</dd></div>}
          {step.target && <div><dt>Target</dt><dd>{step.target}</dd></div>}
        </dl>
      </div>}
    </>}
  </div>
}
