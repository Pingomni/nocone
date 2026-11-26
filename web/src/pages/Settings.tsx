import { SystemServices } from './SystemConfig'
import { UsageCard } from '../components/UsageCard'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight, Boxes, Building2, Download, Palette, ShieldAlert, FileCheck, ClipboardList, Cpu, Database, HardDrive, KeyRound, Filter, Tags, ListChecks, ListPlus, Send, SquareSplitHorizontal, Shield, Stethoscope, SlidersHorizontal, RadioTower, Terminal, Users, type LucideIcon } from 'lucide-react'
import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { Link, Navigate, NavLink, Outlet, useLocation } from 'react-router-dom'
import { Card, Status, usePageTitle } from '../components/ui'
import { api, type User } from '../lib/api'
import { ago, count } from '../lib/format'
import { brandName } from '../lib/brand'

interface TenantSettings {
  organization: string
  default_poll_interval_s: number
  idle_minutes: number | null
  require_two_factor: boolean
  event_retention_days: number | null
  alert_retention_days: number | null
  syslog_retention_days: number | null
  syslog_keep_severity: number
}

// perm is the permission that opens a page to someone who isn't an administrator. Pages without
// one are an administrator's alone.
const SECTIONS: { title: string; platform?: boolean; items: { to: string; label: string; icon: LucideIcon; perm?: string }[] }[] = [
  { title: 'Organization', items: [{ to: '/settings/general', label: 'General', icon: SlidersHorizontal }, { to: '/settings/security', label: 'Security', icon: Shield }, { to: '/settings/data', label: 'Data and history', icon: Database }, { to: '/settings/device-fields', label: 'Device fields', icon: Tags, perm: 'devices.fields' }] },
  { title: 'People', items: [{ to: '/settings/users', label: 'Users', icon: Users }, { to: '/settings/roles', label: 'Roles', icon: KeyRound }, { to: '/settings/groups', label: 'Device groups', icon: Boxes, perm: 'devices.groups' }] },
  { title: 'Monitoring', items: [{ to: '/settings/checks', label: 'Automatic checks', icon: ListChecks, perm: 'checks.settings' }, { to: '/settings/ddos', label: 'DDoS protection', icon: ShieldAlert, perm: 'ddos.settings' }, { to: '/settings/port-rules', label: 'Port rules', icon: SquareSplitHorizontal }, { to: '/settings/setup-rules', label: 'Setup rules', icon: ListPlus }, { to: '/settings/config-rules', label: 'Configuration rules', icon: FileCheck, perm: 'config.view' }, { to: '/settings/syslog', label: 'Syslog', icon: Terminal }, { to: '/settings/syslog-filters', label: 'Syslog filters', icon: Filter, perm: 'syslog.filters' }, { to: '/settings/notifications', label: 'Notifications', icon: Send, perm: 'notifications.manage' }, { to: '/settings/collectors', label: 'Remote collectors', icon: RadioTower, perm: 'collectors.manage' }, { to: '/settings/profiles', label: 'Device support', icon: Cpu }] },
  { title: 'Records', items: [{ to: '/settings/audit', label: 'Audit log', icon: ClipboardList, perm: 'audit.view' }, { to: '/settings/audit-forwarding', label: 'Audit forwarding', icon: Send, perm: 'audit.forward' }] },
  { title: 'Installation', platform: true, items: [{ to: '/settings/tenants', label: 'Tenants', icon: Building2 }, { to: '/settings/system', label: 'System', icon: HardDrive }, { to: '/settings/branding', label: 'Branding', icon: Palette }, { to: '/settings/updates', label: 'Updates', icon: Download }, { to: '/settings/health', label: 'System health', icon: Stethoscope }] },
]

export { SETTINGS_PERMISSIONS } from '../lib/permissions'

