import { api } from './api'

export interface PushDevice { id: string; label: string; service: string; created_at: string; last_sent_at: string | null; last_error: string }
export interface PushState { public_key: string; devices: PushDevice[] }

/** Whether this browser can receive notifications at all. An iPhone can only once the app is on the home screen. */
export function pushSupported(): boolean {
  return 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window
}

function keyBytes(base64url: string): Uint8Array<ArrayBuffer> {
  const padded = base64url.replaceAll('-', '+').replaceAll('_', '/').padEnd(Math.ceil(base64url.length / 4) * 4, '=')
  const raw = atob(padded)
  const out = new Uint8Array(new ArrayBuffer(raw.length))
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i)
  return out
}

// A name people recognise in a list of their own devices, made from what the browser says it is.
function deviceLabel(): string {
  const ua = navigator.userAgent
  const browser = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : 'Browser'
  const system = /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iPhone or iPad' : /Windows/.test(ua) ? 'Windows' : /Mac OS X/.test(ua) ? 'Mac' : /CrOS/.test(ua) ? 'Chromebook' : /Linux/.test(ua) ? 'Linux' : 'this device'
  const installed = window.matchMedia('(display-mode: standalone)').matches ? 'App' : browser
  return `${installed} on ${system}`
}

/** The subscription this browser holds now, if any. */
export async function currentSubscription(): Promise<PushSubscription | null> {
  if (!pushSupported()) return null
  const registration = await navigator.serviceWorker.getRegistration()
  return (await registration?.pushManager.getSubscription()) ?? null
}

/** Asks for permission, subscribes this browser and tells the server. Throws with words for the person. */
export async function turnOnPush(publicKey: string): Promise<void> {
  const permission = await Notification.requestPermission()
  if (permission !== 'granted') throw new Error('Notifications are blocked for this site. Allow them in the browser\'s site settings, then try again.')
  const registration = await navigator.serviceWorker.ready
  // A subscription made for another server key can't be used, so it is replaced.
  const old = await registration.pushManager.getSubscription()
  if (old) await old.unsubscribe()
  let subscription: PushSubscription
  try {
    subscription = await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(publicKey) })
  } catch {
    throw new Error("This browser couldn't register for notifications. Check that notifications are allowed for this site and that the browser can reach the internet, then try again.")
  }
  const json = subscription.toJSON()
  try {
    await api.post('/push/devices', { endpoint: json.endpoint, keys: json.keys, label: deviceLabel() })
  } catch (e) {
    await subscription.unsubscribe()
    throw e
  }
}

/** Turns notifications off in this browser and forgets it on the server. */
export async function turnOffPush(): Promise<void> {
  const subscription = await currentSubscription()
  if (!subscription) return
  await api.post('/push/devices/remove', { endpoint: subscription.endpoint })
  await subscription.unsubscribe()
}
