// The lines of a diff as a page shows them. A line keeps its terminator.
export interface Block {
  // 'removed' and 'added' are changes. Anything else is unchanged.
  op: string
  lines: string[]
}

export interface Part extends Block {
  // Unchanged lines that start behind a button.
  folded: boolean
}

const kept = 3
// An unchanged part of up to this many lines is not worth folding.
const whole = 8

export const changed = (op: string) => op === 'removed' || op === 'added'

export function splitLines(text: string): string[] {
  return text.match(/[^\n]*\n|[^\n]+$/g) ?? []
}

// Folds the unchanged parts of a diff and keeps the lines beside each change. A text without a
// change has nothing to keep lines beside, so all of it shows.
export function foldBlocks(blocks: Block[]): Part[] {
  const any = blocks.some(block => changed(block.op))
  return blocks.flatMap(({ op, lines }, i) => {
    if (!any || changed(op) || lines.length <= whole) return [{ op, lines, folded: false }]
    const head = i > 0 ? kept : 0
    const tail = i < blocks.length - 1 ? kept : 0
    return [
      { op, lines: lines.slice(0, head), folded: false },
      { op, lines: lines.slice(head, lines.length - tail), folded: true },
      { op, lines: lines.slice(lines.length - tail), folded: false },
    ].filter(part => part.lines.length)
  })
}

export function splitEnding(line: string): { text: string; ending: 'lf' | 'crlf' | 'none' } {
  if (line.endsWith('\r\n')) return { text: line.slice(0, -2), ending: 'crlf' }
  if (line.endsWith('\n')) return { text: line.slice(0, -1), ending: 'lf' }
  return { text: line, ending: 'none' }
}

// Which changed lines without a newline to mark. Most values end without one, so a mark is worth
// it only when one text alone ends with a newline, or when a line of the other text reads the
// same and has one.
export function noEndMarks(blocks: Block[]): (op: string, text: string) => boolean {
  const ends = (other: string) => blocks.filter(block => block.op !== other).at(-1)?.lines.at(-1)?.endsWith('\n') ?? false
  const differ = ends('added') !== ends('removed')
  const ended = new Set(blocks.filter(block => changed(block.op)).flatMap(block =>
    block.lines.filter(line => line.endsWith('\n')).map(line => block.op + splitEnding(line).text)))
  return (op, text) => differ || ended.has((op === 'removed' ? 'added' : 'removed') + text)
}
