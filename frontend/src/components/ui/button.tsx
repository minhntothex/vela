import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

// Every variant sets its own background, text and border color: the `button`
// rules in theme.css fill in whatever a utility leaves unset.
const buttonVariants = cva(
  'm-0 inline-flex cursor-pointer items-center justify-center gap-2 border text-[13px] font-medium whitespace-nowrap focus-visible:outline-3 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:cursor-default disabled:opacity-45',
  {
    variants: {
      variant: {
        default: 'border-transparent bg-primary text-primary-foreground hover:enabled:brightness-108',
        outline: 'border-input bg-card text-foreground hover:enabled:bg-muted',
        destructive: 'border-input bg-card text-destructive hover:enabled:bg-muted',
        link: 'border-transparent bg-transparent text-primary hover:enabled:bg-muted',
        ghost: 'border-transparent bg-transparent text-foreground hover:enabled:bg-border',
      },
      size: {
        default: 'h-8 rounded-md px-[11px]',
        icon: 'size-8 rounded-md p-0',
      },
    },
    compoundVariants: [{ variant: 'link', className: 'h-auto rounded-sm px-1 py-0.5 font-medium' }],
    defaultVariants: { variant: 'default', size: 'default' },
  },
)

// For a link button that starts a line under text: its text, not its box with the 1px border and
// 4px of padding, lines up with the text above. The box, and so the hit area and the ring, moves.
export const flush = 'self-start -ml-[5px]'

export function Button({ className, variant, size, ...props }: ComponentProps<'button'> & VariantProps<typeof buttonVariants>) {
  return <button data-slot="button" className={cn(buttonVariants({ variant, size }), className)} {...props} />
}
