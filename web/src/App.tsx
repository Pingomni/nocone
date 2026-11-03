import { Settings } from './pages/Settings'
import { Roles, Tenants } from './pages/Administration'
import { Collectors } from './pages/Collectors'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Suspense, lazy, useState } from 'react'
import { NavLink, Navigate, Route, Routes, useNavigate } from 'react-router-dom'
import { BrandIcon, Wordmark } from './components/Brand'
import { ApiError, api, type User } from './lib/api'
import { Login } from './pages/Login'
import { Account, ForcePasswordChange } from './pages/Account'
import { AddDevice, EditDevice } from './pages/AddDevice'
import { AlertRules, Alerts, Channels } from './pages/Alerts'
import type { Alert as AlertType } from './lib/types'
import { Audit } from './pages/Audit'
import { Fleet, Groups, Logs, MyDashboard, Reports, Services } from './pages/Operations'
import { Discovery, EventLog, Ports, Profiles, Search } from './pages/Explore'
import { Users } from './pages/Users'
import { DeviceDetail } from './pages/DeviceDetail'
import { Devices } from './pages/Devices'
import { Overview } from './pages/Overview'
import { ThemeContext, applyTheme, type Theme } from './theme'

const NetworkMap = lazy(() => import('./pages/NetworkMap'))

const ME = ['me']

function SearchBox() {
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  return (
    <form role="search" onSubmit={event => { event.preventDefault(); if (query.trim()) navigate(`/search?q=${encodeURIComponent(query.trim())}`) }}>
      <input className="search" type="search" aria-label="Search devices, ports, addresses" placeholder="Search devices, ports, IPs, MACs" value={query} onChange={e => setQuery(e.target.value)} />
    </form>
  )
}

function Shell({ user, children }: { user: User; children: React.ReactNode }) {
  const queryClient = useQueryClient()
  const [theme, setTheme] = useState<Theme>(() => document.documentElement.dataset.theme as Theme)
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<AlertType[]>('/alerts'), refetchInterval: 15_000 })
  const firing = alerts.data?.length ?? 0
  async function signOut() {
    try {
      await api.post('/auth/logout')
    } catch {
      // Clear the local view either way; the server session still expires by itself.
    }
    queryClient.setQueryData(ME, null)
    queryClient.removeQueries({ predicate: query => query.queryKey[0] !== ME[0] })
  }
  function toggleTheme() {
    const next = theme === 'dark' ? 'light' : 'dark'
    applyTheme(next, true)
    setTheme(next)
  }
  return (
    <>
      <header className="top">
        <NavLink className="brand" to="/" aria-label="NOCOne home"><BrandIcon /><Wordmark /></NavLink>
        <nav className="nav" aria-label="Main">
          <NavLink to="/" end>Overview</NavLink>
          <NavLink to="/dashboard">My dashboard</NavLink>
          <NavLink to="/devices">Devices</NavLink>
          <NavLink to="/ports">Ports</NavLink>
          <NavLink to="/map">Map</NavLink>
          <NavLink to="/alerts">Alerts{!!firing && <span className="badge" aria-label={`${firing} active`}>{firing}</span>}</NavLink>
          <NavLink to="/fleet">Health</NavLink>
          <NavLink to="/logs">Logs</NavLink>
          <NavLink to="/services">Services</NavLink>
          <NavLink to="/events">Events</NavLink>
          <NavLink to="/reports">Reports</NavLink>
          {user.role === 'admin' && <NavLink to="/users">Users</NavLink>}
          {user.role === 'admin' && <NavLink to="/groups">Groups</NavLink>}
          {user.role === 'admin' && <NavLink to="/collectors">Collectors</NavLink>}
          {user.role === 'admin' && <NavLink to="/roles">Roles</NavLink>}
          {user.platform_admin && <NavLink to="/tenants">Tenants</NavLink>}
          {user.platform_admin && <NavLink to="/settings">Settings</NavLink>}
          {user.role === 'admin' && <NavLink to="/audit">Audit log</NavLink>}
        </nav>
        <SearchBox />
        <div className="user">
          <NavLink className="user-link" to="/account">{user.display_name || user.username}</NavLink>
          <button className="btn" onClick={toggleTheme}>{theme === 'dark' ? 'Light mode' : 'Dark mode'}</button>
          <button className="btn" onClick={signOut}>Sign out</button>
        </div>
      </header>
      <ThemeContext.Provider value={theme}>
        <main>{children}</main>
      </ThemeContext.Provider>
    </>
  )
}

