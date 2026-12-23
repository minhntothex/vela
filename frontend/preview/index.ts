import { cases } from './cases'

document.getElementById('cases')!.append(...Object.entries(cases).map(([id, { title }]) => {
  const item = document.createElement('li')
  const name = document.createElement('span')
  name.textContent = title
  item.append(name, ...['light', 'dark'].map(theme => {
    const link = document.createElement('a')
    link.href = `app.html?case=${id}&theme=${theme}`
    link.textContent = theme
    link.setAttribute('aria-label', `${title}, ${theme}`)
    return link
  }))
  return item
}))
