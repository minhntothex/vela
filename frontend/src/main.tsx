// First: it declares the cascade layer order for every stylesheet after it.
import './theme.css'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { Vela } from './Vela'
import { Info } from './bindings/github.com/minhntothex/vela/internal/desktop/service'
import './style.css'

const root = document.getElementById('root')
if (!root) throw new Error('Missing Vela root element')

createRoot(root).render(
  <StrictMode>
    <Vela info={Info()} />
  </StrictMode>,
)
