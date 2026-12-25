import type { ComponentProps } from 'react'
import { cn } from '../lib/utils'

// The way back: a quiet link whose text, not its box, starts at the side padding. Its row is low,
// so its focus ring stands close: further out, the top of the page would cut it.
const back = '[&_:is([data-back],[data-page-start])]:-ml-[5px] [&_:is([data-back],[data-page-start])]:focus-visible:outline-offset-0 [&_:is([data-back],[data-page-start])]:text-muted-foreground [&_:is([data-back],[data-page-start])]:hover:text-foreground'

// The title belongs to the page, not to a bar. With only the way back, the header is one low row
// above the title that follows it.
export function PageHeader({ className, ...props }: ComponentProps<'header'>) {
  return <header className={cn('flex flex-none flex-wrap items-center gap-x-3 gap-y-1 px-6 pt-4 pb-3 text-[13px] text-muted-foreground not-has-[h2]:min-h-8 not-has-[h2]:py-0 narrow:px-4 narrow:pt-3 narrow:pb-2 [&_h2]:min-w-0 [&_h2]:grow [&_h2]:basis-32 [&_h2]:text-[22px] [&_h2]:tracking-[-.02em] [&_h2]:text-foreground', back, className)}
    {...props} />
}
