import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, Bell, BellRing, Binary, Building2, Cable, ChartColumn, ChevronRight, CircleCheck, CircleUser, EthernetPort, Globe, HeartPulse, LayoutDashboard, LayoutGrid, ListChecks, LogOut, MapPin, MessageSquareWarning, Menu as MenuIcon, MonitorDown, Moon, Network, Receipt, Route, ScrollText, Search as SearchIcon, Server, Settings, Sun, User as UserIcon, Wrench, type LucideIcon } from 'lucide-react'
import { useInstall } from '../lib/install'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link, NavLink, useLocation, useNavigate } from 'react-router-dom'
import { BrandIcon, Wordmark } from './Brand'
import { CommandPalette } from './CommandPalette'
import { useCurrentTitle } from './ui'
import { api, type TenantChoice, type User } from '../lib/api'
import { deviceName, type Alert, type Device } from '../lib/types'
import { ThemeContext, applyTheme, type Theme } from '../theme'
import { applyPreferences, EMPTY_PREFERENCES, STARTED } from '../lib/prefs'
import { useProfile, type TenantProfile } from '../lib/profile'
import { SETTINGS_PERMISSIONS } from '../lib/permissions'
import { brandName } from '../lib/brand'
import { openReport } from '../lib/errors'
import { ErrorBoundary } from './ErrorBoundary'
import { ReportProblem } from './ReportProblem'

const ROLE_NAME = { admin: 'Administrator', operator: 'Operator', viewer: 'Viewer' } as const

// Whether the window is in a width range now, and as it changes: a phone turned, a foldable opened.
function useMedia(query: string) {
  const [matches, setMatches] = useState(() => window.matchMedia(query).matches)
  useEffect(() => {
    const list = window.matchMedia(query)
    const changed = () => setMatches(list.matches)
    changed()
    list.addEventListener('change', changed)
    return () => list.removeEventListener('change', changed)
  }, [query])
  return matches
}

function SearchBox() {
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  return (
    <form role="search" className="top-search" onSubmit={event => { event.preventDefault(); if (query.trim()) navigate(`/search?q=${encodeURIComponent(query.trim())}`) }}>
      <input className="search" type="search" aria-label="Search devices, ports, addresses" placeholder="Search devices, ports, IPs" aria-keyshortcuts="Control+K" value={query} onChange={e => setQuery(e.target.value)} />
      <button type="button" className="search-hint" title="Jump to anything" aria-label="Open quick search" onClick={() => window.dispatchEvent(new Event('nocone:palette'))}><kbd>Ctrl K</kbd></button>
    </form>
  )
}

function Chevron() {
  return <svg className="chevron" viewBox="0 0 12 12" width="12" height="12" aria-hidden="true"><path d="M3 4.5 6 7.5 9 4.5" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" /></svg>
}

interface MenuItem {
  to: string
  label: string
  icon: LucideIcon
  end?: boolean
}

// Opens on click rather than hover, so it behaves the same with a mouse, a keyboard and a finger.
export function Menu({ label, align, active, children }: { label: ReactNode; align?: 'right'; active?: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const location = useLocation()
  useEffect(() => { setOpen(false) }, [location.pathname, location.search])
  useEffect(() => {
    if (!open) return
    const outside = (event: PointerEvent) => { if (!box.current?.contains(event.target as Node)) setOpen(false) }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      setOpen(false)
      box.current?.querySelector('button')?.focus()
    }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('keydown', escape)
    }
  }, [open])
  return (
    <div className={`menu${open ? ' open' : ''}`} ref={box}>
      <button type="button" className={`menu-button${active ? ' on' : ''}`} aria-expanded={open} aria-haspopup="true" onClick={() => setOpen(!open)}>{label}<Chevron /></button>
      {open && <div className={`menu-list${align === 'right' ? ' right' : ''}`}>{children}</div>}
    </div>
  )
}

const remember = (key: string, value: string) => {
  try {
    localStorage.setItem(key, value)
  } catch {
    // It just won't be remembered.
  }
}

