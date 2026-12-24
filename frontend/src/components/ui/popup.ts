import { useCallback, useState } from 'react'

// The look shared by menus and popovers.
export const surface = 'z-50 rounded-md border border-border bg-background text-[13px] text-foreground shadow-md'

// A modal dialog makes all outside it inert, so a popup opened in one is drawn inside it.
// Render `<span hidden ref={anchor} />` beside the trigger and pass `container` to the portal.
export function useDialogContainer() {
  const [container, set] = useState<HTMLElement>()
  const anchor = useCallback((el: HTMLElement | null) => { if (el) set(el.closest('dialog') ?? undefined) }, [])
  return [container, anchor] as const
}
