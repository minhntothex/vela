import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'
import { control } from './input'

export function Textarea({ className, ...props }: ComponentProps<'textarea'>) {
  return <textarea data-slot="textarea" className={cn(control, 'block resize-y font-mono text-xs leading-relaxed', className)} {...props} />
}
