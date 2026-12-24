import { useEffect, useState } from 'react'
import { ProjectLogo } from '../bindings/github.com/minhntothex/vela/internal/app/management'
import { PROJECTS_CHANGED } from '../features/shared'

// One request per project until the projects change.
const logos = new Map<string, Promise<string>>()
// A saved project may point at another folder. Icons mounted from now on ask again.
window.addEventListener(PROJECTS_CHANGED, () => logos.clear())

function load(projectID: string) {
  let logo = logos.get(projectID)
  if (!logo) {
    // A logo is decoration: a failed call shows the briefcase, like a project without one.
    logo = Promise.resolve().then(() => ProjectLogo(projectID)).catch(() => '')
    logos.set(projectID, logo)
  }
  return logo
}

/** The logo found in the project folder, or a briefcase. It stands beside the project's name. */
export function ProjectIcon({ projectID, size = 18 }: { projectID: string; size?: number }) {
  const [found, setFound] = useState({ projectID: '', address: '' })
  useEffect(() => {
    let current = true
    load(projectID).then(address => { if (current) setFound({ projectID, address }) })
    return () => { current = false }
  }, [projectID])

  // An SVG may hold scripts, so a logo is only ever an image source.
  if (found.projectID === projectID && found.address) {
    return <img src={found.address} alt="" className="shrink-0 object-contain" style={{ width: size, height: size }}
      onError={() => setFound({ projectID, address: '' })} />
  }
  return <svg className="shrink-0" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth={1.7} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d="M3 8h18v12H3z M8 8V4h8v4 M3 13h18" />
  </svg>
}
