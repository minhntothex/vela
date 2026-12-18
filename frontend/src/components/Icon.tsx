const paths = {
  Overview: 'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',
  Projects: 'M2 7V5a2 2 0 0 1 2-2h6l3 3h7a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2z M2 10h20',
  Workflows: 'M3 3h7v7H3z M14 14h7v7h-7z M6.5 10v4a3.5 3.5 0 0 0 3.5 3.5h4 M17.5 14v-4A3.5 3.5 0 0 0 14 6.5h-4',
  Executions: 'M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 1 1 19 0 M10 8l6 4-6 4z',
  Agents: 'M5 7h14q2 0 2 2v9q0 2-2 2H5q-2 0-2-2V9q0-2 2-2 M12 7V3h-2 M8 12v3m8-3v3 M1 12v3m22-3v3',
  Settings: 'M9.5 3L10 1.8h4l.7 2.6 2.3 1.4 2.6-.7 2 3.5-2 2v2.8l2 2-2 3.5-2.6-.7-2.3 1.4-.7 2.6h-4l-.7-2.6L7 18.2l-2.6.7-2-3.5 2-2v-2.8l-2-2 2-3.5 2.6.7 2.3-1.4z M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0',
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
}

export type IconName = keyof typeof paths

export function Icon({ name, size = 18 }: { name: IconName; size?: number }) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth={name === 'Claude' ? 2.5 : 1.7} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d={paths[name]} />
  </svg>
}
