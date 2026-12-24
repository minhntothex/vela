import type { StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { cn } from '../../lib/utils'
import { statusClass } from './liveState'

const colors: Record<string, string> = {
  Completed: 'bg-success',
  Running: 'bg-primary',
  Awaiting: 'bg-warning',
  Paused: 'bg-warning',
  Failed: 'bg-destructive',
  Interrupted: 'bg-destructive',
  Skipped: 'bg-input',
  // Striped, so that it is not read as skipped. Fixed to the window, so that the stripes run
  // across neighbours: a segment narrower than a stripe would otherwise be solid.
  Cancelled: 'bg-fixed bg-[repeating-linear-gradient(135deg,var(--input)_0_2px,transparent_2px_4px)]',
  Pending: 'bg-border',
}

// One segment for each step, in step order. Neighbours in the same state read as one; a thin gap
// marks where the state changes. The container has no color, or the gaps would not show.
export function StepProgress({ steps, settled, text }: { steps: StepDetail[]; settled: number; text: string }) {
  const states = steps.length ? steps.map(step => statusClass(step.status)) : ['Pending']
  return <div role="progressbar" aria-label="Step progress" aria-valuemin={0} aria-valuemax={steps.length}
    aria-valuenow={settled} aria-valuetext={text.replaceAll(' · ', ', ')} className="flex h-2 w-28 overflow-hidden rounded-full">
    {states.map((state, i) => <span key={i} aria-hidden="true" data-state={state}
      className={cn('min-w-0 flex-1', colors[state], i > 0 && state !== states[i - 1] && 'ml-px')} />)}
  </div>
}
