import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

// The look shared by text fields, textareas and selects. The legacy `input` and `select`
// rules fill in whatever a utility leaves unset.
export const control = 'm-0 min-h-[30px] w-full min-w-0 rounded-lg border border-input bg-background px-2 py-1 font-normal text-foreground focus-visible:outline-3 focus-visible:outline-offset-1 focus-visible:outline-ring disabled:cursor-default disabled:opacity-45'

export function Input({ className, ...props }: ComponentProps<'input'>) {
  return <input data-slot="input" className={cn(control, className)} {...props} />
}
