import { useEffect, useState, type Ref } from 'react'
import { validID } from './definition'

// The selected step's ID, edited in place. It reaches the draft on Enter or on leaving the field.
export function StepID({ id, ids, field, commit, onTyping }: {
  id: string
  // The IDs of the other steps.
  ids: string[]
  field: Ref<HTMLInputElement>
  commit: (id: string) => void
  onTyping: (state?: 'typed' | 'refused') => void
}) {
  const [typed, setTyped] = useState<string>()
  const problem = (text: string) => text === id ? ''
    : !text ? 'Enter a step ID.'
    : !validID(text) ? 'Use letters, numbers, underscores or internal hyphens.'
    : ids.includes(text) ? 'Another step already uses this ID.' : ''
  const reason = typed === undefined ? '' : problem(typed)
  // Text that was refused leaves with the field.
  useEffect(() => () => onTyping(undefined), [])

  function set(text?: string) {
    setTyped(text)
    onTyping(text === undefined || text === id ? undefined : problem(text) ? 'refused' : 'typed')
  }
  function done() {
    if (typed === undefined || reason) return
    set(undefined)
    if (typed !== id) commit(typed)
  }

  return <>
    <h3 className="text-[19px] tracking-[-.015em]">
      <input ref={field} aria-label="Step ID" aria-invalid={!!reason || undefined} value={typed ?? id} title={typed ?? id}
        placeholder="Unnamed step" spellCheck={false}
        className="-mx-1 my-0 w-full min-w-0 rounded-sm border border-transparent bg-transparent px-1 font-medium text-foreground hover:border-input focus:border-input focus:bg-card aria-invalid:border-destructive"
        onChange={e => set(e.target.value)} onBlur={done} onKeyDown={e => {
          if (e.key === 'Enter') { e.preventDefault(); done() }
          if (e.key === 'Escape' && typed !== undefined) {
            e.preventDefault()
            e.stopPropagation()
            set(undefined)
          }
        }} />
    </h3>
    {reason && <small role="alert" className="block text-destructive">{reason}</small>}
  </>
}
