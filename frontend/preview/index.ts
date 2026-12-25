import { cases } from './cases'

document.getElementById('cases')!.append(...Object.entries(cases).map(([id, { title }]) => {
  const item = document.createElement('li')
  const name = document.createElement('span')
  name.textContent = title
  item.append(name, ...[
    ['light', `app.html?case=${id}&theme=light`],
    ['dark', `app.html?case=${id}&theme=dark`],
    ['640x520', `frame.html?case=${id}&theme=light&size=640x520`],
    ['1200x800', `frame.html?case=${id}&theme=light&size=1200x800`],
  ].map(([text, href]) => {
    const link = document.createElement('a')
    link.href = href
    link.textContent = text
    link.setAttribute('aria-label', `${title}, ${text}`)
    return link
  }))
  return item
}))
