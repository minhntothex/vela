import { useEffect, useRef, useState } from 'react'
import { PromptReferences } from '../../bindings/github.com/minhntothex/vela/internal/app/management'
import { LoadFailed } from '../../components/LoadState'
import { moveSelection } from '../../components/navigation'
import { Notice } from '../../components/Notice'
import { Skeleton } from '../../components/Skeleton'
import { Button } from '../../components/ui/button'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Select } from '../../components/ui/select'
import { Textarea } from '../../components/ui/textarea'
import type { Definition } from './definition'

export function PromptField({ definition, index, workflowID, file, switchSource, value, change }: {
  definition: Definition
  index: number
  workflowID: string
  file: boolean
  switchSource: (file: boolean) => void
  value: string
  change: (value: string) => void
}) {
  const prompt = useRef<HTMLTextAreaElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  // The variables of the open list, or why they did not load. Neither yet while loading.
  const [found, setFound] = useState<{ refs?: string[]; error?: unknown }>({})
  const [attempt, retry] = useState(0)
  const [copied, setCopied] = useState<{ text: string; failed?: boolean }>()
  const items = found.refs ?? []

  useEffect(() => {
    if (!open) return
    let current = true
    setFound({})
    PromptReferences(definition, index, workflowID).then(refs => { if (current) setFound({ refs: refs ?? [] }) },
      (error: unknown) => { if (current) setFound({ error: error ?? true }) })
    return () => { current = false }
  }, [open, definition, index, workflowID, attempt])

  function close() {
    setOpen(false)
    setFound({})
  }

  async function choose(text: string) {
    close()
    if (file) {
      trigger.current?.focus()
      try {
        await navigator.clipboard.writeText(text)
        setCopied({ text })
      } catch {
        setCopied({ text, failed: true })
      }
    } else if (prompt.current) {
      const field = prompt.current
      field.setRangeText(text, field.selectionStart, field.selectionEnd, 'end')
      change(field.value)
      field.focus()
    }
  }

  return <div className="flex flex-col gap-1.5">
    <div className="flex flex-col gap-1.5" onBlur={e => { if (open && !e.currentTarget.contains(e.relatedTarget)) close() }}
      onKeyDown={e => {
        if (open && e.key === 'Escape') {
          e.preventDefault()
          close()
          trigger.current?.focus()
        }
      }}>
      <div className="flex flex-wrap items-center gap-2"><strong className="mr-auto">Prompt</strong>
        <Button type="button" variant="link" ref={trigger} aria-haspopup="menu" aria-expanded={open}
          onClick={() => { setCopied(undefined); if (open) close(); else setOpen(true) }}>{file ? 'Copy variable' : 'Insert variable'}</Button>
        <Select className="w-auto" aria-label="Prompt source" value={file ? 'file' : 'inline'} onChange={e => switchSource(e.target.value === 'file')}>
          <option value="inline">Inline</option><option value="file">Markdown file</option>
        </Select>
      </div>
      {open && items.length > 0 && <div role="menu" aria-label="Prompt variables" className="scroll max-h-[180px] rounded-md border border-border bg-muted p-1">
        {items.map((text, i) => <button key={text} role="menuitem" type="button" tabIndex={-1} autoFocus={i === 0}
          className="m-0 block w-full rounded-sm px-2 py-1.5 text-left font-mono text-xs text-foreground hover:enabled:bg-border"
          onMouseDown={e => e.preventDefault()}
          onClick={() => choose(text)} onKeyDown={e => {
            const next = moveSelection(e, i, items.length)
            if (next !== undefined) e.currentTarget.parentElement?.querySelectorAll('button')[next]?.focus()
          }}>{text}</button>)}
      </div>}
      {open && !found.refs && found.error === undefined && <Skeleton shape="lines" />}
      {open && found.error !== undefined && // A press here must not move focus, which would close the list.
        <div onMouseDown={e => e.preventDefault()}>
          <LoadFailed name="variables" error={found.error} refresh={() => { trigger.current?.focus(); retry(n => n + 1) }} />
        </div>}
      {open && found.refs?.length === 0 && <small role="status" className="before:hidden">No variables available for this step.</small>}
      {!open && copied && (copied.failed
        ? <Notice>Clipboard unavailable. Copy this reference manually: {copied.text}</Notice>
        : <small role="status" className="before:hidden">Copied {copied.text} to the clipboard.</small>)}
    </div>
    {file ? <Label>Project-relative path<Input className="font-mono text-xs" value={value} onChange={e => change(e.target.value)} /></Label>
      : <Textarea ref={prompt} aria-label="Prompt" rows={6} value={value} onChange={e => change(e.target.value)} />}
  </div>
}
