// The shadcn/ui dropdown menu on Radix, with only the parts the screens use.
import { DropdownMenu as Radix } from 'radix-ui'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'
import { surface, useDialogContainer } from './popup'

export const DropdownMenu = Radix.Root
export const DropdownMenuTrigger = Radix.Trigger

export function DropdownMenuContent({ className, ...props }: ComponentProps<typeof Radix.Content>) {
  const [container, anchor] = useDialogContainer()
  return <>
    <span hidden ref={anchor} />
    <Radix.Portal container={container}>
      <Radix.Content data-slot="dropdown-menu-content" sideOffset={4} collisionPadding={8}
        className={cn(surface, 'max-h-(--radix-dropdown-menu-content-available-height) max-w-(--radix-dropdown-menu-content-available-width) min-w-40 overflow-y-auto p-1', className)}
        {...props} />
    </Radix.Portal>
  </>
}

export function DropdownMenuItem({ className, variant, ...props }: ComponentProps<typeof Radix.Item> & { variant?: 'destructive' }) {
  return <Radix.Item data-slot="dropdown-menu-item" data-variant={variant}
    className={cn('flex cursor-pointer items-center gap-2 rounded-sm px-2 py-1.5 data-disabled:cursor-default data-disabled:opacity-45 data-highlighted:bg-accent',
      variant === 'destructive' ? 'text-destructive' : 'data-highlighted:text-accent-foreground', className)}
    {...props} />
}
