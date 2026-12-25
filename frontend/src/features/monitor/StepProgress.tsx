import type { StepDetail } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import { statusClass } from './liveState'
import { stepName } from './loopSteps'

// The run strip: one cell for each step, in step order. A name is drawn by CSS from its
// attribute, so that the step list stays the only place where it is text. monitor.css
// colors the cells by `data-state`.
export function StepProgress({ steps, current, settled, text }:
  { steps: StepDetail[]; current?: StepDetail; settled: number; text: string }) {
  const cells = steps.length ? steps : [undefined]
  return <div role="progressbar" aria-label="Step progress" aria-valuemin={0} aria-valuemax={steps.length}
    aria-valuenow={settled} aria-valuetext={text.replaceAll(' · ', ', ')} className="em-strip">
    {cells.map((step, i) => {
      const name = step && stepName(step)
      return <span key={i} aria-hidden="true" data-state={step ? statusClass(step.status) : 'Pending'}
        data-current={(step && step === current) || undefined} title={name}>
        <span data-name={name} />
      </span>
    })}
  </div>
}
