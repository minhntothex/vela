import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'
import { control } from './input'

// WebKit keeps its own glossy look and height on a select unless the appearance is off,
// which also takes the arrow away. Two gradients draw it, in a color that follows the theme.
const chevron = 'cursor-pointer appearance-none bg-no-repeat pr-7 bg-[length:5px_5px] bg-[position:right_15px_center,right_10px_center] bg-[image:linear-gradient(45deg,transparent_40%,var(--muted-foreground)_40%_60%,transparent_60%),linear-gradient(-45deg,transparent_40%,var(--muted-foreground)_40%_60%,transparent_60%)]'

// The native select, so that its menu and keyboard behavior stay those of the platform.
export function Select({ className, ...props }: ComponentProps<'select'>) {
  // The arrow comes last: a caller's own padding must not put text under it.
  return <select data-slot="select" className={cn(control, className, chevron)} {...props} />
}
