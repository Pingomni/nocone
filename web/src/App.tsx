import { DeviceFieldSettings } from './pages/DeviceFieldSettings'
import { TemplateEditor, Templates } from './pages/Templates'
import { CustomMetrics } from './pages/CustomMetrics'
import { AlertVariables } from './pages/AlertVariables'
import { ProblemDetail } from './pages/ProblemDetail'
import { SetupRules } from './pages/SetupRules'
import { SyslogFilters } from './pages/SyslogFilters'
import { DDoS } from './pages/DDoS'
import { BrandingSettings } from './pages/Branding'
import { Updates } from './pages/Updates'
import { SystemHealth } from './pages/SystemHealth'
import { ResponseActions } from './pages/ResponseActions'
import { DDoSSettings } from './pages/DDoSSettings'
import { AuditForwarding } from './pages/AuditForwarding'
import { ConfigRules } from './pages/ConfigRules'
import { PortRules } from './pages/PortRules'
import { CheckSettings } from './pages/CheckSettings'
import { DataSettings, firstSetting, GeneralSettings, SecuritySettings, SettingsLayout, SETTINGS_PERMISSIONS, SyslogSettings, SystemSettings, SettingsHome } from './pages/Settings'
import { Shell } from './components/Shell'
import { Roles, Tenants } from './pages/Administration'
import { Collectors } from './pages/Collectors'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Suspense, lazy } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router-dom'
import { ApiError, api, type User } from './lib/api'
import { Login } from './pages/Login'
import { Account, ForcePasswordChange, ForceTwoFactor } from './pages/Account'
import { AddDevice, EditDevice } from './pages/AddDevice'
import { AlertLogPage, AlertRules, Alerts, Channels } from './pages/Alerts'
import { Audit } from './pages/Audit'
import { Dashboards } from './pages/Dashboards'
import { GraphHistory } from './pages/GraphHistory'
import { Fleet, Logs, Reports } from './pages/Operations'
import { Services } from './pages/ServiceChecks'
import { Groups } from './pages/Groups'
import { Downtime } from './pages/Downtime'
import { Locate } from './pages/Locate'
import { Wall } from './pages/Wall'
import { Discovery, Ports, Profiles, Search } from './pages/Explore'
import { Users } from './pages/Users'
import { DeviceDetail } from './pages/DeviceDetail'
import { CheckerDetail, CheckerEditor } from './pages/AlertCheckers'
import { BillDetail, BillForm, Bills } from './pages/Bills'
import { IpamCalculator, IpamClientPage, IpamCheck, IpamClients, IpamDns, IpamFields, IpamImport, IpamServicePage, IpamServices, IpamSubnetPage, IpamSubnets, IpamVlanPage, IpamVlans, IpamVrfPage, IpamVrfs } from './pages/Ipam'
import { PathDetail, Paths } from './pages/Paths'
import { Problems } from './pages/Problems'
import { PortDetail } from './pages/PortDetail'
import { Devices } from './pages/Devices'
import { CustomOids } from './pages/CustomOids'
import { Overview } from './pages/Overview'
import { Connections } from './pages/Connections'
import { Locations } from './pages/Locations'
import { Maintenance } from './pages/Maintenance'
import { WithPreferences } from './components/WithPreferences'
import { brandName } from './lib/brand'

const NetworkMap = lazy(() => import('./pages/NetworkMap'))

const ME = ['me']

