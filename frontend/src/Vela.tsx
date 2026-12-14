import { useEffect, useState } from 'react'
import type { Info } from './bindings/github.com/minhntothex/vela/internal/desktop/models'

export function Vela({ info }: { info: PromiseLike<Info> }) {
  const [status, setStatus] = useState('Connecting to desktop…')

  useEffect(() => {
    let active = true
    info.then(
      ({ platform, architecture }) => {
        if (active) setStatus(`Desktop connected · ${platform}/${architecture}`)
      },
      () => {
        if (active) setStatus('Desktop unavailable')
      },
    )
    return () => { active = false }
  }, [info])

  return (
    <main>
      <div>
        <h1>Vela</h1>
        <p role="status">{status}</p>
      </div>
    </main>
  )
}