export default function App() {
  const queryClient = useQueryClient()
  const me = useQuery<User | null>({
    queryKey: ME,
    queryFn: async () => {
      try {
        return await api.get<User>('/auth/me')
      } catch (e) {
        if (e instanceof ApiError && e.status === 401) return null
        throw e
      }
    },
    retry: false,
    staleTime: Infinity,
  })
  if (me.isPending) return <div className="center-page" role="status">Loading…</div>
  if (me.isError) {
    return (
      <div className="center-page" role="alert">
        <div className="empty"><h2>NOCOne can't be reached</h2><p>{me.error.message}</p><button className="btn" onClick={() => me.refetch()}>Try again</button></div>
      </div>
    )
  }
  // Sign-in returns the account only, so what it may do comes from fetching it again.
  if (!me.data) return <Login onSignedIn={user => { queryClient.setQueryData(ME, user); me.refetch() }} />
  const canWrite = me.data.role !== 'viewer'
  const can = (permission: string) => canWrite || !!me.data?.permissions?.includes(permission)
  const canManage = can('devices.manage')
  const isAdmin = me.data.role === 'admin'
  if (me.data.must_change_password) return <ForcePasswordChange user={me.data} onDone={() => me.refetch()} onSignOut={() => queryClient.setQueryData(ME, null)} />
  return (
    <Shell user={me.data}>
      <Routes>
        <Route path="/" element={<Overview canWrite={canManage} />} />
        <Route path="/devices" element={<Devices canWrite={canManage} />} />
        <Route path="/devices/new" element={canManage ? <AddDevice /> : <Navigate to="/devices" replace />} />
        <Route path="/devices/:id" element={<DeviceDetail canWrite={canManage} canPoll={can('devices.poll')} canMaintain={can('devices.maintenance')} canAck={can('alerts.ack')} isAdmin={isAdmin} />} />
        <Route path="/devices/:id/edit" element={canManage ? <EditDevice /> : <Navigate to="/devices" replace />} />
        <Route path="/devices/discover" element={canManage ? <Discovery /> : <Navigate to="/devices" replace />} />
        <Route path="/ports" element={<Ports />} />
        <Route path="/fleet" element={<Fleet />} />
        <Route path="/logs" element={<Logs />} />
        <Route path="/services" element={<Services canWrite={can('checks.manage')} />} />
        <Route path="/dashboard" element={<MyDashboard />} />
        <Route path="/map" element={<Suspense fallback={<p role="status">Loading…</p>}><NetworkMap /></Suspense>} />
        <Route path="/events" element={<EventLog />} />
        <Route path="/reports" element={<Reports isAdmin={isAdmin} />} />
        <Route path="/search" element={<Search />} />
        <Route path="/profiles" element={<Profiles />} />
        <Route path="/alerts" element={<Alerts canWrite={can('alerts.ack')} />} />
        <Route path="/alerts/rules" element={<AlertRules canWrite={can('alerts.rules')} isAdmin={isAdmin} />} />
        <Route path="/alerts/channels" element={isAdmin ? <Channels /> : <Navigate to="/alerts" replace />} />
        <Route path="/account" element={<Account user={me.data} onChanged={() => me.refetch()} />} />
        <Route path="/groups" element={isAdmin ? <Groups /> : <Navigate to="/" replace />} />
        <Route path="/collectors" element={isAdmin ? <Collectors /> : <Navigate to="/" replace />} />
        <Route path="/roles" element={isAdmin ? <Roles /> : <Navigate to="/" replace />} />
        <Route path="/tenants" element={me.data.platform_admin ? <Tenants /> : <Navigate to="/" replace />} />
        <Route path="/settings" element={me.data.platform_admin ? <Settings /> : <Navigate to="/" replace />} />
        <Route path="/users" element={isAdmin ? <Users me={me.data} /> : <Navigate to="/" replace />} />
        <Route path="/audit" element={isAdmin ? <Audit /> : <Navigate to="/" replace />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Shell>
  )
}