export default function App() {
  const queryClient = useQueryClient()
  const location = useLocation()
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
        <div className="empty"><h2>{brandName()} can't be reached</h2><p>{me.error.message}</p><button className="btn" onClick={() => me.refetch()}>Try again</button></div>
      </div>
    )
  }
  // Sign-in returns the account only, so what it may do comes from fetching it again.
  if (!me.data) return <Login onSignedIn={user => { queryClient.setQueryData(ME, user); me.refetch() }} />
  const canWrite = me.data.role !== 'viewer'
  const can = (permission: string) => canWrite || !!me.data?.permissions?.includes(permission)
  const canManage = can('devices.manage')
  // Rules cover the whole tenant, so users limited to some devices only read them.
  const canRules = can('alerts.rules') && !me.data.scoped
  const isAdmin = me.data.role === 'admin'
  // What was an administrator's alone, which a custom role can grant one at a time.
  const has = (permission: string) => isAdmin || (!me.data?.scoped && !!me.data?.permissions?.includes(permission))
  const canSettings = isAdmin || SETTINGS_PERMISSIONS.some(has)
  const canContacts = has('notifications.manage')
  if (me.data.must_change_password) return <ForcePasswordChange user={me.data} onDone={() => me.refetch()} onSignOut={() => queryClient.setQueryData(ME, null)} />
  if (me.data.two_factor_setup_required) return <ForceTwoFactor user={me.data} onDone={() => me.refetch()} onSignOut={() => queryClient.setQueryData(ME, null)} />
  // The wall screen fills a TV by itself, without the menus around it.
  if (location.pathname === '/wall') return <Wall />
  return (
    <WithPreferences>
    <Shell user={me.data} canAddDevice={canManage}>
      <Routes>
        <Route path="/" element={<Overview canWrite={canManage} canAck={can('alerts.ack')} />} />
        <Route path="/devices" element={<Devices canWrite={canManage} />} />
        <Route path="/devices/new" element={canManage ? <><Devices canWrite={canManage} /><AddDevice /></> : <Navigate to="/devices" replace />} />
        <Route path="/devices/:id" element={<DeviceDetail canWrite={canManage} canPoll={can('devices.poll')} canMaintain={can('devices.maintenance')} canAck={can('alerts.ack')} isAdmin={isAdmin} canConfig={has('config.view')} />} />
<Route path="/devices/:id/ports/:portId" element={<PortDetail canAck={can('alerts.ack')} canWrite={canManage} />} />
        <Route path="/devices/:id/edit" element={canManage ? <><DeviceDetail canWrite={canManage} canPoll={can('devices.poll')} canMaintain={can('devices.maintenance')} canAck={can('alerts.ack')} isAdmin={isAdmin} canConfig={has('config.view')} /><EditDevice /></> : <Navigate to="/devices" replace />} />
        <Route path="/devices/templates" element={<Templates canWrite={canManage && !me.data.scoped} />} />
        <Route path="/devices/templates/:id" element={<TemplateEditor canWrite={canManage && !me.data.scoped} canRules={canRules && !me.data.scoped} />} />
        <Route path="/devices/custom-metrics" element={<CustomMetrics canWrite={canManage && !me.data.scoped} />} />
        <Route path="/devices/custom-oids" element={<CustomOids canWrite={canManage && !me.data.scoped} />} />
        <Route path="/devices/discover" element={canManage ? <Discovery /> : <Navigate to="/devices" replace />} />
        <Route path="/ports" element={<Ports />} />
        <Route path="/fleet" element={<Fleet />} />
        <Route path="/maintenance" element={<Maintenance canWrite={can('devices.maintenance')} isAdmin={isAdmin} />} />
        <Route path="/connections" element={<Connections />} />
        <Route path="/locations" element={<Locations />} />
        <Route path="/logs" element={<Logs isAdmin={isAdmin} />} />
        <Route path="/services" element={<Services canWrite={can('checks.manage')} />} />
        <Route path="/graph" element={<GraphHistory />} />
        <Route path="/dashboard" element={<Dashboards canAck={can('alerts.ack')} />} />
        <Route path="/map" element={<Suspense fallback={<p role="status">Loading…</p>}><NetworkMap /></Suspense>} />
        <Route path="/events" element={<Navigate to="/logs?view=events" replace />} />
        <Route path="/reports/downtime" element={<Downtime />} />
        <Route path="/locate" element={<Locate />} />
        <Route path="/reports" element={<Reports canSchedule={has('reports.schedule')} canBuild={can('reports.manage')} canGroups={has('devices.groups')} />} />
        <Route path="/search" element={<Search />} />
        <Route path="/alerts" element={<Alerts canWrite={can('alerts.ack')} />} />
        <Route path="/bills" element={<Bills canWrite={canManage} />} />
        <Route path="/bills/new" element={canManage ? <><Bills canWrite={canManage} /><BillForm /></> : <Navigate to="/bills" replace />} />
        <Route path="/bills/:id/edit" element={canManage ? <><BillDetail canWrite={canManage} /><BillForm /></> : <Navigate to="/bills" replace />} />
        <Route path="/bills/:id" element={<BillDetail canWrite={canManage} />} />
        <Route path="/alerts/rules" element={<AlertRules canWrite={canRules} isAdmin={canContacts} />} />
        <Route path="/alerts/syslog" element={<AlertRules syslog canWrite={canRules} isAdmin={canContacts} />} />
        <Route path="/alerts/log" element={<AlertLogPage isAdmin={canContacts} />} />
        <Route path="/ipam" element={<IpamSubnets canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/subnets/:id" element={<IpamSubnetPage canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/vlans" element={<IpamVlans canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/vrfs" element={<IpamVrfs canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/calculator" element={<IpamCalculator />} />
        <Route path="/ipam/dns" element={<IpamDns canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/vlans/:id" element={<IpamVlanPage canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/vrfs/:id" element={<IpamVrfPage canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/clients" element={<IpamClients canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/check" element={<IpamCheck canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/clients/:id" element={<IpamClientPage canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/services" element={<IpamServices canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/services/:id" element={<IpamServicePage canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/fields" element={<IpamFields canWrite={can('ipam.manage')} />} />
        <Route path="/ipam/import" element={can('ipam.manage') ? <IpamImport /> : <Navigate to="/ipam" replace />} />
        <Route path="/paths" element={<Paths canWrite={can('traces.manage')} />} />
        <Route path="/paths/:id" element={<PathDetail canWrite={can('traces.manage')} />} />
        <Route path="/ddos" element={<DDoS isAdmin={has('ddos.settings')} canMitigate={can('ddos.mitigate') && !me.data.scoped} platformAdmin={Boolean(me.data.platform_admin)} />} />
        <Route path="/problems" element={<Problems canAck={can('alerts.ack')} canScan={can('devices.poll')} unscoped={!me.data.scoped} />} />
        <Route path="/problems/:id" element={<ProblemDetail canAck={can('alerts.ack')} />} />
        <Route path="/alerts/actions" element={can('actions.approve') && !me.data.scoped ? <ResponseActions canManage={has('actions.manage')} /> : <Navigate to="/alerts" replace />} />
        <Route path="/alerts/variables" element={<AlertVariables canWrite={canRules && !me.data.scoped} isAdmin={canContacts} />} />
        <Route path="/alerts/contacts" element={canContacts ? <Channels /> : <Navigate to="/alerts" replace />} />
        <Route path="/alerts/checkers/new" element={canRules ? <><AlertRules canWrite isAdmin={canContacts} /><CheckerEditor /></> : <Navigate to="/alerts/rules" replace />} />
        <Route path="/alerts/checkers/:id/edit" element={canRules ? <><AlertRules canWrite isAdmin={canContacts} /><CheckerEditor /></> : <Navigate to="/alerts/rules" replace />} />
        <Route path="/alerts/checkers/:id" element={<CheckerDetail canWrite={canRules} isAdmin={canContacts} />} />
        <Route path="/account" element={<Account user={me.data} onChanged={() => me.refetch()} />} />
        <Route path="/profiles" element={isAdmin ? <Navigate to="/settings/profiles" replace /> : <Profiles canWrite={canManage} />} />
        {/* Older addresses keep working. */}
        {[['/users', 'users'], ['/groups', 'groups'], ['/collectors', 'collectors'], ['/roles', 'roles'], ['/tenants', 'tenants'], ['/audit', 'audit'], ['/alerts/channels', 'notifications']].map(([from, to]) => (
          <Route key={from} path={from} element={<Navigate to={`/settings/${to}`} replace />} />
        ))}
        <Route path="/settings" element={canSettings ? <SettingsLayout user={me.data} /> : <Navigate to="/account" replace />}>
          <Route index element={<SettingsHome user={me.data} />} />
          {isAdmin && <Route path="general" element={<GeneralSettings />} />}
          {isAdmin && <Route path="security" element={<SecuritySettings user={me.data} />} />}
          {isAdmin && <Route path="data" element={<DataSettings />} />}
          {has('checks.settings') && <Route path="checks" element={<CheckSettings />} />}
          {isAdmin && <Route path="port-rules" element={<PortRules />} />}
          {isAdmin && <Route path="setup-rules" element={<SetupRules />} />}
          {has('ddos.settings') && <Route path="ddos" element={<DDoSSettings platformAdmin={Boolean(me.data.platform_admin)} />} />}
          {has('config.view') && <Route path="config-rules" element={<ConfigRules canManage={has('config.rules')} canGroups={has('devices.groups')} />} />}
          {has('devices.fields') && <Route path="device-fields" element={<DeviceFieldSettings />} />}
          {has('syslog.filters') && <Route path="syslog-filters" element={<SyslogFilters />} />}
          {isAdmin && <Route path="syslog" element={<SyslogSettings user={me.data} />} />}
          {isAdmin && <Route path="users" element={<Users me={me.data} />} />}
          {isAdmin && <Route path="roles" element={<Roles />} />}
          {has('devices.groups') && <Route path="groups" element={<Groups />} />}
          {canContacts && <Route path="notifications" element={<Channels />} />}
          {has('collectors.manage') && <Route path="collectors" element={<Collectors />} />}
          {isAdmin && <Route path="profiles" element={<Profiles canWrite={canManage} />} />}
          {has('audit.view') && <Route path="audit" element={<Audit />} />}
          {has('audit.forward') && <Route path="audit-forwarding" element={<AuditForwarding />} />}
          {me.data.platform_admin && <Route path="tenants" element={<Tenants />} />}
          {me.data.platform_admin && <Route path="system" element={<SystemSettings />} />}
          {me.data.platform_admin && <Route path="branding" element={<BrandingSettings />} />}
          {me.data.platform_admin && <Route path="updates" element={<Updates />} />}
          {me.data.platform_admin && <Route path="health" element={<SystemHealth />} />}
          <Route path="*" element={<Navigate to={firstSetting(me.data)} replace />} />
        </Route>
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
    </Shell>
    </WithPreferences>
  )
}
