import { ReadingLimits } from '../device/ReadingLimits'
import { CollectionSettings } from '../device/CollectionSettings'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { Drawer } from '../components/Drawer'
import { useNavigate, useParams } from 'react-router-dom'
import { usePageTitle } from '../components/ui'
import { ApiError, api } from '../lib/api'
import { deviceName, type Device } from '../lib/types'
import { brandName } from '../lib/brand'

// Shared by adding and editing. When editing, credentials stay as they are unless replaced.
function DeviceForm({ existing, children }: { existing?: Device; children?: ReactNode }) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [host, setHost] = useState(existing?.host ?? '')
  const [port, setPort] = useState(String(existing?.port ?? 161))
  const [name, setName] = useState(existing?.display_name ?? '')
  const [interval, setIntervalValue] = useState(String(existing?.poll_interval_s ?? 60))
  const [replaceCreds, setReplaceCreds] = useState(!existing)
  const [parent, setParent] = useState(existing?.parent_id ?? '')
  const [site, setSite] = useState(existing?.collector_site ?? '')
  const sites = useQuery({ queryKey: ['collector-sites'], queryFn: () => api.get<string[]>('/collector-sites') })
  const candidates = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices'), enabled: !!existing })
  // How it's monitored: polled over SNMP, sending SNMP traps only (and pinged), or pinged only.
  const [mode, setMode] = useState<'snmp' | 'traps' | 'ping'>(existing?.snmp_version === 'none' ? 'ping' : 'snmp')
  const [snmpVersion, setSnmpVersion] = useState<'1' | '2c' | '3'>(existing?.snmp_version === '3' ? '3' : existing?.snmp_version === '1' ? '1' : '2c')
  const [trapVersion, setTrapVersion] = useState<'2c' | '3'>('2c')
  const version = mode === 'snmp' ? snmpVersion : 'none'
  const [community, setCommunity] = useState('')
  const [username, setUsername] = useState('')
  const [authProto, setAuthProto] = useState('SHA256')
  const [authPass, setAuthPass] = useState('')
  const [privProto, setPrivProto] = useState('AES')
  const [privPass, setPrivPass] = useState('')
  const [error, setError] = useState('')
  const [canForce, setCanForce] = useState(false)

  const v3 = { username, auth_proto: authProto, auth_pass: authPass, priv_proto: privProto, priv_pass: privProto ? privPass : '' }
  const v3Fields = (
    <>
      <label className="field">Username<input className="input" required autoComplete="off" spellCheck={false} value={username} onChange={e => setUsername(e.target.value)} /></label>
      <div className="row even">
        <label className="field">Authentication
          <select className="input" value={authProto} onChange={e => setAuthProto(e.target.value)}>
            <option>SHA256</option><option>SHA512</option><option>SHA</option><option>MD5</option>
          </select>
        </label>
        <label className="field">Authentication password<input className="input" type="password" required minLength={8} autoComplete="new-password" value={authPass} onChange={e => setAuthPass(e.target.value)} /></label>
      </div>
      <div className="row even">
        <label className="field">Privacy
          <select className="input" value={privProto} onChange={e => setPrivProto(e.target.value)}>
            <option>AES</option><option>AES256</option><option value="">None</option>
          </select>
        </label>
        {privProto && <label className="field">Privacy password<input className="input" type="password" required minLength={8} autoComplete="new-password" value={privPass} onChange={e => setPrivPass(e.target.value)} /></label>}
      </div>
    </>
  )

  const save = useMutation({
    mutationFn: (force: boolean) => {
      const body = {
        host,
        port: Number(port),
        display_name: name,
        poll_interval_s: Number(interval),
        force,
        collector_site: site,
        parent_id: existing ? parent || null : undefined,
        // A device that only sends traps is pinged, and its traps are checked against these.
        snmp: !replaceCreds ? undefined
          : mode === 'ping' ? { version }
          : mode === 'traps' ? (trapVersion === '3' ? { version, ...v3 } : { version, community })
          : snmpVersion === '3' ? { version, ...v3 } : { version, community },
      }
      return existing ? api.patch<Device>(`/devices/${existing.id}`, body) : api.post<Device>('/devices', body)
    },
    onSuccess: device => {
      queryClient.invalidateQueries({ queryKey: ['devices'] })
      queryClient.invalidateQueries({ queryKey: ['device', device.id] })
      queryClient.invalidateQueries({ queryKey: ['overview'] })
      navigate(`/devices/${device.id}`)
    },
    onError: e => {
      setError(e.message)
      setCanForce(e instanceof ApiError && e.status === 422)
    },
  })

  const close = () => navigate(existing ? `/devices/${existing.id}` : '/devices')
  function submit() {
    setError('')
    setCanForce(false)
    save.mutate(false)
  }

  return (
    <Drawer wide open size={existing ? 'large' : undefined} onClose={close} onSubmit={submit}
      title={existing ? deviceName(existing) : 'Add device'}
      sub={existing ? 'Credentials stay as they are unless you replace them.' : `${brandName()} tests the connection before saving. Credentials are stored encrypted.`}
      footer={<>
        <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : existing ? 'Save changes' : 'Test and add'}</button>
        {canForce && <button type="button" className="btn" disabled={save.isPending} onClick={() => save.mutate(true)}>Save without testing</button>}
        <button type="button" className="btn" onClick={close}>Cancel</button>
      </>}>
        {error && <div className="flash" role="alert">{error}</div>}
        <div className="row">
          <label className="field">IP address or hostname<input className="input" required autoFocus spellCheck={false} autoCapitalize="none" placeholder="10.0.0.1" value={host} onChange={e => setHost(e.target.value)} /></label>
          <label className="field" hidden={version === 'none'} style={version === 'none' ? { display: 'none' } : undefined}>SNMP port<input className="input" required type="number" min={1} max={65535} value={port} onChange={e => setPort(e.target.value)} /></label>
        </div>
        <div className="row">
          <label className="field">Name <span className="hint">Optional. Uses the device's own name if empty.</span><input className="input" maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
          <label className="field">Poll every (s)<input className="input" required type="number" min={5} max={3600} value={interval} onChange={e => setIntervalValue(e.target.value)} /></label>
        </div>
        <label className="field">Polled from <span className="hint">{sites.data?.length ? 'A collector at a remote site tests it on its first poll.' : 'To poll from a remote site, add a collector under Settings first.'}</span>
          <select className="input" value={site} onChange={e => setSite(e.target.value)}>
            <option value="">This server</option>
            {[...new Set([...(sites.data ?? []), ...(existing?.collector_site ? [existing.collector_site] : [])])].map(name => <option key={name} value={name}>{name}{(sites.data ?? []).includes(name) ? '' : ' (no collector there)'}</option>)}
          </select>
        </label>
        {existing && (
          <label className="field">Depends on <span className="hint">If that device is down, alerts from this one are held, so you only hear about the real failure.</span>
            <select className="input" value={parent} onChange={e => setParent(e.target.value)}>
              <option value="">Nothing</option>
              {candidates.data?.filter(d => d.id !== existing.id).map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
            </select>
          </label>
        )}
        {existing && (
          <label className="check"><input type="checkbox" checked={replaceCreds} onChange={e => setReplaceCreds(e.target.checked)} /> Replace SNMP credentials <span className="hint">The stored ones are kept otherwise, and are never shown.</span></label>
        )}
        {replaceCreds && (
          <>
            <fieldset className="field monitor-mode">
              <legend>Monitor with</legend>
              <div className="segmented" role="radiogroup" aria-label="Monitor with">
                {([['snmp', 'SNMP'], ['traps', 'SNMP traps'], ['ping', 'Ping only']] as const).map(([value, label]) => (
                  <label key={value} className={mode === value ? 'on' : ''}><input type="radio" name="monitor-mode" value={value} checked={mode === value} onChange={() => setMode(value)} />{label}</label>
                ))}
              </div>
              <span className="hint">{mode === 'snmp' ? 'Polled for ports, traffic, health and everything else it reports.' : mode === 'traps' ? 'For equipment that only sends alerts, such as storage arrays. It\'s pinged for up or down, and the traps it sends are kept.' : 'Up or down, availability and latency, for equipment without SNMP.'}</span>
            </fieldset>
            {mode === 'snmp' && (
              <>
                <label className="field">SNMP version
                  <select className="input" value={snmpVersion} onChange={e => setSnmpVersion(e.target.value as '1' | '2c' | '3')}>
                    <option value="2c">v2c</option>
                    <option value="1">v1</option>
                    <option value="3">v3</option>
                  </select>
                </label>
                {snmpVersion === '3' ? v3Fields : <label className="field">Community<input className="input" type="password" required autoComplete="off" value={community} onChange={e => setCommunity(e.target.value)} /></label>}
              </>
            )}
            {mode === 'traps' && (
              <>
                <label className="field">Traps are sent with <span className="hint">Use what the device's trap destination is set to.</span>
                  <select className="input" value={trapVersion} onChange={e => setTrapVersion(e.target.value as '2c' | '3')}>
                    <option value="2c">SNMP v1 or v2c, with a community</option>
                    <option value="3">SNMP v3, with a user</option>
                  </select>
                </label>
                {trapVersion === '3' ? v3Fields : <label className="field">Community<input className="input" type="password" required autoComplete="off" value={community} onChange={e => setCommunity(e.target.value)} /></label>}
              </>
            )}
          </>
        )}
      {children}
    </Drawer>
  )
}

// Adding and editing open beside the page they came from: the device list, or the device itself.
export function AddDevice() {
  usePageTitle('Add device')
  return <DeviceForm />
}

export function EditDevice() {
  const { id = '' } = useParams()
  const device = useQuery({ queryKey: ['device', id], queryFn: () => api.get<Device>(`/devices/${id}`), refetchOnWindowFocus: false })
  if (!device.data) return null
  return (
    <DeviceForm key={device.data.id} existing={device.data}>
      {device.data.snmp_version !== 'none' && <section className="drawer-section"><CollectionSettings key={`collection-${device.data.id}`} device={device.data} /></section>}
      <section className="drawer-section"><ReadingLimits deviceId={device.data.id} /></section>
    </DeviceForm>
  )
}
