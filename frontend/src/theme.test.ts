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

const states = ['success', 'warning', 'destructive', 'primary']
// The text colors, then each surface they are drawn on.
const text: [string[], string[]][] = [
  [['foreground', 'muted-foreground', ...states], ['background', 'muted']],
  // Hover on a plain button: 8% of the foreground.
  [['foreground', 'muted-foreground', ...states], ['foreground/8 on background']],
  [['foreground', 'muted-foreground'], ['sidebar', 'foreground/8 on muted']],
  // Selected rows, attempts and artifacts.
  [['accent-foreground', 'foreground', 'muted-foreground', ...states], ['accent']],
  // Hover on ghost buttons, the output bar and the variable menu.
  [['foreground', 'muted-foreground'], ['border']],
  // Warnings, the bypass box and the discard bar, also inside the confirmation.
  [['foreground', 'warning', 'destructive'], ['warning/10 on background', 'warning/10 on muted']],
  [['destructive', 'primary'], ['destructive/10 on background']],
  // Errors, notes and stderr rows of the monitor.
  [['destructive'], ['destructive/8 on background', 'destructive/9 on background', 'destructive/10 on muted']],
  // The line number and time of a stderr row.
  [['muted-foreground'], ['destructive/10 on muted']],
  [['warning'], ['warning/9 on background']],
  [['primary-foreground'], ['primary']],
  // The primary button under the pointer.
  [['primary-foreground*1.08'], ['primary*1.08']],
  // The name beside a rail item.
  [['background'], ['foreground']],
]

// Borders of controls, the focus rings, and the fill that says a switch is on.
const lines: [string[], string[]][] = [
  // The sidebar holds the ring around the pressed appearance button.
  [['input'], ['background', 'muted', 'sidebar', 'warning/10 on background']],
  [['ring'], ['background', 'muted', 'sidebar', 'accent', 'warning/10 on background', 'destructive/10 on background']],
  [['destructive'], ['background', 'muted', 'warning/10 on background']],
  // Also the progress bar on its track.
  [['primary'], ['background', 'muted', 'accent', 'border']],
  [['success', 'warning', 'destructive'], ['background', 'border']],
  // The dot of a live connection.
  [['success'], ['sidebar']],
]

function rows(pairs: [string[], string[]][], minimum: number) {
  return Object.entries(themes).flatMap(([mode, theme]) => {
    const values = { ...theme, ring: theme.ring ?? theme.primary }
    return pairs.flatMap(([fronts, backs]) => backs.flatMap(back => fronts.map(front => ({
      pair: `${mode}: ${front} on ${back}`, minimum, ratio: Math.floor(ratio(color(front, values), color(back, values)) * 100) / 100,
    }))))
  })
}

test.each([['text needs 4.5:1', rows(text, 4.5)], ['control borders and focus rings need 3:1', rows(lines, 3)]])('%s', (_, table) => {
  expect(table.filter(row => !(row.ratio >= row.minimum))).toEqual([])
})
