import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'
import { control } from './input'

// The native select, so that its menu and keyboard behavior stay those of the platform.
export function Select({ className, ...props }: ComponentProps<'select'>) {
  return <select data-slot="select" className={cn(control, 'cursor-pointer', className)} {...props} />
}
