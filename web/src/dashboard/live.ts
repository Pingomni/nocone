import { useQuery } from '@tanstack/react-query'
import { createContext, useContext } from 'react'
import { api } from '../lib/api'

/** How often modules ask for new data, chosen by the page they're on. */
export const RefreshContext = createContext(30_000)

/** Whether the person looking can acknowledge what a module shows. */
export const AckContext = createContext(false)

export function useLive<T>(key: unknown[], path: string, enabled = true) {
  const refresh = useContext(RefreshContext)
  return useQuery({ queryKey: key, queryFn: () => api.get<T>(path), refetchInterval: refresh, enabled, placeholderData: previous => previous })
}
