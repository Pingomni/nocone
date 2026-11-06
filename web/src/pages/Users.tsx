import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { Confirm, usePageTitle } from '../components/ui'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { UserPlus } from 'lucide-react'
import { api, type User } from '../lib/api'
import { ago } from '../lib/format'
import { deviceName, type AccessEntry, type Account, type CustomRole, type Device, type DeviceGroup } from '../lib/types'

const ROLES = [['admin', 'Administrator'], ['operator', 'Operator'], ['viewer', 'Viewer']] as const

function RoleSelect({ value, onChange, disabled, label, custom = [] }: { value: string; onChange: (role: Account['role']) => void; disabled?: boolean; label?: string; custom?: CustomRole[] }) {
  return (
    <select className="input compact" aria-label={label} disabled={disabled} value={value} onChange={e => onChange(e.target.value as Account['role'])}>
      {ROLES.map(([role, text]) => <option key={role} value={role}>{text}</option>)}
      {custom.map(role => <option key={role.id} value={`custom:${role.id}`}>{role.name}</option>)}
    </select>
  )
}

function PasswordDialog({ user, onClose, onSaved }: { user: Account | null; onClose: () => void; onSaved: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const reset = useMutation({
    mutationFn: () => api.post(`/users/${user?.id}/password`, { password }),
    onSuccess: () => { setPassword(''); setError(''); onSaved() },
    onError: e => setError(e.message),
  })
  useEffect(() => {
    if (user) ref.current?.showModal()
    else ref.current?.close()
  }, [user])
  return (
    <dialog ref={ref} onCancel={onClose}>
      <h2>Reset password for {user?.username}</h2>
      <form className="form" onSubmit={e => { e.preventDefault(); reset.mutate() }}>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Temporary password <span className="hint">At least 12 characters. They must change it at next sign-in, and their sessions end now.</span>
          <input className="input" type="password" required minLength={12} autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} />
        </label>
        <div className="form-actions">
          <button className="btn primary" disabled={reset.isPending}>Reset password</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
        </div>
      </form>
    </dialog>
  )
}

function accessSummary(user: Account): string {
  if (!user.scoped) return 'All devices'
  const groups = user.access.filter(a => a.kind === 'group').length
  const devices = user.access.filter(a => a.kind === 'device').length
  const view = user.access.filter(a => a.view_only).length
  if (groups + devices === 0) return 'No devices'
  const parts = []
  if (groups) parts.push(`${groups} ${groups === 1 ? 'group' : 'groups'}`)
  if (devices) parts.push(`${devices} ${devices === 1 ? 'device' : 'devices'}`)
  return parts.join(', ') + (view ? (view === groups + devices ? ', view only' : `, ${view} view only`) : '')
}


