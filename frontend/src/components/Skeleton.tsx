import { cn } from '../lib/utils'

const bar = 'block rounded-md bg-foreground/8 motion-safe:animate-pulse'

// The shape of what is coming: list rows, lines of text or fields, or one block.
export function Skeleton({ shape = 'rows', count = 3 }: { shape?: 'rows' | 'lines' | 'block'; count?: number }) {
  return <div data-slot="skeleton" className="py-2">
    <span className="sr-only">Loading</span>
    {Array.from({ length: shape === 'block' ? 1 : count }, (_, i) =>
      shape === 'rows' ? <span key={i} aria-hidden="true" className="flex min-h-[52px] flex-col justify-center gap-2 border-b border-border px-1">
        <span className={cn(bar, 'h-3 w-2/5')} /><span className={cn(bar, 'h-2.5 w-3/5')} />
      </span> : <span key={i} aria-hidden="true"
        className={cn(bar, shape === 'block' ? 'h-32 rounded-xl' : 'my-2.5 h-3', shape === 'lines' && i === count - 1 && 'w-3/5')} />)}
  </div>
}
