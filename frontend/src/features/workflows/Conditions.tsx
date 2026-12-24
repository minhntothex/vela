import { useFocusNext } from '../../components/navigation'
import { Button, flush } from '../../components/ui/button'
import { Label } from '../../components/ui/label'
import { Select } from '../../components/ui/select'
import { Textarea } from '../../components/ui/textarea'

export type Condition = { Ref: string; Test: string; Value: string | null }

export function Conditions({ conditions, references, approval, onChange }: {
  conditions?: Condition[] | null
  references: string[]
  approval: boolean
  onChange: (conditions: Condition[] | null) => void
}) {
  const rows = conditions ?? []
  // Removing the last row takes the pressed button with it.
  const focusNext = useFocusNext()
  const tests = ['present', 'absent', 'equals', 'not_equals', 'contains']
  const needsValue = (test: string) => ['equals', 'not_equals', 'contains'].includes(test)

  return <section aria-label="Run only when" className="flex flex-col gap-2">
    <h3 className="text-[13px]">Run only when</h3>
    <p className="m-0 text-xs text-muted-foreground">All conditions must match for this step to run.</p>
    {approval && rows.length > 0 && <p role="alert" className="m-0 rounded-md bg-warning/10 px-3 py-2 text-warning">If these conditions do not match, this approval is skipped and its target may run without this gate.</p>}
    {rows.length > 0 && <div className="divide-y divide-border">
      {rows.map((condition, i) => {
        const stale = !!condition.Ref && !references.includes(condition.Ref)
        const update = (changes: Partial<Condition>) => onChange(rows.map((row, n) => n === i ? { ...row, ...changes } : row))
        // The hairline is on a box of its own: a legend would sit in a border of the fieldset.
        return <div key={i} className="py-3 first:pt-0"><fieldset className="min-w-0">
          <legend className="mb-2 text-xs font-medium whitespace-nowrap">Condition {i + 1}</legend>
          <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,160px),1fr))] items-start gap-3">
            <Label>Reference<Select value={condition.Ref} aria-invalid={stale || undefined} onChange={e => update({ Ref: e.target.value })}>
              <option value="">Select a reference</option>
              {references.map(ref => <option key={ref} value={ref}>{ref}</option>)}
              {stale && <option value={condition.Ref}>{condition.Ref} (not available)</option>}
            </Select></Label>
            {stale && <small className="col-span-full text-destructive">Reference is no longer available. Choose another reference.</small>}
            <Label>Test<Select value={condition.Test} onChange={e => {
              const Test = e.target.value
              update({ Test, Value: needsValue(Test) ? condition.Value ?? '' : null })
            }}>
              {!tests.includes(condition.Test) && <option value={condition.Test}>{condition.Test} (unknown)</option>}
              {tests.map(test => <option key={test} value={test}>{test}</option>)}
            </Select></Label>
            {needsValue(condition.Test) && <Label>Value<Textarea rows={2} value={condition.Value ?? ''} onChange={e => update({ Value: e.target.value })} /></Label>}
            <Button type="button" variant="outline" className="self-end justify-self-start" aria-label={'Remove condition ' + (i + 1)} onClick={() => {
              focusNext('[data-add="condition"]')
              const remaining = rows.filter((_, n) => n !== i)
              onChange(remaining.length ? remaining : null)
            }}>Remove</Button>
          </div>
        </fieldset></div>
      })}
    </div>}
    <Button data-add="condition" type="button" variant="link" className={flush} onClick={() => onChange([...rows, { Ref: '', Test: 'present', Value: null }])}>+ Add condition</Button>
  </section>
}
