import { useEffect, useRef, useState } from 'react'
import { PromptReferences } from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import { moveSelection } from '../../components/navigation'
import type { Definition } from './definition'

export function PromptField({ definition, index, file, switchSource, value, change }: {
  definition: Definition
  index: number
  file: boolean
  switchSource: (file: boolean) => void
  value: string
  change: (value: string) => void
}) {
  const prompt = useRef<HTMLTextAreaElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const [items, setItems] = useState<string[]>([])
  const [notice, setNotice] = useState('')

  useEffect(() => {
    if (!open) return
    let current = true
    setItems([])
    setNotice('Loading variables…')
    PromptReferences(definition, index).then(refs => {
      if (!current) return
      setItems(refs ?? [])
      setNotice(refs?.length ? '' : 'No variables available for this step.')
    }, () => { if (current) setNotice('Could not load variables. Try again.') })
    return () => { current = false }
  }, [open, definition, index])

  function close() {
    setOpen(false)
    setItems([])
    setNotice('')
  }

  async function choose(text: string) {
    close()
    if (file) {
      trigger.current?.focus()
      try {
        await navigator.clipboard.writeText(text)
        setNotice('Copied ' + text + ' to the clipboard.')
      } catch {
        setNotice('Clipboard unavailable. Copy this reference manually: ' + text)
      }
    } else if (prompt.current) {
      const field = prompt.current
      field.setRangeText(text, field.selectionStart, field.selectionEnd, 'end')
      change(field.value)
      field.focus()
    }
  }

  return <>
    <div onBlur={e => { if (open && !e.currentTarget.contains(e.relatedTarget)) close() }}
      onKeyDown={e => {
        if (open && e.key === 'Escape') {
          e.preventDefault()
          close()
          trigger.current?.focus()
        }
      }}>
      <div className="label-line"><strong>Prompt</strong>
        <button type="button" className="link" ref={trigger} aria-haspopup="menu" aria-expanded={open}
          onClick={() => open ? close() : setOpen(true)}>{file ? 'Copy variable' : 'Insert variable'}</button>
        <select aria-label="Prompt source" value={file ? 'file' : 'inline'} onChange={e => switchSource(e.target.value === 'file')}>
          <option value="inline">Inline</option><option value="file">Markdown file</option>
        </select>
      </div>
      {open && items.length > 0 && <div role="menu" aria-label="Prompt variables" className="scroll"
        style={{ maxHeight: 180, padding: 4, background: 'var(--v1-surface)', border: '1px solid var(--v1-border)' }}>
        {items.map((text, i) => <button key={text} role="menuitem" type="button" tabIndex={-1} autoFocus={i === 0}
          style={{ display: 'block', width: '100%', textAlign: 'left', padding: '6px 8px', font: '13px var(--v1-mono)', color: 'var(--v1-ink)' }}
          onMouseDown={e => e.preventDefault()}
          onClick={() => choose(text)} onKeyDown={e => {
            const next = moveSelection(e, i, items.length)
            if (next !== undefined) e.currentTarget.parentElement?.querySelectorAll('button')[next]?.focus()
          }}>{text}</button>)}
      </div>}
      {notice && <small role="status">{notice}</small>}
    </div>
    {file ? <label>Project-relative path<input value={value} onChange={e => change(e.target.value)} /></label>
      : <textarea ref={prompt} aria-label="Prompt" rows={6} value={value} onChange={e => change(e.target.value)} />}
  </>
}
