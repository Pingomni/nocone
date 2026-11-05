import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Receipt, Activity, Bell, BellRing, Binary, Cable, ChartColumn, CircleUser, EthernetPort, Globe, HeartPulse, LayoutDashboard, LayoutGrid, ListChecks, LogOut, MapPin, Menu as MenuIcon, Moon, Network, Plus, Radar, ScrollText, Server, Settings, Stethoscope, Sun, User as UserIcon, Wrench, type LucideIcon } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { NavLink, useLocation, useNavigate } from 'react-router-dom'
import { BrandIcon, Wordmark } from './Brand'
import { api, type User } from '../lib/api'
import type { Alert } from '../lib/types'
import { ThemeContext, applyTheme, type Theme } from '../theme'

function SearchBox() {
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  return (
    <form role="search" className="top-search" onSubmit={event => { event.preventDefault(); if (query.trim()) navigate(`/search?q=${encodeURIComponent(query.trim())}`) }}>
      <input className="search" type="search" aria-label="Search devices, ports, addresses" placeholder="Search devices, ports, IPs" value={query} onChange={e => setQuery(e.target.value)} />
    </form>
  )
}

function Chevron() {
  return <svg className="chevron" viewBox="0 0 12 12" aria-hidden="true"><path d="M3 4.5 6 7.5 9 4.5" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" /></svg>
}

interface MenuItem {
  to: string
  label: string
  icon: LucideIcon
  end?: boolean
}

// Opens on click rather than hover, so it behaves the same with a mouse, a keyboard and a finger.
function Menu({ label, align, active, children }: { label: ReactNode; align?: 'right'; active?: boolean; children: ReactNode }) {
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

function NavMenu({ label, icon: Icon, items, badge }: { label: string; icon: LucideIcon; items: MenuItem[]; badge?: ReactNode }) {
  const { pathname } = useLocation()
  const matches = (item: MenuItem) => (item.end ? pathname === item.to : pathname === item.to || pathname.startsWith(`${item.to}/`))
  return (
    <Menu label={<><Icon size={16} aria-hidden="true" />{label}{badge}</>} active={items.some(matches)}>
      {items.map(item => <NavLink key={item.to} to={item.to} end={item.end}><item.icon size={15} aria-hidden="true" />{item.label}</NavLink>)}
    </Menu>
  )
}

export function Shell({ user, canAddDevice, children }: { user: User; canAddDevice: boolean; children: ReactNode }) {
  const queryClient = useQueryClient()
  const location = useLocation()
  const [theme, setTheme] = useState<Theme>(() => document.documentElement.dataset.theme as Theme)
  const [drawer, setDrawer] = useState(false)
  useEffect(() => { setDrawer(false) }, [location.pathname])
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000 })
  const version = useQuery({ queryKey: ['version'], queryFn: () => api.get<{ version: string }>('/version'), refetchInterval: 300_000 })
  const firing = alerts.data?.length ?? 0
  const isAdmin = user.role === 'admin'
  async function signOut() {
    try {
      await api.post('/auth/logout')
    } catch {
      // Clear the local view either way; the server session still expires by itself.
    }
    queryClient.setQueryData(['me'], null)
    queryClient.removeQueries({ predicate: query => query.queryKey[0] !== 'me' })
  }
  function toggleTheme() {
    const next = theme === 'dark' ? 'light' : 'dark'
    applyTheme(next, true)
    setTheme(next)
  }
  const deviceItems: MenuItem[] = [
    { to: '/devices', label: 'All devices', icon: Server, end: true },
    { to: '/ports', label: 'Ports', icon: EthernetPort },
    { to: '/fleet', label: 'Health', icon: HeartPulse },
    { to: '/connections', label: 'Connections', icon: Cable },
    { to: '/locations', label: 'Locations', icon: MapPin },
    { to: '/services', label: 'Services', icon: Globe },
    { to: '/bills', label: 'Traffic accounting', icon: Receipt },
    ...(canAddDevice ? [{ to: '/devices/new', label: 'Add a device', icon: Plus }, { to: '/devices/discover', label: 'Discover devices', icon: Radar }] : []),
  ]
  return (
    <>
      <header className="top">
        <NavLink className="brand" to="/" aria-label="NOCOne home"><BrandIcon /><Wordmark /></NavLink>
        {version.data && <span className="brand-version" title="NOCOne version">{version.data.version === 'dev' ? 'dev' : `v${version.data.version}`}</span>}
        <button type="button" className="menu-toggle" aria-expanded={drawer} aria-label="Menu" onClick={() => setDrawer(!drawer)}>
          <MenuIcon aria-hidden="true" />
        </button>
        <nav className={`nav${drawer ? ' open' : ''}`} aria-label="Main">
          <NavMenu label="Overview" icon={LayoutDashboard} items={[{ to: '/', label: 'Network overview', icon: Activity, end: true }, { to: '/dashboard', label: 'Dashboards', icon: LayoutGrid }]} />
          <NavMenu label="Devices" icon={Server} items={deviceItems} />
          <NavMenu
            label="Alerts"
            icon={Bell}
            badge={firing > 0 ? <span className="badge" aria-label={`${firing} active`}>{firing}</span> : undefined}
            items={[{ to: '/alerts', label: 'Active alerts', icon: BellRing, end: true }, { to: '/problems', label: 'Problems', icon: Stethoscope }, { to: '/alerts/rules', label: 'Alert rules', icon: ListChecks }, { to: '/maintenance', label: 'Maintenance', icon: Wrench }, { to: '/logs', label: 'Logs', icon: ScrollText }]}
          />
          <NavLink className="nav-link" to="/map"><Network size={16} aria-hidden="true" />Map</NavLink>
          {!user.scoped && <NavLink className="nav-link" to="/ipam"><Binary size={16} aria-hidden="true" />IPAM</NavLink>}
          <NavLink className="nav-link" to="/reports"><ChartColumn size={16} aria-hidden="true" />Reports</NavLink>
          {isAdmin && <NavLink className="nav-link nav-settings" to="/settings"><Settings size={16} aria-hidden="true" />Settings</NavLink>}
        </nav>
        <SearchBox />
        <Menu align="right" label={<><CircleUser size={16} aria-hidden="true" /><span className="user-name">{user.display_name || user.username}</span></>}>
          <div className="menu-note">
            <strong>{user.display_name || user.username}</strong>
            {user.organization && <span>{user.organization}</span>}
          </div>
          <NavLink to="/account" end><UserIcon size={15} aria-hidden="true" />Your account</NavLink>
          <button type="button" onClick={toggleTheme}>{theme === 'dark' ? <Sun size={15} aria-hidden="true" /> : <Moon size={15} aria-hidden="true" />}{theme === 'dark' ? 'Use light mode' : 'Use dark mode'}</button>
          <button type="button" onClick={signOut}><LogOut size={15} aria-hidden="true" />Sign out</button>
        </Menu>
      </header>
      <ThemeContext.Provider value={theme}>
        <main>{children}</main>
      </ThemeContext.Provider>
    </>
  )
}
