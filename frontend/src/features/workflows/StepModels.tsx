import { useRef, useState } from 'react'
import type { ModelChoice } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import type { Profile, Project } from '../../bindings/github.com/minhntothex/vela/internal/storage/models'
import type { Step } from '../../bindings/github.com/minhntothex/vela/internal/workflow/models'
import { Button } from '../../components/ui/button'
import { AGENTS } from '../capabilities'
import { ModelFields } from '../ModelFields'

export type ModelChoices = Record<string, ModelChoice>

// Mirrors how the app picks a step's profile. undefined means it cannot be told:
// nothing is offered or sent for that step, and the preview says what is wrong.
function valuesInEffect(step: Step, project: Project, profiles: Profile[]): ModelChoice | undefined {
  const values = (p?: Profile) => ({ model: p?.model ?? '', effort: p?.effort ?? '' })
  if (!step.Profile) {
    if (!project.defaultProfileId) return step.Agent === 'agy' ? undefined : values()
    const fallback = profiles.find(p => p.id === project.defaultProfileId)
    if (step.Agent === 'agy' && fallback?.agent !== 'agy') return undefined
    return fallback && values(fallback.agent === step.Agent ? fallback : undefined)
  }
  const matches = profiles.filter(p => p.name === step.Profile || p.id === step.Profile)
  return matches.length === 1 && matches[0].agent === step.Agent ? values(matches[0]) : undefined
}

const words = ({ model, effort }: ModelChoice) => `Model: ${model || 'CLI default'} · Effort: ${effort || 'CLI default'}`

function StepModel({ step, base, value, disabled, onChange }: {
  step: Step
  base: ModelChoice
  value?: ModelChoice
  disabled: boolean
  onChange: (value?: ModelChoice) => void
}) {
  const [resets, reset] = useState(0)
  const summary = useRef<HTMLElement>(null)
  const now = value ?? base
  return <details className="border-t border-border">
    <summary ref={summary} className="py-2">{step.ID} · {AGENTS[step.Agent] ?? step.Agent} · {words(now)}{value && ' · Changed for this run'}</summary>
    {/* A new key starts the fields again from the profile's values. */}
    <fieldset key={resets} disabled={disabled} aria-label={`Model and effort for ${step.ID}`} className="min-w-0">
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,160px),1fr))] items-start gap-3 pb-3">
        <ModelFields agent={step.Agent} model={now.model} effort={now.effort}
          onChange={next => onChange(next.model === base.model && next.effort === base.effort ? undefined : next)} />
      </div>
    </fieldset>
    {value && <Button type="button" variant="outline" className="mb-3" disabled={disabled} onClick={() => {
      onChange(undefined)
      reset(n => n + 1)
      summary.current?.focus()
    }}>Use the profile's values</Button>}
  </details>
}

// One control for each enabled agent step; a loop step is listed once. choices
// holds only the steps that differ from their profile.
export function StepModels({ steps, project, profiles, choices, disabled, onChange }: {
  steps: Step[]
  project: Project
  // null when the profiles could not be loaded.
  profiles: Profile[] | null
  choices: ModelChoices
  disabled: boolean
  onChange: (choices: ModelChoices) => void
}) {
  return <section aria-label="Model and effort">
    <h3 className="mt-5 mb-1.5 text-[13px]">Model and effort</h3>
    {!profiles ? <p className="m-0 text-xs text-muted-foreground">The profiles could not be loaded, so model and effort cannot be changed here.</p> : <>
      <p className="m-0 mb-2 text-xs text-muted-foreground">A change applies to this run only. Profiles stay as they are.</p>
      {steps.map(step => {
        const base = valuesInEffect(step, project, profiles)
        if (!base) return <p key={step.ID} className="m-0 border-t border-border py-2 text-warning">{step.ID}: model and effort cannot be changed. Check the step's profile.</p>
        return <StepModel key={step.ID} step={step} base={base} value={choices[step.ID]} disabled={disabled}
          onChange={value => {
            const { [step.ID]: _, ...others } = choices
            onChange(value ? { ...others, [step.ID]: value } : others)
          }} />
      })}
    </>}
  </section>
}