// AccessDialog chooses what a user can reach: everything, or some groups and devices, each in full
// (their role applies) or to view only.
function AccessDialog({ user, groups, devices, onClose, onSaved }: { user: Account | null; groups: DeviceGroup[]; devices: Device[]; onClose: () => void; onSaved: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  // The dialog is keyed by user, so these start from the chosen user's access.
  const [scoped, setScoped] = useState(() => user?.scoped ?? false)
  const [entries, setEntries] = useState<AccessEntry[]>(() => user?.access ?? [])
  const [adding, setAdding] = useState('')
  const [find, setFind] = useState('')
  useEffect(() => {
    if (user) ref.current?.showModal()
    else ref.current?.close()
  }, [user])
  const save = useMutation({
    mutationFn: () => api.put(`/users/${user?.id}/scope`, { scoped, access: scoped ? entries : [] }),
    onSuccess: () => { onSaved(); onClose() },
  })
  const groupName = new Map(groups.map(g => [g.id, g.name]))
  const deviceLabel = new Map(devices.map(d => [d.id, deviceName(d)]))
  const taken = new Set(entries.map(e => e.id))
  const choices = [
    ...groups.filter(g => !taken.has(g.id)).map(g => ({ value: `group:${g.id}`, label: `Group: ${g.name}` })),
    ...devices.filter(d => !taken.has(d.id)).map(d => ({ value: `device:${d.id}`, label: `${deviceName(d)} (${d.host})` })),
  ].filter(c => !find || c.label.toLowerCase().includes(find.toLowerCase()))
  function add() {
    const [kind, id] = adding.split(':') as ['group' | 'device', string]
    if (!id) return
    setEntries([...entries, { kind, id, view_only: false }])
    setAdding('')
  }
  return (
    <dialog ref={ref} onCancel={onClose} className="access-dialog">
      <h2>What {user?.username} can reach</h2>
      <form className="form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <div className="segmented" role="group" aria-label="Which devices">
          <button type="button" aria-pressed={!scoped} onClick={() => setScoped(false)}>Every device</button>
          <button type="button" aria-pressed={scoped} onClick={() => setScoped(true)}>Only these</button>
        </div>
        {!scoped && <p className="dim">They see and work on every device, as their role allows.</p>}
        {scoped && (
          <>
            <p className="dim">Full use means their role applies to it. View only means they can look but not change, poll or acknowledge anything.</p>
            {entries.length === 0 && <p className="access-empty">Nothing yet, so they would see no devices.</p>}
            <ul className="access-list">
              {entries.map((e, i) => (
                <li key={e.id}>
                  <span className="access-name">{e.kind === 'group' ? <>Group <b>{groupName.get(e.id) ?? 'deleted group'}</b></> : <b>{deviceLabel.get(e.id) ?? 'deleted device'}</b>}</span>
                  <select className="input compact" aria-label={`Level for ${e.kind === 'group' ? groupName.get(e.id) : deviceLabel.get(e.id)}`} value={e.view_only ? 'view' : 'full'} onChange={ev => setEntries(entries.map((x, j) => (j === i ? { ...x, view_only: ev.target.value === 'view' } : x)))}>
                    <option value="full">Full use</option>
                    <option value="view">View only</option>
                  </select>
                  <button type="button" className="btn small" aria-label="Remove" onClick={() => setEntries(entries.filter((_, j) => j !== i))}>Remove</button>
                </li>
              ))}
            </ul>
            <div className="access-add">
              <input className="input compact" type="search" placeholder="Find a group or device" aria-label="Find a group or device" value={find} onChange={e => setFind(e.target.value)} />
              <select className="input compact" aria-label="Group or device to add" value={adding} onChange={e => setAdding(e.target.value)}>
                <option value="">Choose…</option>
                {choices.slice(0, 300).map(c => <option key={c.value} value={c.value}>{c.label}</option>)}
              </select>
              <button type="button" className="btn" disabled={!adding} onClick={add}>Add</button>
            </div>
          </>
        )}
        <div className="form-actions">
          <button className="btn primary" disabled={save.isPending}>Save access</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
        </div>
      </form>
    </dialog>
  )
}

const ROLE_NAME: Record<Account['role'], string> = { admin: 'Administrator', operator: 'Operator', viewer: 'Viewer' }

export function Users({ me }: { me: User }) {
  usePageTitle('Users')
  const queryClient = useQueryClient()
  const users = useQuery({ queryKey: ['users'], queryFn: () => api.get<Account[]>('/users') })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const customRoles = useQuery({ queryKey: ['roles'], queryFn: () => api.get<{ roles: CustomRole[] }>('/roles') })
  const [editing, setEditing] = useState<Account | 'new' | null>(null)
  const [accessFor, setAccessFor] = useState<Account | null>(null)
  const [resetting, setResetting] = useState<Account | null>(null)
  const [clearing, setClearing] = useState<Account | null>(null)
  const [notice, setNotice] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['users'] })
  const roleName = (u: Account) => (u.custom_role_id ? customRoles.data?.roles.find(r => r.id === u.custom_role_id)?.name ?? 'Custom role' : ROLE_NAME[u.role])
  const clear2fa = useMutation({
    mutationFn: (u: Account) => api.delete(`/users/${u.id}/2fa`),
    onSuccess: (_d, u) => { setClearing(null); setNotice(`Two-factor sign-in reset for ${u.username}.`); refresh() },
    onError: e => { setClearing(null); setNotice(e.message) },
  })
  // The drawer shows the latest copy of the user it's open on.
  const current = editing && editing !== 'new' ? users.data?.find(u => u.id === editing.id) ?? editing : editing

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Users</h1>
          <p>Administrators manage everything, operators manage devices, and viewers can only look. Open someone to change their role, what they can reach, or their sign-in.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => setEditing('new')}><UserPlus size={15} aria-hidden="true" /> Add user</button>
      </div>
      {notice && <div className="saved" role="status" style={{ marginBottom: 12 }}>{notice}</div>}
      {users.isPending && <p role="status" className="loading">Loading…</p>}
      {users.isError && <div className="notice" role="alert">{users.error.message}</div>}
      {users.data && (
        <ul className="slist" aria-label="Users">
          {users.data.map(u => (
            <li key={u.id} className={u.disabled ? 'slist-row off' : 'slist-row'} onClick={() => setEditing(u)}>
              <div>
                <span className="slist-name">{u.display_name || u.username}{u.id === me.id && <small>you</small>}</span>
                {u.display_name && <span className="slist-sub">{u.username}</span>}
              </div>
              <div className="slist-facts">{roleName(u)}, {u.role === 'admin' ? 'every device' : accessSummary(u).replace(/^All devices$/, 'every device').replace(/^(\d)/, 'sees $1').toLowerCase()}</div>
              <div className="slist-flags">
                {u.disabled && <span className="flag off">Disabled</span>}
                {!u.disabled && u.must_change_password && <span className="flag warn">Must change password</span>}
                {u.two_factor_enabled && <span className="flag good">Two-factor</span>}
              </div>
              <div className="slist-side">
                <span className="slist-when" title="Last sign-in">{u.last_login_at ? ago(u.last_login_at) : 'Never signed in'}</span>
                <button type="button" className="btn small" aria-label={`Edit ${u.username}`} onClick={e => { e.stopPropagation(); setEditing(u) }}>Edit</button>
              </div>
            </li>
          ))}
        </ul>
      )}
      <UserDrawer key={current === 'new' ? 'new' : current?.id ?? 'closed'} user={current} me={me} customRoles={customRoles.data?.roles ?? []}
        onClose={() => setEditing(null)} onSaved={text => { setNotice(text); refresh() }}
        onAccess={u => setAccessFor(u)} onResetPassword={u => setResetting(u)} onResetTwoFactor={u => setClearing(u)} accessText={u => accessSummary(u)} />
      <AccessDialog key={accessFor?.id ?? 'none'} user={accessFor} groups={groups.data ?? []} devices={devices.data ?? []} onClose={() => setAccessFor(null)} onSaved={refresh} />
      <PasswordDialog user={resetting} onClose={() => setResetting(null)} onSaved={() => { setResetting(null); refresh() }} />
      <Confirm open={!!clearing} title={`Reset two-factor for ${clearing?.username}?`} body="They'll sign in with only a password until they set it up again. Use this if they've lost their authenticator and recovery codes." confirm="Reset two-factor" busy={clear2fa.isPending} onConfirm={() => clearing && clear2fa.mutate(clearing)} onCancel={() => setClearing(null)} />
    </>
  )
}

