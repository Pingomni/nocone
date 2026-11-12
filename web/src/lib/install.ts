import { useSyncExternalStore } from 'react'

// Browsers that can install the app say so with an event, once, early. It is kept so a menu
// item can offer the install later.
interface InstallPrompt extends Event {
  prompt: () => Promise<void>
  userChoice: Promise<{ outcome: 'accepted' | 'dismissed' }>
}

let pending: InstallPrompt | null = null
const listeners = new Set<() => void>()
const changed = () => listeners.forEach(fn => fn())

export function watchInstall() {
  window.addEventListener('beforeinstallprompt', event => {
    event.preventDefault()
    pending = event as InstallPrompt
    changed()
  })
  window.addEventListener('appinstalled', () => {
    pending = null
    changed()
  })
}

/** Returns a function that asks to install the app, or null where it can't be installed or already is. */
export function useInstall(): (() => void) | null {
  const prompt = useSyncExternalStore(
    fn => { listeners.add(fn); return () => listeners.delete(fn) },
    () => pending,
  )
  if (!prompt) return null
  return () => {
    void prompt.prompt()
    void prompt.userChoice.then(() => { pending = null; changed() })
  }
}
