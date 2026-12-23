// What the screens use of @wailsio/runtime, plus a way to send an event.
type Listener = (event: { name: string; data: unknown }) => void

const listeners = new Map<string, Set<Listener>>()

export const Events = {
  On(name: string, listener: Listener) {
    const set = listeners.get(name) ?? new Set<Listener>()
    listeners.set(name, set.add(listener))
    return () => { set.delete(listener) }
  },
}

export function emit(name: string, data: unknown) {
  listeners.get(name)?.forEach(listener => listener({ name, data }))
}