const recall = (key: string) => {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

const matches = (pathname: string, item: MenuItem) => (item.end ? pathname === item.to : pathname === item.to || pathname.startsWith(`${item.to}/`))

function SideGroup({ label, icon: Icon, items, badge, tight, onOpenMenu }: { label: string; icon: LucideIcon; items: MenuItem[]; badge?: ReactNode; tight: boolean; onOpenMenu: () => void }) {
  const { pathname } = useLocation()
  const active = items.some(item => matches(pathname, item))
  const [wanted, setWanted] = useState<boolean | null>(null)
  const open = wanted ?? active
  const group = useRef<HTMLDivElement>(null)
  // A section opened near the bottom of the menu would add its links out of sight, so the menu
  // scrolls just enough to show them, keeping the section's own heading in view.
  useEffect(() => {
    if (!wanted) return
    const el = group.current
    const menu = el?.closest<HTMLElement>('.side')
    if (!el || !menu) return
    const item = el.getBoundingClientRect()
    const box = menu.getBoundingClientRect()
    const below = item.bottom - box.bottom + 8
    if (below > 0) menu.scrollBy({ top: Math.min(below, item.top - box.top - 8), behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
  }, [wanted])
  return (
    <div className="side-group" ref={group}>
      <button type="button" className={`side-head${active && tight ? ' side-link active' : ''}`} title={tight ? label : undefined} aria-label={tight ? label : undefined} aria-expanded={!tight && open} onClick={() => { if (tight) { onOpenMenu(); setWanted(true) } else setWanted(!open) }}>
        <Icon size={17} aria-hidden="true" /><span className="side-text">{label}</span>{badge}<ChevronRight className="chev" size={14} aria-hidden="true" />
      </button>
      {open && !tight && <div className="side-sub">{items.map(item => <NavLink key={item.to} to={item.to} end={item.end}>{item.label}</NavLink>)}</div>}
    </div>
  )
}

function SideLink({ to, label, icon: Icon, tight }: { to: string; label: string; icon: LucideIcon; tight: boolean }) {
  return <NavLink className="side-link" to={to} title={tight ? label : undefined} aria-label={tight ? label : undefined}><Icon size={17} aria-hidden="true" /><span className="side-text">{label}</span></NavLink>
}

const CRUMB_NAMES: Record<string, string> = {
  dashboard: 'Dashboards', graph: 'Graph history', devices: 'Devices', ports: 'Ports', fleet: 'Health', connections: 'Connections', locations: 'Locations', services: 'Service checks', bills: 'Traffic accounting', new: 'New', edit: 'Edit', discover: 'Discover', 'custom-oids': 'Custom OIDs', 'port-rules': 'Port rules', 'setup-rules': 'Setup rules', 'device-fields': 'Device fields', 'syslog-filters': 'Syslog filters', checks: 'Automatic checks', branding: 'Branding', 'audit-forwarding': 'Audit forwarding', 'config-rules': 'Configuration rules', downtime: 'Downtime calendar',
  alerts: 'Alerts', rules: 'Rules', checkers: 'Rules', log: 'History', syslog: 'Syslog rules', contacts: 'Contacts', variables: 'Variables', 'custom-metrics': 'Custom metrics', templates: 'Templates', actions: 'Response actions', problems: 'Problems', ddos: 'DDoS attacks', maintenance: 'Maintenance', logs: 'Logs', map: 'Map', reports: 'Reports', settings: 'Settings', account: 'Your account', search: 'Search', profiles: 'Device support', health: 'System health',
  paths: 'Path monitor', locate: 'Find a host', ipam: 'IPAM', subnets: 'Subnets', clients: 'Clients', vlans: 'VLANs', vrfs: 'VRFs', calculator: 'Calculator', dns: 'DNS lookup', import: 'Import', fields: 'Custom fields', check: 'Address check',
}
const IS_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-/

// Where you are, from the address, with real names rather than IDs.
function Breadcrumbs() {
  const { pathname } = useLocation()
  const title = useCurrentTitle()
  const parts = pathname.split('/').filter(Boolean)
  const deviceId = parts[0] === 'devices' && IS_ID.test(parts[1] ?? '') ? parts[1] : ''
  const device = useQuery({ queryKey: ['device', deviceId], queryFn: () => api.get<Device>(`/devices/${deviceId}`), enabled: Boolean(deviceId) && parts.length > 2 })
  const profile = useProfile()
  const crumbs = parts.map((part, i) => {
    const under = parts.slice(0, i + 1).join('/')
    // An address like /ipam/subnets only exists as the IPAM list itself.
    const to = under === 'ipam/subnets' ? '/ipam' : `/${under}`
    const last = i === parts.length - 1
    let label = CRUMB_NAMES[part] ?? part.charAt(0).toUpperCase() + part.slice(1)
    if (IS_ID.test(part)) label = part === deviceId && !last ? (device.data ? deviceName(device.data) : '…') : title
    if (under === 'ipam/services') label = 'Services'
    if (under === 'settings/ddos') label = 'DDoS protection'
    if (under === 'ipam/clients') label = profile.plural
    return { to, label }
  })
  return (
    <nav className="crumbs" aria-label="Breadcrumb">
      <ol>
        <li>{parts.length ? <Link to="/">Overview</Link> : <span aria-current="page">Network overview</span>}</li>
        {crumbs.map((c, i) => <li key={c.to}>{i === crumbs.length - 1 ? <span aria-current="page">{c.label}</span> : <Link to={c.to}>{c.label}</Link>}</li>)}
      </ol>
    </nav>
  )
}

function Toaster() {
  const [text, setText] = useState('')
  const [seen, setSeen] = useState(0)
  useEffect(() => {
    const show = (event: Event) => {
      setText((event as CustomEvent<string>).detail)
      setSeen(n => n + 1)
    }
    window.addEventListener('nocone:toast', show)
    return () => window.removeEventListener('nocone:toast', show)
  }, [])
  useEffect(() => {
    if (!text) return
    const timer = setTimeout(() => setText(''), 2600)
    return () => clearTimeout(timer)
  }, [text, seen])
  return <div className="toast-area" role="status" aria-live="polite">{text && <div className="toast" key={seen}><CircleCheck size={16} aria-hidden="true" />{text}</div>}</div>
}

export function Shell({ user, canAddDevice, children }: { user: User; canAddDevice: boolean; children: ReactNode }) {
  const queryClient = useQueryClient()
  const location = useLocation()
  const [theme, setTheme] = useState<Theme>(() => document.documentElement.dataset.theme as Theme)
  const [drawer, setDrawer] = useState(false)
  const [tight, setTight] = useState(() => recall('nocone-side-tight') === '1')
  useEffect(() => { setDrawer(false) }, [location.pathname])
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000 })
  const version = useQuery({ queryKey: ['version'], queryFn: () => api.get<{ version: string }>('/version'), refetchInterval: 300_000 })
  const tenants = useQuery({ queryKey: ['my-tenants'], queryFn: () => api.get<TenantChoice[]>('/auth/tenants'), staleTime: 60_000 })
  // A new tenant means different devices, alerts and settings everywhere, so start afresh.
  const switchTenant = useMutation({ mutationFn: (id: string) => api.post('/auth/tenant', { tenant_id: id }), onSuccess: () => window.location.assign('/') })
  const away = !!user.home_tenant_id && user.home_tenant_id !== user.tenant_id
  const firing = alerts.data?.length ?? 0
  const isAdmin = user.role === 'admin'
  const canSettings = isAdmin || (!user.scoped && SETTINGS_PERMISSIONS.some(p => user.permissions?.includes(p)))
  const install = useInstall()
  async function signOut() {
    try {
      await api.post('/auth/logout')
    } catch {
      // Clear the local view either way; the server session still expires by itself.
    }
    try {
      sessionStorage.removeItem(STARTED)
    } catch {
      // Nothing to clear.
    }
    queryClient.removeQueries({ queryKey: ['preferences'] })
    applyPreferences(EMPTY_PREFERENCES)
    queryClient.setQueryData(['me'], null)
    queryClient.removeQueries({ predicate: query => query.queryKey[0] !== 'me' })
  }
  function toggleTheme() {
    const next = theme === 'dark' ? 'light' : 'dark'
    applyTheme(next, true)
    setTheme(next)
  }
  const profile = useProfile()
  const deviceItems: MenuItem[] = [
    { to: '/devices', label: 'All devices', icon: Server, end: true },
    { to: '/ports', label: 'Ports', icon: EthernetPort },
    { to: '/fleet', label: 'Health', icon: HeartPulse },
    { to: '/connections', label: 'Connections', icon: Cable },
    { to: '/locations', label: 'Locations', icon: MapPin },
    { to: '/services', label: 'Service checks', icon: Globe },
    ...(profile.billing ? [{ to: '/bills', label: 'Traffic accounting', icon: Receipt }] : []),
    { to: '/devices/templates', label: 'Templates', icon: Binary },
    { to: '/devices/custom-metrics', label: 'Custom metrics', icon: Binary },
    { to: '/devices/custom-oids', label: 'Custom OIDs', icon: Binary },
  ]
  // A phone has a bar of tabs along the bottom, and the menu is a drawer. A foldable opened out, or
  // a small tablet, keeps the menu as a rail of icons that opens as a drawer over the page.
  const phone = useMedia('(max-width:700px)')
  const rail = useMedia('(min-width:701px) and (max-width:1100px)')
  const sideTight = rail ? !drawer : tight && !phone
  const toggleSide = () => {
    if (phone || rail) { setDrawer(!drawer); return }
    setTight(!tight)
    remember('nocone-side-tight', tight ? '0' : '1')
  }
  const openSide = () => { if (rail) { setDrawer(true); return } setTight(false); remember('nocone-side-tight', '0') }
  const ipamItems: MenuItem[] = [
    { to: '/ipam', label: 'Subnets', icon: Binary, end: true }, { to: '/ipam/subnets', label: '', icon: Binary },
    { to: '/ipam/clients', label: profile.plural, icon: Binary }, { to: '/ipam/services', label: 'Services', icon: Binary }, { to: '/ipam/vlans', label: 'VLANs', icon: Binary }, { to: '/ipam/vrfs', label: 'VRFs', icon: Binary },
    { to: '/ipam/check', label: 'Address check', icon: Binary }, { to: '/ipam/calculator', label: 'Calculator', icon: Binary }, { to: '/ipam/dns', label: 'DNS lookup', icon: Binary }, { to: '/ipam/import', label: 'Import', icon: Binary }, { to: '/ipam/fields', label: 'Custom fields', icon: Binary },
  ].filter(item => item.label)
  return (
    <>
      <header className="top">
        <button type="button" className="top-toggle" aria-label={sideTight ? 'Expand the menu' : 'Collapse the menu'} aria-expanded={drawer || !sideTight} onClick={toggleSide}><MenuIcon size={18} aria-hidden="true" /></button>
        <NavLink className="brand" to="/" aria-label={`${brandName()} home`}><BrandIcon /><Wordmark /></NavLink>
        <SearchBox />
        <button type="button" className="top-find" aria-label="Search" onClick={() => window.dispatchEvent(new Event('nocone:palette'))}><SearchIcon size={18} aria-hidden="true" /></button>
        {away && <span className="tenant-chip" title={`You're working in ${user.organization}, not your own tenant`}><Building2 size={14} aria-hidden="true" />{user.organization} ({ROLE_NAME[user.role].toLowerCase()})</span>}
        <Menu align="right" label={<><CircleUser size={18} aria-hidden="true" /><span className="user-name">{user.display_name || user.username}</span></>}>
          <div className="menu-note">
            <strong>{user.display_name || user.username}</strong>
            {user.organization && <span>{user.organization}</span>}
          </div>
          {(tenants.data?.length ?? 0) > 1 && (
            <div className="menu-tenants" role="group" aria-label="Tenant to work in">
              <span className="menu-label">Work in</span>
              {tenants.data?.map(t => (
                <button key={t.id} type="button" aria-pressed={t.current} disabled={t.current || switchTenant.isPending} onClick={() => switchTenant.mutate(t.id)}>
                  <Building2 size={15} aria-hidden="true" /><span className="menu-tenant-name">{t.organization}</span><span className="menu-tenant-role">{t.home ? 'yours' : ROLE_NAME[t.role]}</span>
                </button>
              ))}
            </div>
          )}
          <NavLink to="/account" end><UserIcon size={15} aria-hidden="true" />Your account</NavLink>
          <button type="button" onClick={toggleTheme}>{theme === 'dark' ? <Sun size={15} aria-hidden="true" /> : <Moon size={15} aria-hidden="true" />}{theme === 'dark' ? 'Use light mode' : 'Use dark mode'}</button>
          {install && <button type="button" onClick={install}><MonitorDown size={15} aria-hidden="true" />Install as an app</button>}
          <button type="button" onClick={openReport}><MessageSquareWarning size={15} aria-hidden="true" />Report a problem</button>
          <button type="button" onClick={signOut}><LogOut size={15} aria-hidden="true" />Sign out</button>
        </Menu>
      </header>
      <CommandPalette pages={[
        { label: 'Network overview', to: '/', group: 'Overview', keywords: 'home dashboard' }, { label: 'Dashboards', to: '/dashboard', group: 'Overview' },
        ...deviceItems.map(i => ({ label: i.label, to: i.to, group: 'Devices' })),
        ...(canAddDevice ? [{ label: 'Add a device', to: '/devices/new', group: 'Devices', keywords: 'new create' }, { label: 'Discover devices', to: '/devices/discover', group: 'Devices', keywords: 'scan find' }, { label: 'Custom OIDs', to: '/devices/custom-oids', group: 'Devices', keywords: 'snmp oid graph custom' }, { label: 'Downtime calendar', to: '/reports/downtime', group: 'Reports', keywords: 'sla availability outage month' }, { label: 'Wall screen', to: '/wall', group: 'Overview', keywords: 'tv noc screen display kiosk' }] : []),
        { label: 'What needs attention', to: '/alerts', group: 'Alerts', keywords: 'alerts active problems' }, { label: 'Problems and resolved ones', to: '/problems', group: 'Alerts' }, { label: 'Alert rules', to: '/alerts/rules', group: 'Alerts', keywords: 'checkers' }, { label: 'DDoS attacks', to: '/ddos', group: 'Alerts', keywords: 'ddos attack flood netflow' }, { label: 'Maintenance', to: '/maintenance', group: 'Alerts' }, { label: 'Logs', to: '/logs', group: 'Alerts', keywords: 'events syslog traps' },
        { label: 'Map', to: '/map', group: 'Network', keywords: 'topology' }, { label: 'Find a host', to: '/locate', group: 'Network', keywords: 'where plugged mac ip port switch locate' }, { label: 'Reports', to: '/reports', group: 'Network' },
        ...(user.scoped ? [] : [{ label: 'Path monitor', to: '/paths', group: 'Network', keywords: 'traceroute ping' }, ...ipamItems.map(i => ({ label: i.label, to: i.to, group: 'IPAM', keywords: 'ip address' }))]),
        ...(canSettings ? [{ label: 'Settings', to: '/settings', group: 'Settings' }] : []),
        { label: 'Your account', to: '/account', group: 'Settings', keywords: 'password profile' },
        ...(user.platform_admin ? [{ label: 'System health', to: '/settings/health', group: 'Settings', keywords: 'errors crash support bug problem report' }] : []),
      ]} />
      <Toaster />
      <ReportProblem user={user} version={version.data?.version} />
      <div className="app-frame">
        <nav className={`side${sideTight ? ' tight' : ''}${drawer ? ' open' : ''}`} aria-label="Main">
          <SideGroup label="Overview" icon={LayoutDashboard} tight={sideTight} onOpenMenu={openSide} items={[{ to: '/', label: 'Network overview', icon: Activity, end: true }, { to: '/dashboard', label: 'Dashboards', icon: LayoutGrid }]} />
          <SideGroup label="Devices" icon={Server} tight={sideTight} onOpenMenu={openSide} items={deviceItems} />
          <SideGroup label="Alerts" icon={Bell} tight={sideTight} onOpenMenu={openSide} badge={firing > 0 ? <span className="badge" aria-label={`${firing} active`}>{firing}</span> : undefined}
            items={[{ to: '/alerts', label: 'What needs attention', icon: BellRing, end: true }, { to: '/alerts/rules', label: 'Alert rules', icon: ListChecks }, { to: '/ddos', label: 'DDoS attacks', icon: ListChecks }, { to: '/maintenance', label: 'Maintenance', icon: Wrench }, { to: '/logs', label: 'Logs', icon: ScrollText }]} />
          <SideLink to="/map" label="Map" icon={Network} tight={sideTight} />
          <SideLink to="/locate" label="Find a host" icon={Cable} tight={sideTight} />
          {!user.scoped && <SideLink to="/paths" label="Path monitor" icon={Route} tight={sideTight} />}
          {!user.scoped && <SideGroup label="IPAM" icon={Binary} tight={sideTight} onOpenMenu={openSide} items={ipamItems} />}
          <SideLink to="/reports" label="Reports" icon={ChartColumn} tight={sideTight} />
          <div className="side-foot">
            {canSettings && <SideLink to="/settings" label="Settings" icon={Settings} tight={sideTight} />}
            {version.data && <span className="side-version" title={`${brandName()} version ${version.data.version}`}>{sideTight ? '' : `${brandName()} `}{version.data.version === 'dev' ? 'dev' : `v${version.data.version}`}</span>}
          </div>
        </nav>
        {drawer && <button type="button" className="side-scrim" aria-label="Close the menu" onClick={() => setDrawer(false)} />}
        <div className="app-main">
          <Breadcrumbs />
          <ThemeContext.Provider value={theme}>
            <main>{user.role === 'admin' && <UsageBanner tenant={user.tenant_id} />}<ErrorBoundary resetKey={location.pathname}>{children}</ErrorBoundary></main>
          </ThemeContext.Provider>
        </div>
      </div>
      {/* On a phone the places people go most sit under the thumb. Everything else is in the menu. */}
      <nav className="tabbar" aria-label="Quick">
        <NavLink to="/" end><Activity size={20} aria-hidden="true" /><span>Overview</span></NavLink>
        <NavLink to="/alerts"><span className="tabbar-icon"><Bell size={20} aria-hidden="true" />{firing > 0 && <b className="badge" aria-label={`${firing} active`}>{firing > 99 ? '99+' : firing}</b>}</span><span>Alerts</span></NavLink>
        <NavLink to="/devices"><Server size={20} aria-hidden="true" /><span>Devices</span></NavLink>
        <button type="button" onClick={() => window.dispatchEvent(new Event('nocone:palette'))}><SearchIcon size={20} aria-hidden="true" /><span>Search</span></button>
        <button type="button" aria-expanded={drawer} onClick={() => setDrawer(!drawer)}><MenuIcon size={20} aria-hidden="true" /><span>Menu</span></button>
      </nav>
    </>
  )
}

// UsageBanner asks an administrator, once, how they use NOCOne, so its words fit them.
function UsageBanner({ tenant }: { tenant: string }) {
  const profile = useQuery({ queryKey: ['tenant-profile'], queryFn: () => api.get<TenantProfile>('/tenant/profile'), staleTime: 300_000 })
  const key = `nocone-usage-later-${tenant}`
  const [later, setLater] = useState(() => {
    try {
      return localStorage.getItem(key) === '1'
    } catch {
      return false
    }
  })
  const { pathname } = useLocation()
  if (!profile.data || profile.data.org_type || later || pathname !== '/') return null
  return (
    <div className="usage-banner" role="status">
      <span>Is this a service provider's network, with customers, or a data centre's, with projects? Choose, so {brandName()} uses your words.</span>
      <span className="actions">
        <Link className="btn primary" to="/settings/general">Choose</Link>
        <button type="button" className="btn" onClick={() => { setLater(true); try { localStorage.setItem(key, '1') } catch { /* it asks again next time */ } }}>Later</button>
      </span>
    </div>
  )
}