// UserDrawer adds someone, or changes one person: their name, role, what they reach and their sign-in.
function UserDrawer({ user, me, customRoles, onClose, onSaved, onAccess, onResetPassword, onResetTwoFactor, accessText }: {
  user: Account | 'new' | null
  me: User
  customRoles: CustomRole[]
  onClose: () => void
  onSaved: (notice: string) => void
  onAccess: (u: Account) => void
  onResetPassword: (u: Account) => void
  onResetTwoFactor: (u: Account) => void
  accessText: (u: Account) => string
}) {
  const adding = user === 'new'
  const existing = user && user !== 'new' ? user : null
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState(existing?.display_name ?? '')
  const [role, setRole] = useState<string>(existing ? (existing.custom_role_id ? `custom:${existing.custom_role_id}` : existing.role) : 'operator')
  const [password, setPassword] = useState('')
  const save = useMutation({
    mutationFn: async () => {
      if (adding) {
        await api.post('/users', { username, display_name: displayName, role, password })
        return `${username} added. They choose their own password at first sign-in.`
      }
      if (!existing) return ''
      if (role.startsWith('custom:')) {
        await api.patch(`/users/${existing.id}`, { display_name: displayName, role: existing.role, disabled: existing.disabled })
        await api.put(`/users/${existing.id}/custom-role`, { role_id: role.slice(7) })
      } else {
        await api.patch(`/users/${existing.id}`, { display_name: displayName, role, disabled: existing.disabled })
        if (existing.custom_role_id) await api.put(`/users/${existing.id}/custom-role`, { role_id: '' })
      }
      return `Changes to ${existing.username} saved.`
    },
    onSuccess: text => { onSaved(text); onClose() },
  })
  const toggle = useMutation({
    mutationFn: (u: Account) => api.patch(`/users/${u.id}`, { display_name: u.display_name, role: u.role, disabled: !u.disabled }),
    onSuccess: (_d, u) => { onSaved(u.disabled ? `${u.username} can sign in again.` : `${u.username} is disabled and signed out.`); onClose() },
  })
  const self = existing?.id === me.id
  return (
    <Drawer open={!!user} onClose={onClose} onSubmit={() => save.mutate()}
      title={adding ? 'Add user' : existing?.display_name || existing?.username || ''}
      sub={adding ? 'They sign in with a temporary password and choose their own.' : existing && <>{existing.display_name && <>{existing.username}, </>}{existing.last_login_at ? `last signed in ${ago(existing.last_login_at)}` : 'never signed in'}</>}
      footer={<>
        <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : adding ? 'Add user' : 'Save changes'}</button>
        <button type="button" className="btn" onClick={onClose}>Cancel</button>
      </>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      {toggle.isError && <div className="flash" role="alert">{toggle.error.message}</div>}
      {adding && <label className="field">Username<input className="input" required autoFocus spellCheck={false} autoCapitalize="none" autoComplete="off" value={username} onChange={e => setUsername(e.target.value)} /></label>}
      <label className="field">Display name<input className="input" autoComplete="off" value={displayName} onChange={e => setDisplayName(e.target.value)} placeholder="Optional" /></label>
      <label className="field">Role<RoleSelect value={role} onChange={r => setRole(r)} custom={customRoles} disabled={self} />{self && <span className="hint">You can't change your own role.</span>}</label>
      {adding && <label className="field">Temporary password<input className="input" type="password" required minLength={12} autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} /><span className="hint">12 or more characters. Give it to them yourself; they replace it when they first sign in.</span></label>}
      {existing && (
        <>
          <div className="field">Devices they can reach
            <div className="drawer-row"><span>{existing.role === 'admin' ? 'Every device (administrators always do)' : accessText(existing)}</span>{existing.role !== 'admin' && <button type="button" className="btn small" onClick={() => onAccess(existing)}>Change</button>}</div>
          </div>
          <div className="field">Two-factor sign-in
            <div className="drawer-row"><span>{existing.two_factor_enabled ? 'On' : 'Off. They can turn it on from their account.'}</span></div>
          </div>
          <DrawerDanger>
            <button type="button" className="btn" onClick={() => onResetPassword(existing)}>Reset password</button>
            {existing.two_factor_enabled && <button type="button" className="btn" onClick={() => onResetTwoFactor(existing)}>Reset two-factor</button>}
            {!self && <button type="button" className={existing.disabled ? 'btn' : 'btn danger'} disabled={toggle.isPending} onClick={() => toggle.mutate(existing)}>{existing.disabled ? 'Enable user' : 'Disable user'}</button>}
          </DrawerDanger>
        </>
      )}
    </Drawer>
  )
}
