import type { IconName } from '../Icon'

// Keyed by the class name of a state. The sign goes with the word, so a state never depends on its color.
export const stateMarks: Record<string, { icon: IconName; tone: string }> = {
  Running: { icon: 'play', tone: 'text-primary' },
  Awaiting: { icon: 'clock', tone: 'text-warning' },
  Paused: { icon: 'pause', tone: 'text-warning' },
  Completed: { icon: 'check', tone: 'text-success' },
  Skipped: { icon: 'minus', tone: 'text-muted-foreground' },
  Failed: { icon: 'cross', tone: 'text-destructive' },
  Interrupted: { icon: 'alert', tone: 'text-destructive' },
  Cancelled: { icon: 'ban', tone: 'text-muted-foreground' },
  Pending: { icon: 'circle', tone: 'text-muted-foreground' },
}
