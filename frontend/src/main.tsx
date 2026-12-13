import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { Vela } from './Vela'
import './style.css'

const root = document.getElementById('root')
if (!root) throw new Error('Missing Vela root element')

createRoot(root).render(
  <StrictMode>
    <Vela />
  </StrictMode>,
)
