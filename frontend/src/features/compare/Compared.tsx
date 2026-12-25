// One compared value, the words for a result, and the table that sets the two runs side by side.
import { useId, useState, type ReactNode } from 'react'
import { ComparisonMatch, ComparisonResult, type ComparedItem } from '../../bindings/github.com/minhntothex/vela/internal/app/models'
import { Button } from '../../components/ui/button'
import { cn } from '../../lib/utils'
import { LineView } from './LineView'
import { splitLines } from './lines'

const results: Record<string, string> = {
  same: 'Same',
  different: 'Different',
  hidden: 'Different, but only in removed secrets or beyond the shown part',
}

// A result that is not known here reads as one that cannot be told, never as Same.
export const resultWord = (result: string) => results[result] ?? 'Cannot be compared'

export function Result({ word }: { word: string }) {
  return <span className={cn('text-xs', word === 'Same' ? 'text-muted-foreground' : 'font-medium text-foreground', word === 'Cannot be compared' && 'italic')}>{word}</span>
}

const reasons: Record<string, string> = {
  never_started: 'The step never started.',
  skipped: 'The step was skipped.',
  no_output: 'The step has no output with this name.',
  file_unavailable: 'A file it needs is gone or has changed.',
  cannot_rebuild: 'Vela cannot rebuild this text from what the run stored.',
  not_recorded: 'The run did not record this.',
}

export const reasonWord = (reason: string) => reasons[reason] ?? 'The reason is not known.'

export const RunLink = ({ id, full = false }: { id: string; full?: boolean }) =>
  <a className="font-mono wrap-anywhere text-primary underline underline-offset-2" href={'#/executions/' + encodeURIComponent(id)}>{full ? id : id.slice(0, 8)}</a>

export function SidesTable({ label, rows }: { label: string; rows: [ReactNode, ReactNode, ReactNode][] }) {
  const cell = 'border-t border-border px-4 py-1.5 text-left align-top wrap-anywhere'
  return <table aria-label={label} className="w-full table-fixed border-collapse text-xs">
    <thead><tr className="text-muted-foreground">
      <td className="w-[30%] max-w-44 px-4 py-1.5" />
      <th scope="col" className="px-4 py-1.5 text-left">Earlier run</th>
      <th scope="col" className="px-4 py-1.5 text-left">Later run</th>
    </tr></thead>
    <tbody>
      {rows.map(([name, earlier, later], i) => <tr key={i}>
        <th scope="row" className={cn(cell, 'text-muted-foreground')}>{name}</th>
        <td className={cell}>{earlier}</td>
        <td className={cell}>{later}</td>
      </tr>)}
    </tbody>
  </table>
}

export function Compared({ name, item, heading: Heading }: { name: string; item: ComparedItem; heading: 'h4' | 'h5' }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const { match, comparison } = item
  const both = match === ComparisonMatch.MatchBoth
  const sides = [
    { run: 'Earlier run', has: match !== ComparisonMatch.MatchOnlyLater, reason: comparison.earlierReason, text: item.earlierText, truncated: item.earlierTruncated, binary: item.earlierBinary },
    { run: 'Later run', has: match !== ComparisonMatch.MatchOnlyEarlier, reason: comparison.laterReason, text: item.laterText, truncated: item.laterTruncated, binary: item.laterBinary },
  ].filter(side => side.has)
  const word = match === ComparisonMatch.MatchOnlyLater ? 'Added'
    : match === ComparisonMatch.MatchOnlyEarlier ? 'Removed' : resultWord(comparison.result)
  const notes = sides.flatMap(side => [
    side.reason && `${side.run}: ${reasonWord(side.reason)}`,
    side.binary && `${side.run}: binary content, not shown.`,
    side.truncated && `${side.run}: only the first part of the text is shown.`,
  ].filter(Boolean))

  const blocks = (item.lines ?? []).map(block => ({ op: block.op, lines: block.lines ?? [] }))
  const known = sides.filter(side => !side.reason && !side.binary)
  // Without lines, each known side shows on its own. Empty text is left out of the answer.
  const content = blocks.length
    ? <LineView blocks={blocks} whole={both && !item.earlierTruncated && !item.laterTruncated} />
    : known.length > 0 && known.map(side => <div key={side.run}>
      <p className="m-0 px-4 pt-1 text-xs text-muted-foreground">{side.run}</p>
      {side.text ? <LineView blocks={[{ op: 'same', lines: splitLines(side.text) }]} /> : <p className="m-0 px-4 pb-2 text-xs">Empty</p>}
    </div>)
  const quiet = both && (comparison.result === ComparisonResult.ComparisonSame || comparison.result === ComparisonResult.ComparisonHidden)

  return <div className="border-t border-border">
    <div className="flex flex-wrap items-center gap-x-3 px-4 py-1.5">
      <Heading className="m-0 min-w-0 text-[13px] leading-8 font-medium wrap-anywhere">{name}</Heading>
      <Result word={word} />
      {quiet && content && <Button type="button" variant="ghost" className="ml-auto text-muted-foreground" aria-expanded={open} aria-controls={id}
        aria-label={(open ? 'Hide' : 'Show') + ' content of ' + name} onClick={() => setOpen(!open)}>{open ? 'Hide content' : 'Show content'}</Button>}
    </div>
    {notes.map(note => <p key={String(note)} className="m-0 px-4 pb-1.5 text-xs text-muted-foreground">{note}</p>)}
    {item.coarse && <p className="m-0 px-4 pb-1.5 text-xs text-muted-foreground">This difference is shown in one block because the texts are too large to match line by line.</p>}
    <div id={id}>{(!quiet || open) && content}</div>
  </div>
}
