import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeAll, expect, test, vi } from 'vitest'
import { Dialog } from './Dialog'
import { LoadState, useLoad } from './LoadState'
import { useFocusNext } from './navigation'
import { SearchMenu } from './SearchMenu'
import { Skeleton } from './Skeleton'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from './ui/dropdown-menu'

// jsdom has no layout, and the popups measure their trigger.
beforeAll(() => vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} }))
afterEach(cleanup)

function Names({ read }: { read: () => Promise<string[]> }) {
  const query = useLoad(read)
  return <>
    <button type="button" onClick={query.refresh}>Refresh</button>
    <LoadState query={query} name="the names" skeleton={<Skeleton />} empty={names => !names.length && 'No names yet.'}>
      {names => <p>{names.join()}</p>}
    </LoadState>
  </>
}

test('a load shows a skeleton, a failure, the empty message or the content, and keeps content when a refresh fails', async () => {
  const read = vi.fn<() => Promise<string[]>>().mockRejectedValueOnce(new Error('private details')).mockResolvedValueOnce([])
    .mockResolvedValueOnce(['Ada']).mockRejectedValueOnce(new Error('private details'))
  render(<Names read={read} />)
  screen.getByText('Loading')
  await screen.findByText('Could not load the names.')
  expect(screen.queryByText('Loading')).toBeNull()
  expect(screen.queryByText('No names yet.')).toBeNull()
  expect(screen.queryByText(/private details/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('No names yet.')
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByText('Ada')
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByRole('alert')
  screen.getByText('Ada')
})

test('a retry from the keyboard leaves focus on a control, whether it fails or works', async () => {
  let fail!: () => void
  const read = vi.fn<() => Promise<string[]>>().mockRejectedValueOnce(new Error('no'))
    .mockImplementationOnce(() => new Promise((_, reject) => { fail = () => reject(new Error('no')) }))
    .mockResolvedValueOnce(['Ada'])
  render(<Names read={read} />)
  const retry = await screen.findByRole('button', { name: 'Try again' })
  retry.focus()
  fireEvent.click(retry)
  // A browser may take focus from a button that is disabled while busy; jsdom does not.
  retry.blur()
  fail()
  await waitFor(() => expect(document.activeElement).toBe(retry))
  fireEvent.click(retry)
  await screen.findByText('Ada')
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Refresh' }))
})

function Removal({ onRemove }: { onRemove: () => void }) {
  const [open, setOpen] = useState(false)
  return <>
    <DropdownMenu>
      <DropdownMenuTrigger>More</DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem variant="destructive" onSelect={() => setOpen(true)}>Delete</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
    {open && <Dialog title="Delete it?" onClose={() => setOpen(false)}
      actions={<button type="button" onClick={onRemove}>Confirm</button>} />}
  </>
}

test('a dialog opened from a menu closes on Escape and returns focus to the menu button', async () => {
  render(<Removal onRemove={() => {}} />)
  const more = screen.getByRole('button', { name: 'More' })
  more.focus()
  fireEvent.keyDown(more, { key: 'Enter' })
  const item = await screen.findByRole('menuitem', { name: 'Delete' })
  await waitFor(() => expect(document.activeElement).toBe(item))
  fireEvent.keyDown(item, { key: 'Enter' })
  const dialog = await screen.findByRole('dialog', { name: 'Delete it?' })
  // Escape reaches a modal dialog as `cancel`.
  fireEvent(dialog, new Event('cancel', { cancelable: true }))
  expect(screen.queryByRole('dialog')).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(more))
})

test('a menu inside a dialog is drawn inside it, and Escape closes only the menu', async () => {
  const onClose = vi.fn()
  render(<Dialog title="Run" onClose={onClose}>
    <DropdownMenu>
      <DropdownMenuTrigger>More</DropdownMenuTrigger>
      <DropdownMenuContent><DropdownMenuItem>Copy</DropdownMenuItem></DropdownMenuContent>
    </DropdownMenu>
  </Dialog>)
  const more = screen.getByRole('button', { name: 'More' })
  fireEvent.keyDown(more, { key: 'Enter' })
  const menu = await screen.findByRole('menu')
  expect(screen.getByRole('dialog').contains(menu)).toBe(true)
  // The menu takes the key, so the browser is not left to close the dialog with it.
  expect(fireEvent.keyDown(menu, { key: 'Escape' })).toBe(false)
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  expect(onClose).not.toHaveBeenCalled()
})

test('a dismissed file picker does not close the dialog around it', () => {
  const onClose = vi.fn()
  render(<Dialog title="Import" onClose={onClose}><input type="file" aria-label="File" /></Dialog>)
  fireEvent(screen.getByLabelText('File'), new Event('cancel', { bubbles: true }))
  expect(onClose).not.toHaveBeenCalled()
})

test('a search menu loads when it opens, narrows its list, moves with the arrows and picks with Enter', async () => {
  const onPick = vi.fn()
  const load = vi.fn(async () => [{ id: 'a', name: 'Atlas' }, { id: 'b', name: 'Beacon' }])
  render(<SearchMenu label="Projects" trigger={<button type="button">All projects</button>} onPick={onPick}
    load={load} empty="No project yet." />)
  const trigger = screen.getByRole('button', { name: 'All projects' })
  expect(load).not.toHaveBeenCalled()
  fireEvent.click(trigger)
  const popup = await screen.findByRole('dialog', { name: 'Projects' })
  const field = within(popup).getByRole('searchbox', { name: 'Search projects' })
  await waitFor(() => expect(document.activeElement).toBe(field))
  await within(popup).findByRole('button', { name: 'Atlas' })
  fireEvent.keyDown(field, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(within(popup).getByRole('button', { name: 'Atlas' }))
  fireEvent.change(field, { target: { value: 'zzz' } })
  within(popup).getByText('No matches.')
  fireEvent.change(field, { target: { value: 'bea' } })
  expect(within(popup).queryByRole('button', { name: 'Atlas' })).toBeNull()
  fireEvent.keyDown(field, { key: 'Enter' })
  expect(onPick).toHaveBeenCalledWith({ id: 'b', name: 'Beacon' })
  expect(screen.queryByRole('dialog')).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(trigger))
})

function Swap() {
  const focusNext = useFocusNext()
  const [done, set] = useState(false)
  return done ? <p tabIndex={0}>Done</p>
    : <button type="button" onClick={() => { focusNext('p'); setTimeout(() => set(true)) }}>Go</button>
}

// Moved later, a check of focus races the drawing on a busy machine, and so can a key press.
test('focus moves in the same change that removes the used control', async () => {
  render(<Swap />)
  const focused: (Element | null)[] = []
  const observer = new MutationObserver(() => { focused.push(document.activeElement) })
  observer.observe(document.body, { subtree: true, childList: true })
  const button = screen.getByRole('button', { name: 'Go' })
  button.focus()
  fireEvent.click(button)
  const done = await screen.findByText('Done')
  observer.disconnect()
  expect(focused[0]).toBe(done)
})
