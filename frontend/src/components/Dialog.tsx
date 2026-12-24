import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { cn } from '../lib/utils'

// An item of a menu is gone with its menu, so focus goes back to what opened the menu.
function openerOf(el: Element | null) {
  const menu = el?.closest('[role="menu"]')
  return menu ? document.getElementById(menu.getAttribute('aria-labelledby') ?? '') : el
}

// Open while mounted. Escape asks to close. Focus starts on the first control and goes back to
// the opener, so put the safe action first.
export function Dialog({ title, actions, onClose, className, children }: {
  title: string
  actions?: ReactNode
  onClose: () => void
  className?: string
  children?: ReactNode
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const heading = useId()
  // Read while rendering: what the dialog holds may take focus before the effect.
  const [opener] = useState(() => openerOf(document.activeElement))
  useLayoutEffect(() => {
    const el = dialog.current!
    if (el.showModal) el.showModal()
    else el.setAttribute('open', '')
    return () => {
      el.close?.()
      if (opener instanceof HTMLElement && opener.isConnected) opener.focus()
    }
  }, [opener])

  return <dialog ref={dialog} aria-labelledby={heading} onCancel={event => {
    // A file input inside also sends `cancel`, which bubbles, when its picker is dismissed.
    if (event.target !== event.currentTarget) return
    event.preventDefault()
    onClose()
  }}
    className={cn('m-auto max-h-[90vh] w-[min(480px,94vw)] flex-col overflow-hidden rounded-[10px] border border-border bg-background p-0 text-[13px] text-foreground wrap-anywhere open:flex backdrop:bg-[#10142675]', className)}>
    <h2 id={heading} className="flex-none border-b border-border px-5 py-3 text-[15px] tracking-[-.2px]">{title}</h2>
    <div className="scroll flex-auto px-5 py-4">{children}</div>
    {actions && <div className="flex flex-none flex-wrap justify-end gap-2 border-t border-border px-5 py-3">{actions}</div>}
  </dialog>
}
