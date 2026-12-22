export type Condition = { Ref: string; Test: string; Value: string | null }

export function Conditions({ conditions, references, approval, onChange }: {
  conditions?: Condition[] | null
  references: string[]
  approval: boolean
  onChange: (conditions: Condition[] | null) => void
}) {
  const rows = conditions ?? []
  const tests = ['present', 'absent', 'equals', 'not_equals', 'contains']
  const needsValue = (test: string) => ['equals', 'not_equals', 'contains'].includes(test)

  return <section aria-label="Run only when">
    <h3>Run only when</h3>
    <p>All conditions must match for this step to run.</p>
    {approval && rows.length > 0 && <p role="alert">If these conditions do not match, this approval is skipped and its target may run without this gate.</p>}
    {rows.map((condition, i) => {
      const stale = !!condition.Ref && !references.includes(condition.Ref)
      const update = (changes: Partial<Condition>) => onChange(rows.map((row, n) => n === i ? { ...row, ...changes } : row))
      return <fieldset key={i}>
        <legend>Condition {i + 1}</legend>
        <label>Reference<select value={condition.Ref} aria-invalid={stale || undefined} onChange={e => update({ Ref: e.target.value })}>
          <option value="">Select a reference</option>
          {references.map(ref => <option key={ref} value={ref}>{ref}</option>)}
          {stale && <option value={condition.Ref}>{condition.Ref} (not available)</option>}
        </select></label>
        {stale && <small>Reference is no longer available. Choose another reference.</small>}
        <label>Test<select value={condition.Test} onChange={e => {
          const Test = e.target.value
          update({ Test, Value: needsValue(Test) ? condition.Value ?? '' : null })
        }}>
          {!tests.includes(condition.Test) && <option value={condition.Test}>{condition.Test} (unknown)</option>}
          {tests.map(test => <option key={test} value={test}>{test}</option>)}
        </select></label>
        {needsValue(condition.Test) && <label>Value<textarea value={condition.Value ?? ''} onChange={e => update({ Value: e.target.value })} /></label>}
        <button type="button" aria-label={'Remove condition ' + (i + 1)} onClick={() => {
          const remaining = rows.filter((_, n) => n !== i)
          onChange(remaining.length ? remaining : null)
        }}>Remove</button>
      </fieldset>
    })}
    <button type="button" className="link" onClick={() => onChange([...rows, { Ref: '', Test: 'present', Value: null }])}>+ Add condition</button>
  </section>
}
