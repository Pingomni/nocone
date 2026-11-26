export class ApiError extends Error {
  readonly status: number
  readonly data: { restart?: boolean; can_force?: boolean; code?: string } | null
  constructor(status: number, message: string, data: ApiError['data'] = null) {
    super(message)
    this.status = status
    this.data = data
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(`/api/v1${path}`, {
      method,
      credentials: 'same-origin',
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, "Can't reach the server. Check your connection and try again.")
  }
  if (res.status === 204) {
    confirmWrite(method, path)
    return undefined as T
  }
  const data = await res.json().catch(() => null)
  if (!res.ok) throw new ApiError(res.status, data?.error ?? 'Something went wrong. Try again.', data)
  confirmWrite(method, path)
  return data as T
}

// Requests that either look something up, or show their own result or none: no "Saved" for these.
const QUIET = /^\/(auth|problem-reports|dashboards|account\/dashboard|overview\/layout)|\/(test|once|scan|discover|run|poll|dns|lookup|next|import|resolve|close)(\/|$)/

// Says a change worked, because a form that just closes leaves people wondering.
function confirmWrite(method: string, path: string) {
  if (method === 'GET' || QUIET.test(path)) return
  const text = method === 'DELETE' ? 'Deleted' : path.endsWith('/ack') ? 'Acknowledged' : path.endsWith('/ignore') ? 'Notifications updated' : 'Saved'
  window.dispatchEvent(new CustomEvent('nocone:toast', { detail: text }))
}

export const api = {
  get: <T>(path: string) => request<T>('GET', path),
  post: <T>(path: string, body?: unknown) => request<T>('POST', path, body),
  patch: <T>(path: string, body?: unknown) => request<T>('PATCH', path, body),
  put: <T>(path: string, body?: unknown) => request<T>('PUT', path, body),
  delete: <T>(path: string) => request<T>('DELETE', path),
}

export interface User {
  id: string
  tenant_id: string
  username: string
  display_name: string
  role: 'admin' | 'operator' | 'viewer'
  must_change_password: boolean
  scoped: boolean
  two_factor_enabled: boolean
  permissions?: string[] | null
  platform_admin?: boolean
  organization?: string
  two_factor_setup_required?: boolean
  /** The account's own tenant; differs from tenant_id while working in another one. */
  home_tenant_id?: string
}

export interface TenantChoice {
  id: string
  organization: string
  role: 'admin' | 'operator' | 'viewer'
  home: boolean
  current: boolean
}
