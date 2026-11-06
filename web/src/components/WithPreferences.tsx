import { useQuery } from '@tanstack/react-query'
import { useEffect, useRef, type ReactNode } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { api } from '../lib/api'
import { applyPreferences, EMPTY_PREFERENCES, STARTED, type Preferences } from '../lib/prefs'
import { applyProfile, type TenantProfile } from '../lib/profile'

// Loads the signed-in person's display choices before showing anything, so times and traffic are
// right from the first paint, and opens their start page once after signing in.
export function WithPreferences({ children }: { children: ReactNode }) {
  const prefs = useQuery({ queryKey: ['preferences'], queryFn: () => api.get<Preferences>('/account/preferences'), staleTime: Infinity, retry: 1 })
  const profile = useQuery({ queryKey: ['tenant-profile'], queryFn: () => api.get<TenantProfile>('/tenant/profile'), staleTime: 300_000, retry: 1 })
  if (profile.data) applyProfile(profile.data)
  const location = useLocation()
  const navigate = useNavigate()
  const started = useRef(false)
  if (prefs.data) applyPreferences(prefs.data)
  else if (prefs.isError) applyPreferences(EMPTY_PREFERENCES)
  // Once per sign-in in this tab: refreshing the overview later keeps you on it.
  useEffect(() => {
    // Signing in passes through /login on its way in; decide once it's left.
    if (started.current || !prefs.data || location.pathname === '/login') return
    started.current = true
    let opened = false
    try {
      opened = sessionStorage.getItem(STARTED) === '1'
      sessionStorage.setItem(STARTED, '1')
    } catch {
      // Without storage, the start page opens on each visit to the overview's address.
    }
    const start = prefs.data.start_page
    if (!opened && start && start !== '/' && location.pathname === '/') navigate(start, { replace: true })
  }, [prefs.data, location.pathname, navigate])
  if (prefs.isPending || profile.isPending) return <div className="center-page" role="status">Loading…</div>
  return <>{children}</>
}
