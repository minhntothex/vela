// @vitest-environment node
import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'

// Contrast of the color pairs the screens draw, computed from the tokens in theme.css.
const css = readFileSync(new URL('./theme.css', import.meta.url), 'utf8')

function tokens(selector: string) {
  const block = new RegExp(`^${selector} \\{([^}]*)\\}`, 'm').exec(css)![1]
  return Object.fromEntries([...block.matchAll(/--([\w-]+):\s*(#[0-9a-f]{6})/g)].map(([, name, hex]) => [name, hex]))
}
const themes = { light: tokens(':root'), dark: tokens('\\.dark') }

type RGB = number[]
const rgb = (hex: string): RGB => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16))

// A surface is a token, `token*factor` under a brightness filter, or `token/percent` laid over
// another surface. An opacity utility and a color-mix() with transparent give the same sRGB color.
function color(name: string, theme: Record<string, string>): RGB {
  const layers = name.split(' on ').reverse()
  const [base, factor = 1] = layers[0].split('*')
  return layers.slice(1).reduce((under, layer) => {
    const [token, percent] = layer.split('/')
    return rgb(theme[token]).map((c, i) => under[i] + (c - under[i]) * Number(percent) / 100)
  }, rgb(theme[base]).map(c => Math.min(255, c * Number(factor))))
}

function ratio(a: RGB, b: RGB) {
  const luminance = (c: RGB) => c.map(v => v / 255)
    .map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
    .reduce((sum, v, i) => sum + v * [.2126, .7152, .0722][i], 0)
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y)
  return (high + .05) / (low + .05)
}

const states = ['success', 'warning', 'destructive', 'primary', 'running']
const strip = ['success', 'running', 'warning', 'destructive']
type Pairs = [string[], string[]][]
// The text colors, then each surface they are drawn on.
const text: Pairs = [
  [['foreground', 'muted-foreground', ...states], ['background', 'muted', 'card']],
  // Hover on a plain button: 8% of the foreground.
  [['foreground', 'muted-foreground', ...states], ['foreground/8 on background', 'foreground/8 on card']],
  [['foreground', 'muted-foreground'], ['sidebar', 'foreground/8 on sidebar', 'foreground/8 on muted']],
  // Selected rows, attempts and artifacts.
  [['accent-foreground', 'foreground', 'muted-foreground', ...states], ['accent']],
  // Hover on ghost buttons, the output bar and the variable menu.
  [['foreground', 'muted-foreground'], ['border']],
  // Warnings, the bypass box and the discard bar, also inside a dialog and the confirmation.
  [['foreground', 'warning', 'destructive'], ['warning/10 on background', 'warning/10 on muted', 'warning/10 on card']],
  [['destructive', 'primary'], ['destructive/10 on background']],
  // Errors, notes and stderr rows of the monitor.
  [['destructive'], ['destructive/8 on background', 'destructive/9 on background', 'destructive/10 on muted']],
  // The line number and time of a stderr row.
  [['muted-foreground'], ['destructive/10 on muted']],
  [['warning'], ['warning/9 on background']],
  // A table row that waits for the user.
  [['foreground', 'muted-foreground', ...states], ['warning/9 on card']],
  // A list row under the pointer, plain or waiting for the user: 4% of the foreground.
  [['foreground', 'muted-foreground', ...states], ['foreground/4 on card', 'foreground/4 on warning/9 on card']],
  // The bar that names a step to fix, in the workflow editor.
  [['foreground', 'destructive'], ['destructive/10 on card']],
  // Step names on the cells of the run strip.
  [['foreground', 'muted-foreground'], strip.map(state => `${state}/13 on card`)],
  [['primary-foreground'], ['primary']],
  // The primary button under the pointer.
  [['primary-foreground*1.08'], ['primary*1.08']],
  // The name beside a rail item.
  [['background'], ['foreground']],
]

// Borders of controls, the focus rings, and the fill that says a switch is on.
const lines: Pairs = [
  [['input'], ['background', 'muted', 'card', 'sidebar', 'warning/10 on background', 'destructive/10 on background']],
  [['ring'], ['background', 'muted', 'card', 'sidebar', 'accent', 'warning/10 on background', 'warning/10 on card', 'destructive/10 on background']],
  [['destructive'], ['background', 'muted', 'card', 'warning/10 on background']],
  // The border of the bypass box.
  [['warning'], ['warning/10 on card', 'warning/10 on muted']],
  // The icon of the current page, the pressed Follow tail and a chosen attempt.
  [['primary'], ['background', 'muted', 'card', 'accent', 'border']],
  // The line at the foot of a chosen segment.
  [['foreground'], ['background', 'muted', 'card']],
  [['success', 'warning', 'destructive'], ['background', 'card', 'border']],
  // The progress bar on its track.
  [['running'], ['background', 'muted', 'card', 'border']],
  // The line at the foot of a cell of the run strip.
  ...strip.map((state): Pairs[number] => [[state], [`${state}/13 on card`]]),
  // The dot of a live connection.
  [['success'], ['sidebar']],
  // Controls of a list row under the pointer.
  [['input'], ['foreground/4 on card']],
  // Buttons on the tint of the editor's bar and of a waiting notification: `input` is too faint
  // there, so their edge is this one.
  [['muted-foreground'], ['destructive/10 on card', 'warning/9 on card']],
  [['ring'], ['destructive/10 on card', 'warning/9 on card', 'foreground/4 on warning/9 on card']],
  // The dot without a connection.
  [['muted-foreground'], ['sidebar']],
]

// The log takes the dark tokens in both themes.
const logText: Pairs = [
  [['foreground', 'muted-foreground', ...states], ['muted', 'card']],
  [['muted-foreground', 'destructive'], ['destructive/10 on muted']],
]
const logLines: Pairs = [
  [['input', 'ring', 'primary', 'foreground'], ['muted', 'card']],
]

function rows(pairs: Pairs, minimum: number, modes: Record<string, Record<string, string>> = themes) {
  return Object.entries(modes).flatMap(([mode, theme]) => pairs.flatMap(([fronts, backs]) =>
    backs.flatMap(back => fronts.map(front => ({
      pair: `${mode}: ${front} on ${back}`, minimum, ratio: Math.floor(ratio(color(front, theme), color(back, theme)) * 100) / 100,
    })))))
}

const log = { log: themes.dark }

test.each([
  ['text needs 4.5:1', [...rows(text, 4.5), ...rows(logText, 4.5, log)]],
  ['control borders and focus rings need 3:1', [...rows(lines, 3), ...rows(logLines, 3, log)]],
])('%s', (_, table) => {
  expect(table.filter(row => !(row.ratio >= row.minimum))).toEqual([])
})

// A token that .dark leaves out would keep its light value in the dark log.
test('the dark theme declares every color of the light one', () => {
  expect(Object.keys(themes.dark).sort()).toEqual(Object.keys(themes.light).sort())
})
