import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { Link, NavLink, Outlet } from 'react-router-dom'
import { Card, usePageTitle } from '../components/ui'
import { api, type User } from '../lib/api'

interface TenantSettings {
  organization: string
  default_poll_interval_s: number
  idle_minutes: number | null
  require_two_factor: boolean
  event_retention_days: number | null
  alert_retention_days: number | null
}

const SECTIONS: { title: string; platform?: boolean; items: { to: string; label: string }[] }[] = [
  { title: 'Organization', items: [{ to: '/settings/general', label: 'General' }, { to: '/settings/security', label: 'Security' }, { to: '/settings/data', label: 'Data and history' }] },
  { title: 'People', items: [{ to: '/settings/users', label: 'Users' }, { to: '/settings/roles', label: 'Roles' }, { to: '/settings/groups', label: 'Device groups' }] },
  { title: 'Monitoring', items: [{ to: '/settings/notifications', label: 'Notifications' }, { to: '/settings/collectors', label: 'Remote collectors' }, { to: '/settings/profiles', label: 'Device support' }] },
  { title: 'Records', items: [{ to: '/settings/audit', label: 'Audit log' }] },
  { title: 'Installation', platform: true, items: [{ to: '/settings/tenants', label: 'Tenants' }, { to: '/settings/system', label: 'System' }] },
]

export function SettingsLayout({ user }: { user: User }) {
  return (
    <div className="settings">
      <nav className="settings-nav" aria-label="Settings">
        <h1>Settings</h1>
        {SECTIONS.filter(s => !s.platform || user.platform_admin).map(section => (
          <div key={section.title}>
            <h2>{section.title}</h2>
            {section.items.map(item => <NavLink key={item.to} to={item.to}>{item.label}</NavLink>)}
          </div>
        ))}
      </nav>
      <div className="settings-body"><Outlet /></div>
    </div>
  )
}

// One form per page, working on a copy, so that nothing changes until it's saved.
function useTenantSettings() {
  const queryClient = useQueryClient()
  const saved = useQuery({ queryKey: ['tenant-settings'], queryFn: () => api.get<TenantSettings>('/settings') })
  const [draft, setDraft] = useState<TenantSettings | null>(null)
  useEffect(() => { if (saved.data) setDraft(saved.data) }, [saved.data])
  const save = useMutation({
    mutationFn: (next: TenantSettings) => api.put<TenantSettings>('/settings', next),
    onSuccess: result => {
      queryClient.setQueryData(['tenant-settings'], result)
      queryClient.invalidateQueries({ queryKey: ['me'] })
    },
  })
  const dirty = !!draft && !!saved.data && JSON.stringify(draft) !== JSON.stringify(saved.data)
  return { saved, draft, setDraft, save, dirty }
}

