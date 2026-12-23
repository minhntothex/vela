import { useEffect, useState } from 'react'
import { PreviewArtifact } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { ArtifactSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'

// What a run waiting at its loop limit needs before the user decides. The
// buttons are with the other run controls.
export function LimitPanel({ loop, rounds, verdict, onShowReport }:
  { loop: string; rounds: number; verdict?: ArtifactSummary; onShowReport: () => void }) {
  const [value, setValue] = useState('')

  useEffect(() => {
    let cancelled = false
    setValue('')
    if (!verdict) {
      setValue('unavailable')
      return
    }
    PreviewArtifact({ runId: verdict.runId, stepId: verdict.stepId, attemptId: verdict.attemptId, name: verdict.name, maxBytes: 4096 }).then(
      data => { if (!cancelled) setValue(data.content.trim()) },
      () => { if (!cancelled) setValue('unavailable') },
    )
    return () => { cancelled = true }
  }, [verdict?.runId, verdict?.stepId, verdict?.attemptId, verdict?.name])

  return <div className="em-inline-note em-limit" role="status">
    <strong>Loop {loop} used all {rounds} rounds</strong>
    <p>Last verdict: <b>{value || 'Loading…'}</b></p>
    <p>Continue with the last result, or cancel the run. Do not edit workspace files by hand now: that prevents continuing.</p>
    <button type="button" className="link" onClick={onShowReport}>Show the last report</button>
  </div>
}
