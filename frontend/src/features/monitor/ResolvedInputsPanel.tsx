import { useCallback, useState } from 'react'
import { GetResolvedStepInputs } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { RunDetail, StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LoadState, useLoad } from '../../components/LoadState'
import { Notice } from '../../components/Notice'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'

export interface ResolvedInputsPanelProps {
  detail: RunDetail
  step: StepDetail
  refreshKey: number
}

// The caller keys this by run and step, so what is shown is never another step's.
export function ResolvedInputsPanel({ detail, step, refreshKey }: ResolvedInputsPanelProps) {
  // A new `refreshKey` reads again while what is shown stays.
  const read = useCallback(() => GetResolvedStepInputs(detail.runId, step.stepId), [detail.runId, step.stepId, refreshKey])
  const query = useLoad(read)
  const [copied, setCopied] = useState<boolean>()

  const inputs = query.data?.inputs ?? detail.inputs ?? {}
  const entries = Object.entries(inputs).sort(([a], [b]) => a.localeCompare(b))

  async function copyPrompt(text: string) {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      window.setTimeout(() => setCopied(undefined), 1800)
    } catch {
      setCopied(false)
    }
  }

  // It takes focus itself: without a prompt to copy, nothing in it would let the keyboard scroll.
  return <div className="em-inputs scroll flex min-h-[160px] flex-[1_0_160px] flex-col gap-3 *:flex-none" role="region" aria-label="Resolved inputs" tabIndex={0}>
    <div className="em-inputs-section">
      <div className="em-toolbar">
        <strong>Frozen run inputs</strong>
        <small className="font-sans">Secrets redacted</small>
      </div>
      {entries.length ? <dl className="em-inputs-list">
        {entries.map(([key, value]) => <div key={key}>
          <dt>{key}</dt>
          <dd>{value ?? ''}</dd>
        </div>)}
      </dl> : <p className="m-0 px-3 py-4 text-muted-foreground">No run inputs.</p>}
    </div>

    <LoadState query={query} name="the resolved inputs" skeleton={<Skeleton shape="block" />}>
      {resolved => {
        const pending = resolved.pending ?? []
        return <>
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
              {copied === false && <Notice className="py-0">Clipboard unavailable.</Notice>}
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
        </>
      }}
    </LoadState>
  </div>
}
