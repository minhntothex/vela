import { useEffect, useState } from 'react'
import { PreviewArtifact } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { ArtifactSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { Button } from '../../components/ui/button'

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

  return <div className="em-limit flex flex-none flex-col items-start gap-2 px-[18px] py-3 text-[13px] before:hidden" role="status">
    <strong className="text-[15px] text-warning">Loop {loop} used all {rounds} rounds</strong>
    <p className="m-0">Last verdict: <b>{value || 'Loading…'}</b></p>
    <p className="m-0">Continue with the last result, or cancel the run. Do not edit workspace files by hand now: that prevents continuing.</p>
    <Button variant="link" onClick={onShowReport}>Show the last report</Button>
  </div>
}
