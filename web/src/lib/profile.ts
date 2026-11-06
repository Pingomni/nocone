import { useQuery } from '@tanstack/react-query'
import { api } from './api'

/** How this tenant uses NOCOne, and the words and parts that follow from it. */
export interface TenantProfile {
  org_type: '' | 'isp' | 'datacenter' | 'hosting' | 'company'
  singular: string
  plural: string
  billing: boolean
  custom_singular: string
  custom_plural: string
  custom_billing: boolean | null
}

export const DEFAULT_PROFILE: TenantProfile = { org_type: '', singular: 'Customer', plural: 'Customers', billing: true, custom_singular: '', custom_plural: '', custom_billing: null }

/** The tenant's profile, with an ISP's words until it has loaded. */
export function useProfile(): TenantProfile {
  const profile = useQuery({ queryKey: ['tenant-profile'], queryFn: () => api.get<TenantProfile>('/tenant/profile'), staleTime: 300_000 })
  return profile.data ?? DEFAULT_PROFILE
}

let current: TenantProfile = DEFAULT_PROFILE

/** Called once the profile has loaded, before the app shows, so plain text can use its words. */
export function applyProfile(p: TenantProfile) {
  current = p
}

/** What this tenant calls one workspace and many, such as Customer and Customers. */
export const terms = () => ({ one: current.singular, many: current.plural })
