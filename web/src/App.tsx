import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { NavLink, Navigate, Route, Routes } from 'react-router-dom'
import { BrandIcon, Wordmark } from './components/Brand'
import { ApiError, api, type User } from './lib/api'
import { Login } from './pages/Login'
import { Account, ForcePasswordChange } from './pages/Account'
import { AddDevice, EditDevice } from './pages/AddDevice'
import { AlertRules, Alerts, Channels } from './pages/Alerts'
import type { Alert as AlertType } from './lib/types'
import { Audit } from './pages/Audit'
import { Users } from './pages/Users'
import { DeviceDetail } from './pages/DeviceDetail'
import { Devices } from './pages/Devices'
import { Overview } from './pages/Overview'
import { ThemeContext, applyTheme, type Theme } from './theme'

const ME = ['me']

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
          <NavLink to="/devices">Devices</NavLink>
          <NavLink to="/alerts">Alerts{!!firing && <span className="badge" aria-label={`${firing} active`}>{firing}</span>}</NavLink>
          {user.role === 'admin' && <NavLink to="/users">Users</NavLink>}
          {user.role === 'admin' && <NavLink to="/audit">Audit log</NavLink>}
        </nav>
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
  if (!me.data) return <Login onSignedIn={user => queryClient.setQueryData(ME, user)} />
  const canWrite = me.data.role !== 'viewer'
  const isAdmin = me.data.role === 'admin'
  if (me.data.must_change_password) return <ForcePasswordChange user={me.data} onDone={() => me.refetch()} onSignOut={() => queryClient.setQueryData(ME, null)} />
  return (
    <Shell user={me.data}>
      <Routes>
        <Route path="/" element={<Overview canWrite={canWrite} />} />
        <Route path="/devices" element={<Devices canWrite={canWrite} />} />
        <Route path="/devices/new" element={canWrite ? <AddDevice /> : <Navigate to="/devices" replace />} />
        <Route path="/devices/:id" element={<DeviceDetail canWrite={canWrite} />} />
        <Route path="/devices/:id/edit" element={canWrite ? <EditDevice /> : <Navigate to="/devices" replace />} />
        <Route path="/alerts" element={<Alerts canWrite={canWrite} />} />
        <Route path="/alerts/rules" element={<AlertRules canWrite={canWrite} isAdmin={isAdmin} />} />
        <Route path="/alerts/channels" element={isAdmin ? <Channels /> : <Navigate to="/alerts" replace />} />
        <Route path="/account" element={<Account user={me.data} onChanged={() => me.refetch()} />} />
        <Route path="/users" element={isAdmin ? <Users me={me.data} /> : <Navigate to="/" replace />} />
        <Route path="/audit" element={isAdmin ? <Audit /> : <Navigate to="/" replace />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Shell>
  )
}
