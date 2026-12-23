import type { ComponentProps } from 'react'

// The left padding leaves room for the sidebar button, which the shell lays over every header.
// Below 1000 px there is no button.
export function PageHeader(props: ComponentProps<'header'>) {
  return <header className="flex min-h-[46px] flex-none flex-wrap items-center gap-x-3 gap-y-1 border-b border-border bg-muted py-1 pr-5 pl-[54px] text-[13px] text-muted-foreground narrow:pl-5 [&_h2]:min-w-0 [&_h2]:grow [&_h2]:basis-32 [&_h2]:text-[15px] [&_h2]:tracking-[-.2px] [&_h2]:text-foreground"
    {...props} />
}
