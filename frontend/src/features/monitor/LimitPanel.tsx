import { useCallback } from 'react'
import { PreviewArtifact } from '../../bindings/github.com/minhntothex/vela/internal/app/executions'
import type { ArtifactSummary } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { LoadState, useLoad } from '../../components/LoadState'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'

// What a run waiting at its loop limit needs before the user decides. The
// buttons are with the other run controls.
export function LimitPanel({ loop, rounds, verdict, onShowReport }:
  { loop: string; rounds: number; verdict?: ArtifactSummary; onShowReport: () => void }) {
  const read = useCallback(async () => {
    if (!verdict) return 'unavailable'
    const data = await PreviewArtifact({ runId: verdict.runId, stepId: verdict.stepId, attemptId: verdict.attemptId, name: verdict.name, maxBytes: 4096 })
    return data.content.trim()
  }, [verdict?.runId, verdict?.stepId, verdict?.attemptId, verdict?.name])
  const query = useLoad(read)

  return <div className="em-limit flex flex-none items-stretch gap-5 px-4 py-3 text-[13px] before:hidden max-[701px]:flex-col max-[701px]:gap-2 max-[701px]:py-2" role="status">
    <div className="flex min-w-0 flex-1 flex-col items-start gap-2">
      <strong className="text-[15px] text-warning">Loop {loop} used all {rounds} rounds</strong>
      <LoadState query={query} name="the last verdict" skeleton={<div className="w-full"><Skeleton shape="lines" count={1} /></div>}>
        {value => <p className="m-0">Last verdict: <b>{value || 'unavailable'}</b></p>}
      </LoadState>
      <p className="m-0">Continue with the last result, or cancel the run. Do not edit workspace files by hand now: that prevents continuing.</p>
    </div>
    <div className="flex w-2/5 max-w-[380px] flex-none items-end max-[701px]:w-full">
      <Button variant="link" onClick={onShowReport}>Show the last report</Button>
    </div>
  </div>
}
