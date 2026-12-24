import type { ReactNode } from 'react'
import { cn } from '../lib/utils'
import { Icon } from './Icon'

// An error is a failure. A warning is advice about something that has not failed.
const tones = {
  error: { icon: 'cross', color: 'text-destructive' },
  warning: { icon: 'alert', color: 'text-warning' },
  success: { icon: 'check', color: 'text-success' },
} as const

export function Notice({ tone = 'error', className, children }: {
  tone?: keyof typeof tones
  className?: string
  children: ReactNode
}) {
  const { icon, color } = tones[tone]
  return <p role={tone === 'warning' ? undefined : 'alert'} className={cn('m-0 flex items-start gap-1.5 py-2 text-[13px] wrap-anywhere', color, className)}>
    <span className="mt-0.5 flex-none"><Icon name={icon} size={14} /></span>
    <span className="min-w-0">{children}</span>
  </p>
}
