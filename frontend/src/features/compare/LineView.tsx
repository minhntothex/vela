import { useId, useState, type ReactNode } from 'react'
import { useFocusNext } from '../../components/navigation'
import { Button } from '../../components/ui/button'
import { cn } from '../../lib/utils'
import { changed, foldBlocks, noEndMarks, splitEnding, type Block } from './lines'

// A part shows this many lines at first, and as many again on each request.
const step = 500
// The limit of a whole view, for a diff of very many small parts.
const viewStep = 2000

const marks: Record<string, { sign: string; word: string; tint: string }> = {
  removed: { sign: '−', word: 'Removed', tint: 'bg-destructive/10' },
  added: { sign: '+', word: 'Added', tint: 'bg-success/10' },
}

const count = (n: number) => n === 1 ? '1 unchanged line' : n + ' unchanged lines'

// One column of lines. `whole` says that no text was cut short, so a missing newline is real.
export function LineView({ blocks, whole = false }: { blocks: Block[]; whole?: boolean }) {
  const uid = useId()
  const [open, setOpen] = useState<Record<number, number>>({})
  const [limit, setLimit] = useState(viewStep)
  // The line that takes focus when the button that revealed it is gone.
  const [target, setTarget] = useState('')
  const focusNext = useFocusNext()
  const key = (part: number, line: number) => uid + part + '-' + line

  function reveal(button: HTMLButtonElement, part: number, line: number, parts: Record<number, number>) {
    setTarget(key(part, line))
    focusNext(`[data-at="${key(part, line)}"]`, button)
    setOpen(previous => ({ ...previous, ...parts }))
    setLimit(previous => previous + step)
  }

  const parts = foldBlocks(blocks)
  const marksNoEnd = noEndMarks(blocks)
  const view: ReactNode[] = []
  let room = limit
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i]
    const wanted = Math.min(open[i] ?? (part.folded ? 0 : step), part.lines.length)
    const shown = Math.min(wanted, room)
    room -= shown
    const rest = part.lines.length - shown
    const mark = marks[part.op]
    if (shown) {
      // `relative` keeps the hidden word of a block inside the scrolling page.
      view.push(<div key={i} className={cn('relative', mark?.tint)}>
        {mark && <span className="sr-only select-none">{mark.word}</span>}
        {part.lines.slice(0, shown).map((line, n) => {
          const { text, ending } = splitEnding(line)
          const note = changed(part.op) && (ending === 'crlf' ? 'CRLF'
            : ending === 'none' && whole && marksNoEnd(part.op, text) ? 'No newline at end' : '')
          const at = target === key(i, n)
          return <div key={n} data-at={at ? target : undefined} tabIndex={at ? -1 : undefined} className="flex gap-2 px-3">
            <span aria-hidden="true" data-sign={mark?.sign ?? ''} className="w-2 flex-none before:content-[attr(data-sign)]" />
            <span className="min-h-[1lh] min-w-0 flex-1 whitespace-pre-wrap wrap-anywhere">{text}</span>
            {note && <small className="flex-none select-none text-muted-foreground">{note}</small>}
          </div>
        })}
      </div>)
    }
    if (shown < wanted || (!room && i < parts.length - 1 && !rest)) {
      // The view is full. The next lines are the rest of this part, or the next part.
      const [part, line] = rest ? [i, shown] : [i + 1, 0]
      view.push(<Button key="more" type="button" variant="ghost" className="mx-1.5 my-1 self-start font-sans text-muted-foreground"
        // The next part keeps its own start: a fold stays shut.
        onClick={event => reveal(event.currentTarget, part, line, rest ? { [part]: line + step } : {})}>Show more lines</Button>)
      break
    }
    if (rest) {
      view.push(<Button key={'rest' + i} type="button" variant="ghost" data-at={target === key(i, shown) && !shown ? target : undefined}
        className="mx-1.5 my-1 self-start font-sans text-muted-foreground"
        onClick={event => reveal(event.currentTarget, i, shown, { [i]: shown + step })}>
        {part.folded && !shown ? 'Show ' + count(rest) : 'Show next ' + Math.min(step, rest) + ' lines'}
      </Button>)
    }
  }
  return <div className="flex min-w-0 flex-col py-1 font-mono text-xs leading-5">{view}</div>
}
