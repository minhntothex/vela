const paths = {
  Overview: 'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',
  Projects: 'M2 6V4h7l3 3h10v13H2z',
  Workflows: 'M4 3h6v6H4z M14 15h6v6h-6z M7 9v9h7',
  Executions: 'M4 6a10 10 0 1 1-1 10 M3 2v6h6 M12 7v6l4 2',
  Agents: 'M4 7h16v13H4z M12 3v4 M9 12v2 M15 12v2 M1 12v3 M23 12v3',
  Settings: 'M3 7h5m4 0h9 M3 17h10m4 0h4 M8 4h4v6H8z M13 14h4v6h-4z',
  branch: 'M6 3v12 M9 18a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M21 6a3 3 0 1 1-6 0 3 3 0 1 1 6 0 M18 9q0 9-9 9',
  sun: 'M17 12a5 5 0 1 1-10 0 5 5 0 1 1 10 0 M12 1v2m0 18v2M1 12h2m18 0h2M4 4l1.5 1.5m13 13L20 20M4 20l1.5-1.5m13-13L20 4',
  moon: 'M20 15A9 9 0 0 1 9 4a9 9 0 1 0 11 11Z',
  monitor: 'M2 4h20v13H2z M12 17v4m-4 0h8',
  right: 'M9 6l6 6-6 6',
  down: 'M6 9l6 6 6-6',
  up: 'M6 15l6-6 6 6',
  history: 'M3 10a9 9 0 1 1 2 8 M3 4v6h6 M12 7v5l3 2',
  play: 'M6 3l14 9-14 9Z',
  Claude: 'M12 2v20M2 12h20M7 3.34l10 17.32M3.34 7l17.32 10M7 20.66L17 3.34M3.34 17L20.66 7',
  Codex: 'M12 2l9 5v10l-9 5-9-5V7z M7 9l3 3-3 3m6 0h4',
  Command: 'M3 4h18v16H3z M7 9l3 3-3 3m6 0h4',
  Approval: 'M12 2l10 10-10 10L2 12z M8 12l3 3 5-6',
  check: 'M4 13l5 5L20 6',
  file: 'M5 2h9l5 5v15H5Z M14 2v6h5 M9 13h6m-6 4h4',
  panel: 'M2 4h20v16H2z M9 4v16',
  clock: 'M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0 M12 6v6l4 2',
  search: 'M18 10a8 8 0 1 1-16 0 8 8 0 1 1 16 0 M16 16l6 6',
  plus: 'M5 12h14M12 5v14',
  pause: 'M8 5v14 M16 5v14',
  minus: 'M5 12h14',
  cross: 'M6 6l12 12 M18 6L6 18',
  alert: 'M12 4v11 M12 19v1',
  ban: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0 M5.6 5.6l12.8 12.8',
  circle: 'M19 12a7 7 0 1 1-14 0 7 7 0 1 1 14 0',
}

export type IconName = keyof typeof paths

export function Icon({ name, size = 18 }: { name: IconName; size?: number }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth={name === 'Claude' ? 2.5 : 1.7} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d={paths[name]} />
  </svg>
}