function visibleSections(user: User) {
  const admin = user.role === 'admin'
  return SECTIONS.filter(s => !s.platform || user.platform_admin)
    .map(s => ({ ...s, items: s.items.filter(i => admin || (!user.scoped && !!i.perm && !!user.permissions?.includes(i.perm))) }))
    .filter(s => s.items.length > 0)
}

/** The first settings page this person may open. */
export const firstSetting = (user: User) => visibleSections(user)[0]?.items[0]?.to ?? '/account'

// A phone shows settings the way a phone's own settings app does: a list of every section on its own
// page, and each section on a page of its own with a way back. A wider screen keeps the list beside
// the section. Sideways scrolling through twenty sections was no way to find one.
const NARROW = '(max-width:820px)'

export function SettingsHome({ user }: { user: User }) {
  if (!window.matchMedia(NARROW).matches) return <Navigate to={firstSetting(user)} replace />
  return null
}

export function SettingsLayout({ user }: { user: User }) {
  const { pathname } = useLocation()
  const home = pathname.replace(/\/+$/, '') === '/settings'
  const sections = visibleSections(user)
  const current = sections.flatMap(section => section.items.map(item => ({ ...item, section: section.title }))).find(item => pathname.startsWith(item.to))
  return (
    <div className={`settings${home ? ' settings-home' : ''}`}>
      {!home && (
        <Link className="settings-back" to="/settings">
          <ChevronLeft size={18} aria-hidden="true" />
          <span>Settings{current && <small>{current.section}</small>}</span>
        </Link>
      )}
      <nav className="settings-nav" aria-label="Settings">
        <h1>Settings</h1>
        {sections.map(section => (
          <div key={section.title}>
            <h2>{section.title}</h2>
            {section.items.map(item => <NavLink key={item.to} to={item.to}><item.icon size={15} aria-hidden="true" /><span>{item.label}</span><ChevronRight className="settings-go" size={16} aria-hidden="true" /></NavLink>)}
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

function SettingsForm({ title, sub, state, before, after, children }: { title: string; sub: string; state: ReturnType<typeof useTenantSettings>; before?: ReactNode; after?: ReactNode; children: (draft: TenantSettings, set: (change: Partial<TenantSettings>) => void) => ReactNode }) {
  usePageTitle(title)
  const { saved, draft, setDraft, save, dirty } = state
  function submit(event: FormEvent) {
    event.preventDefault()
    if (draft) save.mutate(draft)
  }
  return (
    <>
      <div className="head"><h1>{title}<span className="sub">{sub}</span></h1></div>
      {before && <div className="settings-form settings-before">{before}</div>}
      {saved.isPending && <p role="status" className="loading">Loading…</p>}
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
      {after && <div className="settings-form settings-after">{after}</div>}
    </>
  )
}

const optionalNumber = (text: string) => (text === '' ? null : Number(text))

export function GeneralSettings() {
  const state = useTenantSettings()
  return (
    <SettingsForm title="General" sub={`How this organization uses ${brandName()}, how it appears, and defaults for new devices.`} state={state} before={<UsageCard />}>
      {(draft, set) => (
        <>
          <Card title="Name">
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
              Require it for everyone who signs in with a password
            </label>
            <small className="hint">Anyone without it, including directory (LDAP) accounts, must set it up before doing anything else, and their API tokens stop working until they do. Accounts using single sign-on are left to their provider.</small>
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
            <input className="input" type="number" min={7} max={3650} placeholder="3650, the default" value={draft.event_retention_days ?? ''} onChange={e => set({ event_retention_days: optionalNumber(e.target.value) })} />
          </label>
          <label className="field">Keep resolved alerts for this many days
            <input className="input" type="number" min={7} max={3650} placeholder="3650, the default" value={draft.alert_retention_days ?? ''} onChange={e => set({ alert_retention_days: optionalNumber(e.target.value) })} />
            <small className="hint">Anything older is removed within the hour. Open alerts are always kept, and so is the audit log. Graph history is set for the whole installation.</small>
          </label>
        </Card>
      )}
    </SettingsForm>
  )
}

interface ListenerState {
  listening: boolean
  port: number
  error: string
  fixed: boolean
}

interface SyslogAdmin {
  settings: { udp_enabled: boolean; udp_port: number; tcp_enabled: boolean; tcp_port: number }
  receives_here: boolean
  status?: {
    udp: ListenerState
    tcp: ListenerState
    received: number
    unknown: number
    filtered: number
    dropped: number
    ignored: { address: string; messages: number; last_seen: string }[]
  }
}

const SYSLOG_LEVELS = ['Emergency', 'Alert', 'Critical', 'Error', 'Warning', 'Notice', 'Info', 'Debug']

function listenerText(state: ListenerState | undefined, enabled: boolean) {
  if (state?.error) return <Status kind="critical">Couldn't listen: {state.error}</Status>
  if (state?.listening) return <Status kind="good">Listening on port {state.port}{state.fixed ? ', set in the server configuration' : ''}</Status>
  if (enabled) return <Status kind="warning">Starting…</Status>
  return <Status kind="off">Off</Status>
}

function SyslogListeners() {
  const queryClient = useQueryClient()
  const server = useQuery({ queryKey: ['syslog-admin'], queryFn: () => api.get<SyslogAdmin>('/platform/syslog'), refetchInterval: 5_000 })
  const [draft, setDraft] = useState<SyslogAdmin['settings'] | null>(null)
  useEffect(() => { if (server.data && !draft) setDraft(server.data.settings) }, [server.data, draft])
  const save = useMutation({
    mutationFn: (next: SyslogAdmin['settings']) => api.put('/platform/syslog', next),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['syslog-admin'] }),
  })
  const dirty = !!draft && !!server.data && JSON.stringify(draft) !== JSON.stringify(server.data.settings)
  const status = server.data?.status
  const host = window.location.hostname
  const example = status?.udp.listening ? status.udp.port : draft?.udp_port ?? 514
  return (
    <>
      <Card title="Listeners" note="For the whole installation">
        {server.isError && <div className="notice" role="alert">{server.error.message}</div>}
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        {server.data && !server.data.receives_here && <div className="warn" style={{ marginBottom: 10 }}>This server doesn't receive syslog, as its roles leave that to other servers. Settings still apply to them.</div>}
        {draft && (
          <form className="form" onSubmit={e => { e.preventDefault(); save.mutate(draft) }}>
            <div className="syslog-listener">
              <label className="check"><input type="checkbox" checked={draft.udp_enabled} disabled={status?.udp.fixed} onChange={e => setDraft({ ...draft, udp_enabled: e.target.checked })} /> Receive over UDP</label>
              <label className="field">Port<input className="input" type="number" min={1} max={65535} required disabled={status?.udp.fixed} value={draft.udp_port} onChange={e => setDraft({ ...draft, udp_port: Number(e.target.value) })} /></label>
              <div>{listenerText(status?.udp, draft.udp_enabled)}</div>
            </div>
            <div className="syslog-listener">
              <label className="check"><input type="checkbox" checked={draft.tcp_enabled} disabled={status?.tcp.fixed} onChange={e => setDraft({ ...draft, tcp_enabled: e.target.checked })} /> Receive over TCP</label>
              <label className="field">Port<input className="input" type="number" min={1} max={65535} required disabled={status?.tcp.fixed} value={draft.tcp_port} onChange={e => setDraft({ ...draft, tcp_port: Number(e.target.value) })} /></label>
              <div>{listenerText(status?.tcp, draft.tcp_enabled)}</div>
            </div>
            <div className="form-actions"><button className="btn primary" disabled={!dirty || save.isPending}>{save.isPending ? 'Saving…' : 'Save changes'}</button></div>
          </form>
        )}
        <p className="warn" style={{ marginTop: 12 }}>Only addresses of known devices are stored, but syslog has no password, so anyone can send to an open port, and could pretend to be one of your devices. Use your firewall to allow it from your network equipment only.</p>
      </Card>
      {status && (
        <Card title="Received since this server started">
          <dl className="facts">
            <div><dt>Received</dt><dd>{count(status.received)}</dd></div>
            <div><dt>From unknown addresses</dt><dd>{count(status.unknown)}</dd></div>
            <div><dt>Below the severity kept</dt><dd>{count(status.filtered)}</dd></div>
            <div><dt>Lost because of overload</dt><dd>{count(status.dropped)}</dd></div>
          </dl>
          {status.ignored.length > 0 && (
            <>
              <h3 className="settings-sub">Ignored addresses</h3>
              <p className="dim" style={{ marginTop: 0 }}>These sent messages but aren't devices here. A device sending from another address than the one it was added with appears in this list.</p>
              <div className="tbl"><table>
                <thead><tr><th>Address</th><th className="num">Messages</th><th>Last seen</th></tr></thead>
                <tbody>{status.ignored.map(source => <tr key={source.address}><td className="mono">{source.address}</td><td className="num">{count(source.messages)}</td><td>{ago(source.last_seen)}</td></tr>)}</tbody>
              </table></div>
            </>
          )}
        </Card>
      )}
      <Card title="Point your devices here">
        <p className="dim" style={{ marginTop: 0 }}>Send from the address each device was added with.</p>
        <h3 className="settings-sub">MikroTik RouterOS</h3>
        <pre className="config-text">/system logging action add name=nocone target=remote remote={host} remote-port={example}{'\n'}/system logging add action=nocone topics=info,warning,error,critical</pre>
        <h3 className="settings-sub">Cisco IOS</h3>
        <pre className="config-text">logging host {host} transport udp port {example}{'\n'}logging trap informational</pre>
        <h3 className="settings-sub">Linux, with rsyslog</h3>
        <pre className="config-text">*.* @{host}:{example}</pre>
      </Card>
    </>
  )
}

export function SyslogSettings({ user }: { user: User }) {
  const state = useTenantSettings()
  return (
    <SettingsForm title="Syslog" sub="Receive log messages from your devices, and choose what to keep." state={state} after={user.platform_admin ? <SyslogListeners /> : undefined}>
      {(draft, set) => (
        <Card title="What to keep" note="For this organization">
          <label className="field">Keep messages of this severity and worse
            <select className="input" value={draft.syslog_keep_severity} onChange={e => set({ syslog_keep_severity: Number(e.target.value) })}>
              {SYSLOG_LEVELS.map((name, i) => <option key={name} value={i}>{i === 7 ? 'Everything, including debug' : name}</option>)}
            </select>
            <small className="hint">Anything less serious is discarded when it arrives. Applies within a minute.</small>
          </label>
          <label className="field">Keep messages for this many days
            <input className="input" type="number" min={1} max={365} placeholder="30, the default" value={draft.syslog_retention_days ?? ''} onChange={e => set({ syslog_retention_days: optionalNumber(e.target.value) })} />
            <small className="hint">Syslog can grow quickly on a busy network, so a long period needs plenty of disk.</small>
          </label>
          {!user.platform_admin && <p className="dim" style={{ marginBottom: 0 }}>Turning listeners on is for your platform administrator.</p>}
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

export function SystemSettings() {
  usePageTitle('System')
  const settings = useQuery({ queryKey: ['settings'], queryFn: () => api.get<ServerSettings>('/platform/settings') })
  const s = settings.data
  return (
    <>
      <div className="head"><h1>System<span className="sub">How this installation runs. These apply to every tenant. What the server's config file sets can't be changed here.</span></h1></div>
      {settings.isPending && <p role="status" className="loading">Loading…</p>}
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
        </div>
      )}
      <div className="config-section"><SystemServices /></div>
    </>
  )
}
