import { expect, test } from 'vitest'
import { foldBlocks, noEndMarks, splitEnding, splitLines } from './lines'

const lines = (n: number) => Array.from({ length: n }, (_, i) => i + '\n')
const change = { op: 'added', lines: ['x\n'] }
const sizes = (blocks: Parameters<typeof foldBlocks>[0]) => foldBlocks(blocks).map(part => part.lines.length * (part.folded ? -1 : 1))

test('an unchanged part keeps three lines at each side of a change and folds the rest', () => {
  // A negative size is a folded part.
  expect(sizes([change, { op: 'same', lines: lines(8) }, change])).toEqual([1, 8, 1])
  expect(sizes([change, { op: 'same', lines: lines(9) }, change])).toEqual([1, 3, -3, 3, 1])
  expect(sizes([{ op: 'same', lines: lines(9) }, change, { op: 'same', lines: lines(10) }])).toEqual([-6, 3, 1, 3, -7])
})

test('a text without a change is not folded', () => {
  expect(sizes([{ op: 'same', lines: lines(100) }])).toEqual([100])
})

test('a line ends with a newline, a carriage return and a newline, or nothing', () => {
  expect(splitLines('a\r\nb\n\nc')).toEqual(['a\r\n', 'b\n', '\n', 'c'])
  expect(splitLines('')).toEqual([])
  expect(['a\r\n', 'a\n', 'a'].map(splitEnding)).toEqual([
    { text: 'a', ending: 'crlf' }, { text: 'a', ending: 'lf' }, { text: 'a', ending: 'none' },
  ])
})

test('a missing final newline is marked only where it tells two lines or texts apart', () => {
  const pair = (before: string, after: string) => [{ op: 'removed', lines: splitLines(before) }, { op: 'added', lines: splitLines(after) }]
  expect(noEndMarks(pair('a', 'b'))('added', 'b')).toBe(false)
  expect(noEndMarks(pair('a\n', 'b'))('added', 'b')).toBe(true)
  // Neither text ends with a newline, but the removed line and the first added one read alike.
  const grown = noEndMarks(pair('a', 'a\nb'))
  expect(grown('removed', 'a')).toBe(true)
  expect(grown('added', 'b')).toBe(false)
  // The last line of both texts is the unchanged one.
  expect(noEndMarks([...pair('a\n', 'b\n'), { op: 'same', lines: ['end'] }])('added', 'b')).toBe(false)
})