function SettingsForm({ title, sub, state, children }: { title: string; sub: string; state: ReturnType<typeof useTenantSettings>; children: (draft: TenantSettings, set: (change: Partial<TenantSettings>) => void) => ReactNode }) {
  usePageTitle(title)
  const { saved, draft, setDraft, save, dirty } = state
  function submit(event: FormEvent) {
    event.preventDefault()
    if (draft) save.mutate(draft)
  }
  return (
    <>
      <div className="head"><h1>{title}<span className="sub">{sub}</span></h1></div>
      {saved.isPending && <p role="status">Loading…</p>}
      {saved.isError && <div className="notice" role="alert">{saved.error.message}</div>}
      {draft && (
        <form className="form settings-form" onSubmit={submit}>
          {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
          {children(draft, change => { save.reset(); setDraft({ ...draft, ...change }) })}
          <div className="form-actions">
            <button className="btn primary" disabled={!dirty || save.isPending}>{save.isPending ? 'Saving…' : 'Save changes'}</button>
            {dirty && <button className="btn" type="button" onClick={() => saved.data && setDraft(saved.data)}>Discard</button>}
            {save.isSuccess && !dirty && <span className="saved" role="status">Saved</span>}
          </div>
        </form>
      )}
    </>
  )
}

const optionalNumber = (text: string) => (text === '' ? null : Number(text))

export function GeneralSettings() {
  const state = useTenantSettings()
  return (
    <SettingsForm title="General" sub="How this organization appears, and defaults for new devices." state={state}>
      {(draft, set) => (
        <>
          <Card title="Organization">
            <label className="field">Organization name
              <input className="input" maxLength={128} value={draft.organization} onChange={e => set({ organization: e.target.value })} />
              <small className="hint">Shown in the account menu.</small>
            </label>
          </Card>
          <Card title="New devices">
            <label className="field">Default poll interval, in seconds
              <input className="input" type="number" required min={5} max={3600} value={draft.default_poll_interval_s} onChange={e => set({ default_poll_interval_s: Number(e.target.value) })} />
              <small className="hint">Used when a device is added without its own interval, including by discovery. Devices already added keep theirs.</small>
            </label>
          </Card>
        </>
      )}
    </SettingsForm>
  )
}

export function SecuritySettings({ user }: { user: User }) {
  const state = useTenantSettings()
  return (
    <SettingsForm title="Security" sub="Sign-in rules for everyone in this organization." state={state}>
      {(draft, set) => (
        <>
          <Card title="Sessions">
            <label className="field">Sign people out after this many idle minutes
              <input className="input" type="number" min={5} max={10080} placeholder="12 hours, the default" value={draft.idle_minutes ?? ''} onChange={e => set({ idle_minutes: optionalNumber(e.target.value) })} />
              <small className="hint">From 5 minutes to 7 days. It can shorten the installation's limit, not extend it. Leave it empty for the default.</small>
            </label>
          </Card>
          <Card title="Two-factor sign-in">
            <label className="check">
              <input type="checkbox" checked={draft.require_two_factor} disabled={!user.two_factor_enabled && !draft.require_two_factor} onChange={e => set({ require_two_factor: e.target.checked })} />
              Require it for every local account
            </label>
            <small className="hint">Anyone without it must set it up before doing anything else. Accounts using single sign-on are left to their provider, and API tokens aren't affected.</small>
            {!user.two_factor_enabled && <p className="warn" style={{ marginTop: 10 }}>Turn it on for your own account first, so that you aren't locked out. <Link to="/account">Go to Your account</Link></p>}
          </Card>
        </>
      )}
    </SettingsForm>
  )
}

export function DataSettings() {
  const state = useTenantSettings()
  return (
    <SettingsForm title="Data and history" sub="How long records are kept before they're removed for good." state={state}>
      {(draft, set) => (
        <Card title="History kept">
          <label className="field">Keep device events for this many days
            <input className="input" type="number" min={7} max={3650} placeholder="365, the default" value={draft.event_retention_days ?? ''} onChange={e => set({ event_retention_days: optionalNumber(e.target.value) })} />
          </label>
          <label className="field">Keep resolved alerts for this many days
            <input className="input" type="number" min={7} max={3650} placeholder="365, the default" value={draft.alert_retention_days ?? ''} onChange={e => set({ alert_retention_days: optionalNumber(e.target.value) })} />
            <small className="hint">Anything older is removed within the hour. Open alerts are always kept, and so is the audit log. Graph history is set for the whole installation.</small>
          </label>
        </Card>
      )}
    </SettingsForm>
  )
}

interface Toggle {
  name: string
  on: boolean
}

interface ServerSettings {
  roles: string[]
  session_idle_hours: number
  session_max_hours: number
  secure_cookies: boolean
  built_in_tls: boolean
  trusted_proxies: number
  metric_spool: boolean
  prometheus_endpoint: boolean
  tracing: boolean
  listeners: Toggle[]
  sign_in: Toggle[]
  integrations: Toggle[]
}

const onOff = (on: boolean) => (on ? 'On' : 'Off')

function Toggles({ title, items }: { title: string; items: Toggle[] }) {
  return (
    <Card className="s4" title={title}>
      <dl className="facts single">
        {items.map(item => <div key={item.name}><dt>{item.name}</dt><dd>{onOff(item.on)}</dd></div>)}
      </dl>
    </Card>
  )
}

export function SystemSettings() {
  usePageTitle('System')
  const settings = useQuery({ queryKey: ['settings'], queryFn: () => api.get<ServerSettings>('/platform/settings') })
  const s = settings.data
  return (
    <>
      <div className="head"><h1>System<span className="sub">How this installation runs. These apply to every tenant and are set in the server's configuration, so they're shown here but not changed here.</span></h1></div>
      {settings.isPending && <p role="status">Loading…</p>}
      {settings.isError && <div className="notice" role="alert">{settings.error.message}</div>}
      {s && (
        <div className="grid">
          <Card className="s12" title="This server">
            <dl className="facts">
              <div><dt>Runs</dt><dd>{s.roles.join(', ') || 'Nothing'}</dd></div>
              <div><dt>Signed out after idle</dt><dd>{s.session_idle_hours} hours</dd></div>
              <div><dt>Longest session</dt><dd>{s.session_max_hours} hours</dd></div>
              <div><dt>Secure cookies</dt><dd>{onOff(s.secure_cookies)}</dd></div>
              <div><dt>Built-in HTTPS</dt><dd>{onOff(s.built_in_tls)}</dd></div>
              <div><dt>Trusted proxies</dt><dd>{s.trusted_proxies}</dd></div>
              <div><dt>Metrics held on disk during outages</dt><dd>{onOff(s.metric_spool)}</dd></div>
              <div><dt>Prometheus endpoint</dt><dd>{onOff(s.prometheus_endpoint)}</dd></div>
              <div><dt>Tracing</dt><dd>{onOff(s.tracing)}</dd></div>
            </dl>
          </Card>
          <Toggles title="Receiving from devices" items={s.listeners} />
          <Toggles title="Sign-in" items={s.sign_in} />
          <Toggles title="Integrations" items={s.integrations} />
        </div>
      )}
    </>
  )
}
