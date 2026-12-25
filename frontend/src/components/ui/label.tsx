import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

// A label wraps its control, with the name above it.
export function Label({ className, ...props }: ComponentProps<'label'>) {
  return <label data-slot="label" className={cn('flex min-w-0 flex-col gap-[5px] font-medium', className)} {...props} />
}
