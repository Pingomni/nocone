import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Boxes, Check, ChevronDown, ChevronRight, Download, Layers, ListPlus, Pencil, Plus, Radar, Search, SearchCheck, Trash2, Users, Waypoints } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { DataTable } from '../components/DataTable'
import { Confirm, Meter, PortStatus, Status, Tile, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, bits, count } from '../lib/format'
import { calculate, hostsOf, parseIPv4, parseIPv6, split } from '../lib/ipcalc'
import type { IpamAddress, IpamChange, IpamClient, IpamField, IpamImportResult, IpamLinked, IpamLookup, IpamSection, IpamService, IpamSpace, IpamSubnet, IpamSubnetDetail, IpamVLAN, IpamVRF, Port } from '../lib/types'

const STATES = [['active', 'In use'], ['reserved', 'Reserved'], ['dhcp', 'DHCP'], ['offline', 'Offline']] as const
const stateLabel = (state: string) => STATES.find(([key]) => key === state)?.[1] ?? state
const CHANGE_LABELS: Record<string, string> = {
  'ipam.subnet_add': 'Added subnet', 'ipam.subnet_change': 'Changed subnet', 'ipam.subnet_delete': 'Deleted subnet',
  'ipam.address_add': 'Added address', 'ipam.address_change': 'Changed address', 'ipam.address_delete': 'Deleted address', 'ipam.address_reserve': 'Reserved next free address',
  'ipam.address_bulk_change': 'Changed', 'ipam.address_bulk_delete': 'Deleted',
}
const FIELD_TARGETS = [['subnet', 'Subnets'], ['address', 'IP addresses'], ['vlan', 'VLANs'], ['vrf', 'VRFs'], ['client', 'Clients'], ['service', 'Services']] as const
const FIELD_KINDS = [['text', 'Text'], ['number', 'Number'], ['date', 'Date'], ['choice', 'Choice from a list'], ['link', 'Web link']] as const

const errorText = (error: unknown) => (error instanceof Error ? error.message : 'That didn\'t work.')
const bigCount = (text: string) => (text.length > 12 ? text : count(Number(text)))

function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return <label className="ipam-field"><span>{label}</span>{children}{hint && <small className="dim">{hint}</small>}</label>
}

// Everything forms link to, cached between them.
function useLists() {
  const clients = useQuery({ queryKey: ['ipam', 'clients'], queryFn: () => api.get<IpamClient[]>('/ipam/clients') })
  const services = useQuery({ queryKey: ['ipam', 'services'], queryFn: () => api.get<IpamService[]>('/ipam/services') })
  const vlans = useQuery({ queryKey: ['ipam', 'vlans'], queryFn: () => api.get<IpamVLAN[]>('/ipam/vlans') })
  const vrfs = useQuery({ queryKey: ['ipam', 'vrfs'], queryFn: () => api.get<IpamVRF[]>('/ipam/vrfs') })
  const fields = useQuery({ queryKey: ['ipam', 'fields'], queryFn: () => api.get<IpamField[]>('/ipam/fields') })
  return { clients: clients.data ?? [], services: services.data ?? [], vlans: vlans.data ?? [], vrfs: vrfs.data ?? [], fields: fields.data ?? [] }
}

// Sorts addresses by number rather than as text, so that .9 comes before .10.
const addressSortKey = (address: string) => (address.includes(':') ? address : address.split('.').map(part => part.padStart(3, '0')).join('.'))

const NEW = '__new__'

// A list to choose from, with a way to add a new one without leaving the form.
function Picker({ label, none, value, onChange, options, newName, onNewName }: { label: string; none: string; value: string; onChange: (id: string) => void; options: { id: string; label: string }[]; newName?: string; onNewName?: (name: string) => void }) {
  const adding = newName !== undefined && value === NEW
  return (
    <Field label={label}>
      <select className="input" value={value} onChange={e => onChange(e.target.value)}>
        <option value="">{none}</option>
        {onNewName && <option value={NEW}>+ Add a new one</option>}
        {options.map(o => <option key={o.id} value={o.id}>{o.label}</option>)}
      </select>
      {adding && <input className="input" aria-label={`New ${label.toLowerCase()} name`} autoFocus placeholder="Name" value={newName} onChange={e => onNewName?.(e.target.value)} />}
    </Field>
  )
}

const asClientOption = (c: IpamClient) => ({ id: c.id, label: c.name })
const asServiceOption = (s: IpamService) => ({ id: s.id, label: s.name })
const asVlanOption = (v: IpamVLAN) => ({ id: v.id, label: `${v.number}${v.name ? ` ${v.name}` : ''}` })
const asVrfOption = (v: IpamVRF) => ({ id: v.id, label: v.name })

async function resolveNew(value: string, name: string, path: string) {
  if (value !== NEW) return value || null
  if (!name.trim()) throw new Error('Enter a name for the new one, or choose from the list.')
  return (await api.post<{ id: string }>(path, { name: name.trim() })).id
}

function CustomInputs({ appliesTo, fields, values, onChange }: { appliesTo: string; fields: IpamField[]; values: Record<string, string>; onChange: (values: Record<string, string>) => void }) {
  const mine = fields.filter(f => f.applies_to === appliesTo)
  const set = (id: string, value: string) => onChange({ ...values, [id]: value })
  return (
    <>
      {mine.map(f => (
        <Field key={f.id} label={`${f.name}${f.required ? ' (required)' : ''}`}>
          {f.kind === 'choice' ? (
            <select className="input" required={f.required} value={values[f.id] ?? ''} onChange={e => set(f.id, e.target.value)}>
              <option value="" />
              {f.choices.map(c => <option key={c} value={c}>{c}</option>)}
            </select>
          ) : <input className="input" required={f.required} type={f.kind === 'number' ? 'number' : f.kind === 'date' ? 'date' : f.kind === 'link' ? 'url' : 'text'} step={f.kind === 'number' ? 'any' : undefined} value={values[f.id] ?? ''} onChange={e => set(f.id, e.target.value)} />}
        </Field>
      ))}
    </>
  )
}

function CustomValues({ appliesTo, fields, values }: { appliesTo: string; fields: IpamField[]; values: Record<string, string> | null }) {
  const shown = fields.filter(f => f.applies_to === appliesTo && values?.[f.id])
  if (shown.length === 0) return null
  return (
    <dl className="ipam-custom">
      {shown.map(f => <div key={f.id}><dt>{f.name}</dt><dd>{f.kind === 'link' ? <a href={values?.[f.id]} target="_blank" rel="noopener noreferrer">{values?.[f.id]}</a> : values?.[f.id]}</dd></div>)}
    </dl>
  )
}

// Links to what a thing belongs to. Each opens a page listing everything else on it.
function LinkChips({ clientId, clientName, serviceId, serviceName, vlanId, vlanNumber, vlanName, vrfId, vrfName }: { clientId?: string | null; clientName?: string; serviceId?: string | null; serviceName?: string; vlanId?: string | null; vlanNumber?: number | null; vlanName?: string; vrfId?: string | null; vrfName?: string }) {
  return (
    <p className="ipam-chips">
      {clientId && clientName && <Link to={`/ipam/clients/${clientId}`}><Users size={13} aria-hidden="true" />{clientName}</Link>}
      {serviceId && serviceName && <Link to={`/ipam/services/${serviceId}`}><Boxes size={13} aria-hidden="true" />{serviceName}</Link>}
      {vlanId && vlanNumber != null && <Link to={`/ipam/vlans/${vlanId}`}><Layers size={13} aria-hidden="true" />VLAN {vlanNumber}{vlanName ? ` ${vlanName}` : ''}</Link>}
      {vrfId && vrfName && <Link to={`/ipam/vrfs/${vrfId}`}><Waypoints size={13} aria-hidden="true" />{vrfName}</Link>}
    </p>
  )
}

// Each subnet's depth, from which subnet it sits inside.
function depths(subnets: IpamSubnet[]) {
  const byId = new Map(subnets.map(s => [s.id, s]))
  const depth = (s: IpamSubnet): number => {
    let level = 0
    let parent = s.parent_id ? byId.get(s.parent_id) : undefined
    while (parent && level < 128) {
      level++
      parent = parent.parent_id ? byId.get(parent.parent_id) : undefined
    }
    return level
  }
  return new Map(subnets.map(s => [s.id, depth(s)]))
}

interface SubnetDefaults { cidr?: string; section_id?: string; vrf_id?: string | null; vlan_id?: string | null; client_id?: string | null; service_id?: string | null; location?: string }

function SubnetForm({ subnet, defaults, onClose }: { subnet?: IpamSubnet; defaults?: SubnetDefaults; onClose: (id?: string) => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const sections = useQuery({ queryKey: ['ipam', 'sections'], queryFn: () => api.get<IpamSection[]>('/ipam/sections') })
  const start = subnet ?? defaults
  const [cidr, setCidr] = useState(start?.cidr ?? '')
  const [section, setSection] = useState(start?.section_id ?? '')
  const [newSection, setNewSection] = useState('')
  const [client, setClient] = useState(start?.client_id ?? '')
  const [newClient, setNewClient] = useState('')
  const [service, setService] = useState(start?.service_id ?? '')
  const [newService, setNewService] = useState('')
  const [vlan, setVlan] = useState(start?.vlan_id ?? '')
  const [vrf, setVrf] = useState(start?.vrf_id ?? '')
  const [description, setDescription] = useState(subnet?.description ?? '')
  const [location, setLocation] = useState(start?.location ?? '')
  const [threshold, setThreshold] = useState(subnet?.threshold ?? 90)
  const [scan, setScan] = useState(subnet?.scan ?? false)
  const [custom, setCustom] = useState<Record<string, string>>(subnet?.custom ?? {})
  // New subnets don't belong in the section kept for what devices report, unless someone says so.
  const chosen = section || sections.data?.find(c => c.name !== 'Discovered')?.id || ''
  const save = useMutation({
    mutationFn: async () => {
      let sectionId = chosen
      if (newSection.trim() || !sectionId) sectionId = (await api.post<{ id: string }>('/ipam/sections', { name: newSection.trim() || 'Main' })).id
      const body = {
        cidr, section_id: sectionId, vlan_id: vlan || null, vrf_id: vrf || null, description, location, threshold, scan, custom,
        client_id: await resolveNew(client, newClient, '/ipam/clients'),
        service_id: await resolveNew(service, newService, '/ipam/services'),
      }
      if (subnet) {
        await api.put(`/ipam/subnets/${subnet.id}`, body)
        return subnet.id
      }
      return (await api.post<{ id: string }>('/ipam/subnets', body)).id
    },
    onSuccess: id => {
      queryClient.invalidateQueries({ queryKey: ['ipam'] })
      onClose(id)
    },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{subnet ? `Edit ${subnet.cidr}` : defaults?.cidr ? `Use ${defaults.cidr}` : 'Add a subnet'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <Field label="Subnet" hint={subnet ? 'Change this to resize the subnet' : 'For example 192.0.2.0/24 or 2001:db8::/64'}><input className="input mono" required autoFocus={!subnet && !defaults?.cidr} value={cidr} onChange={e => setCidr(e.target.value)} /></Field>
        <Field label="Description"><input className="input" autoFocus={Boolean(defaults?.cidr)} value={description} onChange={e => setDescription(e.target.value)} /></Field>
        <Picker label="Client" none="None" value={client} onChange={setClient} options={lists.clients.map(asClientOption)} newName={newClient} onNewName={setNewClient} />
        <Picker label="Service" none="None" value={service} onChange={setService} options={lists.services.map(asServiceOption)} newName={newService} onNewName={setNewService} />
        <Picker label="VLAN" none="None" value={vlan} onChange={setVlan} options={lists.vlans.map(asVlanOption)} />
        <Picker label="VRF" none="Main routing table" value={vrf} onChange={setVrf} options={lists.vrfs.map(asVrfOption)} />
        <Field label="Section">
          <select className="input" value={chosen} onChange={e => setSection(e.target.value)} disabled={Boolean(newSection.trim())}>
            {!chosen && <option value="">New section called Main</option>}
            {(sections.data ?? []).map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
          </select>
        </Field>
        <Field label="Or a new section"><input className="input" value={newSection} onChange={e => setNewSection(e.target.value)} /></Field>
        <Field label="Location"><input className="input" value={location} onChange={e => setLocation(e.target.value)} /></Field>
        <Field label="Warn when taken (%)" hint="0 turns it off. Shown under Problems."><input className="input" type="number" min={0} max={100} value={threshold} onChange={e => setThreshold(Number(e.target.value))} /></Field>
        <CustomInputs appliesTo="subnet" fields={lists.fields} values={custom} onChange={setCustom} />
      </div>
      <label className="ipam-check"><input type="checkbox" checked={scan} onChange={e => setScan(e.target.checked)} /> Scan every 30 minutes with ping, from this server (IPv4, /22 or smaller)</label>
      <div className="ipam-buttons">
        <button className="btn primary" disabled={save.isPending}>{subnet ? 'Save' : 'Add subnet'}</button>
        <button type="button" className="btn" onClick={() => onClose()}>Cancel</button>
      </div>
    </form>
  )
}

export function IpamSubnets({ canWrite }: { canWrite: boolean }) {
  usePageTitle('IP addresses')
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const queryClient = useQueryClient()
  const subnets = useQuery({ queryKey: ['ipam', 'subnets'], queryFn: () => api.get<IpamSubnet[]>('/ipam/subnets'), refetchInterval: 60_000 })
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<Set<string>>(new Set())
  const filter = params.get('q') ?? ''
  const sectionFilter = params.get('section') ?? ''
  const clientFilter = params.get('client') ?? ''
  const discover = useMutation({ mutationFn: () => api.post('/ipam/discover'), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }) })
  const all = useMemo(() => subnets.data ?? [], [subnets.data])
  const level = useMemo(() => depths(all), [all])
  const hasChildren = useMemo(() => new Set(all.map(s => s.parent_id).filter(Boolean) as string[]), [all])
  const sections = useMemo(() => [...new Set(all.map(s => s.section_name))].sort(), [all])
  const clients = useMemo(() => [...new Set(all.map(s => s.client_name).filter(Boolean))].sort(), [all])
  const primaries = all.filter(s => !s.parent_id)
  const needle = filter.trim().toLowerCase()
  const filtering = Boolean(needle || sectionFilter || clientFilter)
  const byId = useMemo(() => new Map(all.map(s => [s.id, s])), [all])
  const visible = (s: IpamSubnet) => {
    let parent = s.parent_id ? byId.get(s.parent_id) : undefined
    while (parent) {
      if (!open.has(parent.id)) return false
      parent = parent.parent_id ? byId.get(parent.parent_id) : undefined
    }
    return true
  }
  const shown = all.filter(s => (filtering
    ? (!sectionFilter || s.section_name === sectionFilter) && (!clientFilter || s.client_name === clientFilter) && (!needle || [s.cidr, s.description, s.location, s.vrf_name, s.vlan_name, s.client_name, s.service_name, String(s.vlan_number ?? '')].some(v => v.toLowerCase().includes(needle)))
    : visible(s)))
  const crowded = all.filter(s => s.threshold > 0 && s.percent >= s.threshold && !/\/(29|30|31|32)$/.test(s.cidr))
  const update = (key: string, value: string) => setParams(previous => { const next = new URLSearchParams(previous); if (value) next.set(key, value); else next.delete(key); return next }, { replace: true })
  const toggle = (id: string) => setOpen(previous => { const next = new Set(previous); if (next.has(id)) next.delete(id); else next.add(id); return next })
  return (
    <>
      <div className="head">
        <h1>IP addresses<span className="sub">Who has what, what's used and what's free, kept up to date from your devices</span></h1>
        <div className="ipam-buttons">
          <a className="btn" href="/api/v1/ipam/export.csv"><Download size={15} aria-hidden="true" /> Export</a>
          {canWrite && <button type="button" className="btn" disabled={discover.isPending} onClick={() => discover.mutate()}><Radar size={15} aria-hidden="true" /> {discover.isPending ? 'Reading devices…' : 'Read devices now'}</button>}
          {canWrite && <button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add subnet</button>}
        </div>
      </div>
      {subnets.isError && <div className="notice" role="alert">{subnets.error.message}</div>}
      {discover.isError && <div className="notice" role="alert">{discover.error.message}</div>}
      {adding && <SubnetForm onClose={id => { setAdding(false); if (id) navigate(`/ipam/subnets/${id}`) }} />}
      <div className="grid ipam-tiles">
        <Tile label="Primary subnets" value={count(primaries.length)} detail={`${count(all.length)} subnets in all`} />
        <Tile label="IPs in use" value={count(primaries.reduce((sum, s) => sum + s.used, 0))} detail={`and ${count(primaries.reduce((sum, s) => sum + s.reserved, 0))} reserved`} />
        <Tile label="Clients" value={count(clients.length)} detail="With a subnet of their own" />
        <Tile label="Nearly full" value={count(crowded.length)} detail={crowded.length ? crowded.slice(0, 2).map(s => s.cidr).join(', ') : 'None past their warning level'} />
      </div>
      <div className="ipam-filters">
        <label className="ipam-search"><Search size={15} aria-hidden="true" /><span className="sr-label">Filter subnets</span><input className="input" type="search" placeholder="Filter by address, client, service, VLAN…" value={filter} onChange={e => update('q', e.target.value)} /></label>
        <label><span className="sr-label">Client</span>
          <select className="input" value={clientFilter} onChange={e => update('client', e.target.value)}>
            <option value="">All clients</option>
            {clients.map(s => <option key={s} value={s}>{s}</option>)}
          </select>
        </label>
        <label><span className="sr-label">Section</span>
          <select className="input" value={sectionFilter} onChange={e => update('section', e.target.value)}>
            <option value="">All sections</option>
            {sections.map(s => <option key={s} value={s}>{s}</option>)}
          </select>
        </label>
        {!filtering && hasChildren.size > 0 && <button type="button" className="btn small" onClick={() => setOpen(open.size ? new Set() : new Set(hasChildren))}>{open.size ? 'Collapse all' : 'Expand all'}</button>}
      </div>
      {subnets.isPending ? <p role="status" className="loading">Loading…</p> : all.length === 0 ? (
        <div className="card empty"><h2>No subnets yet</h2><p>NOCOne reads subnets from your devices every 5 minutes, or you can add one yourself.</p></div>
      ) : (
        <section className="card">
          <div className="tbl"><table className="ipam-table">
            <thead><tr><th>Subnet</th><th>Client</th><th>Service</th><th>VLAN</th><th>VRF</th><th>Description</th><th className="num" title="Addresses in use now">Used</th><th className="num" title="In use, reserved, or inside a smaller subnet">Taken</th><th className="num">Free</th><th className="ipam-meter">% taken</th></tr></thead>
            <tbody>
              {shown.map(s => (
                <tr key={s.id}>
                  <td className="mono nw" style={{ paddingLeft: 8 + (filtering ? 0 : (level.get(s.id) ?? 0) * 20) }}>
                    {!filtering && (hasChildren.has(s.id)
                      ? <button type="button" className="ipam-toggle" aria-expanded={open.has(s.id)} aria-label={`${open.has(s.id) ? 'Hide' : 'Show'} subnets inside ${s.cidr}`} onClick={() => toggle(s.id)}>{open.has(s.id) ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}</button>
                      : <span className="ipam-toggle-gap" />)}
                    <Link to={`/ipam/subnets/${s.id}`}>{s.cidr}</Link>
                  </td>
                  <td className="nw">{s.client_id ? <Link to={`/ipam/clients/${s.client_id}`}>{s.client_name}</Link> : <span className="dim">–</span>}</td>
                  <td className="nw">{s.service_id ? <Link to={`/ipam/services/${s.service_id}`}>{s.service_name}</Link> : <span className="dim">–</span>}</td>
                  <td className="nw">{s.vlan_id && s.vlan_number != null ? <Link to={`/ipam/vlans/${s.vlan_id}`}>{s.vlan_number}</Link> : <span className="dim">–</span>}</td>
                  <td className="nw">{s.vrf_id ? <Link to={`/ipam/vrfs/${s.vrf_id}`}>{s.vrf_name}</Link> : <span className="dim">–</span>}</td>
                  <td className="ipam-desc" title={s.description}>{s.description || <span className="dim">–</span>}</td>
                  <td className="num">{count(s.used)}</td>
                  <td className="num">{bigCount(s.taken)}</td>
                  <td className="num">{bigCount(s.free_count)}</td>
                  <td className="ipam-meter"><Meter percent={s.percent} /></td>
                </tr>
              ))}
            </tbody>
          </table></div>
          {shown.length === 0 && <p className="dim">Nothing matches that filter.</p>}
        </section>
      )}
    </>
  )
}

function AddressForm({ subnet, address, startAddress, onClose }: { subnet: IpamSubnetDetail; address?: IpamAddress; startAddress?: string; onClose: () => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const [text, setText] = useState(address?.address ?? startAddress ?? '')
  const [state, setState] = useState(address?.state ?? 'active')
  const [hostname, setHostname] = useState(address?.hostname ?? '')
  const [description, setDescription] = useState(address?.description ?? '')
  const [owner, setOwner] = useState(address?.owner ?? '')
  const [mac, setMac] = useState(address?.mac ?? '')
  const [client, setClient] = useState(address?.client_id ?? '')
  const [newClient, setNewClient] = useState('')
  const [service, setService] = useState(address?.service_id ?? '')
  const [newService, setNewService] = useState('')
  const [vlan, setVlan] = useState(address?.vlan_id ?? '')
  const [vrf, setVrf] = useState(address?.vrf_id ?? '')
  const [custom, setCustom] = useState<Record<string, string>>(address?.custom ?? {})
  const save = useMutation({
    mutationFn: async () => {
      const body = {
        subnet_id: subnet.id, address: text, state, hostname, description, owner, mac, vlan_id: vlan || null, vrf_id: vrf || null, custom,
        client_id: await resolveNew(client, newClient, '/ipam/clients'),
        service_id: await resolveNew(service, newService, '/ipam/services'),
      }
      return address ? api.put(`/ipam/addresses/${address.id}`, body) : api.post('/ipam/addresses', body)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  const remove = useMutation({
    mutationFn: () => api.delete(`/ipam/addresses/${address?.id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  const lookup = useLookup()
  const follows = (name: string) => `Same as the subnet${name ? ` (${name})` : ''}`
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{address ? `Edit ${address.address}` : 'Record an address'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      {remove.isError && <div className="notice" role="alert">{errorText(remove.error)}</div>}
      <div className="ipam-fields">
        <Field label="Address"><input className="input mono" required autoFocus={!address} value={text} onChange={e => setText(e.target.value)} /></Field>
        <Field label="State"><select className="input" value={state} onChange={e => setState(e.target.value)}>{STATES.map(([key, label]) => <option key={key} value={key}>{label}</option>)}</select></Field>
        <Field label="Hostname"><input className="input" autoFocus={Boolean(address)} value={hostname} onChange={e => setHostname(e.target.value)} /></Field>
        <Picker label="Client" none={follows(subnet.client_name)} value={client} onChange={setClient} options={lists.clients.map(asClientOption)} newName={newClient} onNewName={setNewClient} />
        <Picker label="Service" none={follows(subnet.service_name)} value={service} onChange={setService} options={lists.services.map(asServiceOption)} newName={newService} onNewName={setNewService} />
        <Picker label="VLAN" none={follows(subnet.vlan_number != null ? String(subnet.vlan_number) : '')} value={vlan} onChange={setVlan} options={lists.vlans.map(asVlanOption)} />
        <Picker label="VRF" none={follows(subnet.vrf_name)} value={vrf} onChange={setVrf} options={lists.vrfs.map(asVrfOption)} />
        <Field label="Owner or contact"><input className="input" value={owner} onChange={e => setOwner(e.target.value)} /></Field>
        <Field label="MAC address"><input className="input mono" value={mac} onChange={e => setMac(e.target.value)} /></Field>
        <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
        <CustomInputs appliesTo="address" fields={lists.fields} values={custom} onChange={setCustom} />
      </div>
      <div className="ipam-buttons">
        <button className="btn primary" disabled={save.isPending}>Save</button>
        <button type="button" className="btn" onClick={onClose}>Cancel</button>
        {address && <button type="button" className="btn danger" disabled={remove.isPending} onClick={() => remove.mutate()}><Trash2 size={14} aria-hidden="true" /> Delete</button>}
      </div>
      <div className="ipam-form-lookup">
        <button type="button" className="btn small" disabled={!text.trim() || lookup.isPending} onClick={() => lookup.mutate({ query: text.trim() })}><SearchCheck size={13} aria-hidden="true" /> {lookup.isPending ? 'Looking up…' : `nslookup ${text.trim()}`}</button>
        {lookup.isError && <div className="notice" role="alert">{errorText(lookup.error)}</div>}
        {lookup.data && <LookupResult result={lookup.data} onUseName={name => setHostname(name)} />}
      </div>
      {address?.source === 'discovered' && <p className="dim">If a device still reports this address, NOCOne will add it back after you delete it.</p>}
    </form>
  )
}

// A square for each usable address. Colour shows its state, and the title and table say the same in words.
function AddressMap({ cidr, addresses, childrenList, onPick, onChild }: { cidr: string; addresses: IpamAddress[]; childrenList: IpamSubnet[]; onPick: (address: string) => void; onChild: (id: string) => void }) {
  const hosts = useMemo(() => hostsOf(cidr), [cidr])
  const byAddress = useMemo(() => new Map(addresses.map(a => [a.address, a])), [addresses])
  const childRanges = useMemo(() => childrenList.flatMap(c => {
    const calc = calculate(c.cidr)
    if (!calc || calc.family !== 4) return []
    return [{ id: c.id, cidr: c.cidr, client: c.client_name, from: parseIPv4(calc.network) as bigint, to: parseIPv4(calc.last) as bigint }]
  }), [childrenList])
  if (!hosts) return null
  const inside = (host: string) => {
    const n = parseIPv4(host) as bigint
    return childRanges.find(c => n >= c.from && n <= c.to)
  }
  return (
    <section className="card ipam-section">
      <div className="ipam-map-head">
        <h2 className="panel-title">Address map</h2>
        <div className="ipam-key">
          <span><i className="used" />In use</span><span><i className="reserved" />Reserved</span><span><i className="dhcp" />DHCP</span><span><i className="offline" />Offline</span>{childRanges.length > 0 && <span><i className="child" />Smaller subnet</span>}<span><i className="free" />Free</span>
        </div>
      </div>
      <div className="ipam-map">
        {hosts.map(host => {
          const child = inside(host)
          const a = byAddress.get(host)
          const last = host.slice(host.lastIndexOf('.') + 1)
          if (child) {
            const label = `${host}: in ${child.cidr}${child.client ? `, ${child.client}` : ''}`
            return <button type="button" key={host} className="ipam-cell child" title={label} aria-label={label} onClick={() => onChild(child.id)}>{last}</button>
          }
          const state = a ? (a.state === 'active' ? 'used' : a.state) : 'free'
          const label = a ? `${host}: ${stateLabel(a.state)}${a.hostname ? `, ${a.hostname}` : ''}${a.client_name ? `, ${a.client_name}` : ''}` : `${host}: free`
          return <button type="button" key={host} className={`ipam-cell ${state}`} title={label} aria-label={label} onClick={() => onPick(host)}>{last}</button>
        })}
      </div>
    </section>
  )
}

const toNumber = (text: string, family: 4 | 6) => (family === 4 ? parseIPv4(text) : parseIPv6(text)) ?? 0n

// The whole subnet drawn to scale: what's taken, and each free block you could use.
function SpaceBar({ subnet, blocks, onUse }: { subnet: IpamSubnetDetail; blocks: string[]; onUse: (cidr: string) => void }) {
  const calc = calculate(subnet.cidr)
  if (!calc) return null
  const start = toNumber(calc.network, calc.family)
  const place = (cidr: string) => {
    const c = calculate(cidr)
    if (!c) return { left: 0, width: 0 }
    const scale = 1_000_000n
    const left = Number(((toNumber(c.network, c.family) - start) * scale) / calc.total) / 10_000
    return { left, width: Number((c.total * scale) / calc.total) / 10_000 }
  }
  return (
    <div className="ipam-bar" role="group" aria-label={`Layout of ${subnet.cidr}`}>
      {subnet.children.map(c => { const at = place(c.cidr); return <Link key={c.id} className="ipam-bar-part child" to={`/ipam/subnets/${c.id}`} style={{ left: `${at.left}%`, width: `${at.width}%` }} title={`${c.cidr}${c.client_name ? `, ${c.client_name}` : ''}`} aria-label={`Open ${c.cidr}`} /> })}
      {blocks.map(b => { const at = place(b); return <button type="button" key={b} className="ipam-bar-part free" style={{ left: `${at.left}%`, width: `${at.width}%` }} title={`${b} is free`} aria-label={`Use ${b}`} onClick={() => onUse(b)} /> })}
    </div>
  )
}

// From a subnet down to a single address, how many of each size are still free.
function FreeSubnets({ subnet, canWrite, onUse }: { subnet: IpamSubnetDetail; canWrite: boolean; onUse: (cidr: string) => void }) {
  const [level, setLevel] = useState(0)
  const space = useQuery({
    queryKey: ['ipam', 'space', subnet.id, level],
    queryFn: () => api.get<IpamSpace>(`/ipam/subnets/${subnet.id}/space${level ? `?level=${level}` : ''}`),
    placeholderData: previous => previous,
  })
  const calc = calculate(subnet.cidr)
  if (!calc) return null
  const width = calc.family === 4 ? 32 : 128
  const levels = space.data?.levels ?? []
  const fmtCount = (text: string) => bigCount(text)
  const size = (prefix: number) => 1n << BigInt(width - prefix)
  const list = space.data?.level === level ? space.data.list : []
  return (
    <section className="card ipam-section">
      <div className="ipam-map-head">
        <h2 className="panel-title">Free subnets in {subnet.cidr}</h2>
        <div className="ipam-key"><span><i className="free-block" />Free</span><span><i className="child" />Smaller subnet</span><span><i className="used" />Taken IP</span></div>
      </div>
      <SpaceBar subnet={subnet} blocks={space.data?.blocks ?? []} onUse={onUse} />
      {levels.length === 0 ? <p className="dim">This subnet can't be divided any further.</p> : (
        <div className="tbl"><table>
          <thead><tr><th>Size</th><th className="num">Free to use</th><th className="num">Addresses each</th><th /></tr></thead>
          <tbody>
            {levels.map(l => {
              const open = level === l.prefix
              const empty = l.count === '0'
              return (
                <tr key={l.prefix} className={empty ? 'ipam-level-empty' : undefined}>
                  <td className="mono nw">/{l.prefix}</td>
                  <td className="num"><strong>{fmtCount(l.count)}</strong></td>
                  <td className="num dim">{size(l.prefix).toString().length > 12 ? size(l.prefix).toString() : count(Number(size(l.prefix)))}</td>
                  <td className="ipam-level-action">{!empty && <button type="button" className="btn small" aria-expanded={open} onClick={() => setLevel(open ? 0 : l.prefix)}>{open ? 'Hide' : 'Show them'}</button>}</td>
                </tr>
              )
            })}
          </tbody>
        </table></div>
      )}
      {level > 0 && (
        <div className="ipam-blocks">
          <h3>/{level} blocks you can use{list.length >= 256 ? ' (first 256)' : ''}</h3>
          {canWrite ? <p className="dim">Click one to give it to a client or service.</p> : null}
          <ul>
            {list.map(cidr => <li key={cidr}>{canWrite ? <button type="button" className="ipam-block mono" onClick={() => onUse(cidr)}><ListPlus size={13} aria-hidden="true" />{cidr}</button> : <span className="ipam-block mono">{cidr}</span>}</li>)}
          </ul>
        </div>
      )}
    </section>
  )
}

// Change many addresses at once.
function BulkBar({ selected, onDone }: { selected: string[]; onDone: () => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const [key, setKey] = useState('client_id')
  const [value, setValue] = useState('')
  const [confirm, setConfirm] = useState(false)
  const apply = useMutation({
    mutationFn: (deleting: boolean) => api.post('/ipam/addresses/bulk', deleting ? { ids: selected, delete: true } : { ids: selected, set: { [key]: value } }),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); setConfirm(false); onDone() },
  })
  const options = key === 'client_id' ? lists.clients.map(asClientOption) : key === 'service_id' ? lists.services.map(asServiceOption) : key === 'vlan_id' ? lists.vlans.map(asVlanOption) : key === 'vrf_id' ? lists.vrfs.map(asVrfOption) : STATES.map(([id, label]) => ({ id, label }))
  return (
    <div className="ipam-bulk" role="group" aria-label="Change selected addresses">
      <strong>{count(selected.length)} selected</strong>
      <label><span className="sr-label">What to change</span>
        <select className="input" value={key} onChange={e => { setKey(e.target.value); setValue(e.target.value === 'state' ? 'active' : '') }}>
          <option value="client_id">Set client</option><option value="service_id">Set service</option><option value="vlan_id">Set VLAN</option><option value="vrf_id">Set VRF</option><option value="state">Set state</option>
        </select>
      </label>
      <label><span className="sr-label">New value</span>
        <select className="input" value={value} onChange={e => setValue(e.target.value)}>
          {key !== 'state' && <option value="">Follow the subnet</option>}
          {options.map(o => <option key={o.id} value={o.id}>{o.label}</option>)}
        </select>
      </label>
      <button type="button" className="btn primary small" disabled={apply.isPending} onClick={() => apply.mutate(false)}>Apply</button>
      <button type="button" className="btn danger small" disabled={apply.isPending} onClick={() => setConfirm(true)}><Trash2 size={13} aria-hidden="true" /> Delete</button>
      <button type="button" className="btn small" onClick={onDone}>Clear</button>
      {apply.isError && <span className="ipam-error" role="alert">{errorText(apply.error)}</span>}
      <Confirm open={confirm} title={`Delete ${count(selected.length)} addresses?`} body="Any that a device still reports will come back, without your notes." confirm="Delete" onConfirm={() => apply.mutate(true)} onCancel={() => setConfirm(false)} busy={apply.isPending} />
    </div>
  )
}

const DNS_LABELS = {
  match: 'Name and address agree',
  mismatch: 'Name points to a different address',
  no_forward: 'Name has no address',
  none: 'No DNS name',
} as const

function DnsBadge({ address }: { address: IpamAddress }) {
  if (!address.dns_status) return <span className="dim">Not checked</span>
  const label = DNS_LABELS[address.dns_status]
  if (address.dns_status === 'none') return <span className="dim" title={label}>No name</span>
  return <span className="ipam-dns"><Status kind={address.dns_status === 'match' ? 'good' : 'warning'}><span className="sr-label">{label}</span></Status><span title={label}>{address.dns_name}</span></span>
}

// What DNS says about one IP or name, as nslookup would show it.
function LookupResult({ result, onUseName }: { result: IpamLookup; onUseName?: (name: string) => void }) {
  const list = (label: string, values: string[]) => values.length > 0 && <div key={label}><dt>{label}</dt><dd className="mono">{values.map(v => <span key={v}>{v}</span>)}</dd></div>
  const nothing = !result.error && (result.kind === 'address' ? result.names.length === 0 : result.a.length + result.aaaa.length + result.mx.length + result.ns.length + result.txt.length === 0 && !result.cname)
  return (
    <div className="ipam-lookup-result" role="status">
      <p className="dim">{result.query} · {result.server ? `Server ${result.server}` : 'This server\'s DNS'} · {count(result.took_ms)} ms</p>
      {result.error && <div className="notice" role="alert">{result.error}</div>}
      {nothing && <p><strong>{result.kind === 'address' ? 'No DNS name for this address.' : 'No records found for this name.'}</strong></p>}
      {result.kind === 'address' && result.names.map(n => (
        <div className="ipam-lookup-name" key={n.name}>
          <Status kind={n.matches ? 'good' : 'warning'}><span className="sr-label">{n.matches ? 'Agrees' : 'Disagrees'}</span></Status>
          <div>
            <strong className="mono">{n.name}</strong>
            <p className="dim">{n.matches ? `Points back to this address${n.addresses.length > 1 ? `, and to ${n.addresses.filter(a => a !== result.query).join(', ')}` : ''}.` : n.addresses.length ? `Points to ${n.addresses.join(', ')}, not this address.` : 'This name has no address of its own.'}</p>
          </div>
          {onUseName && <button type="button" className="btn small" onClick={() => onUseName(n.name)}><Check size={13} aria-hidden="true" /> Use as hostname</button>}
        </div>
      ))}
      {result.kind === 'name' && (
        <dl className="ipam-lookup-records">
          {result.cname && <div><dt>Canonical name</dt><dd className="mono"><span>{result.cname}</span></dd></div>}
          {list('IPv4 (A)', result.a)}
          {list('IPv6 (AAAA)', result.aaaa)}
          {list('Mail (MX)', result.mx.map(m => `${m.preference} ${m.host}`))}
          {list('Name servers (NS)', result.ns)}
          {list('Text (TXT)', result.txt)}
        </dl>
      )}
    </div>
  )
}

function useLookup() {
  return useMutation({
    mutationFn: ({ query, server }: { query: string; server?: string }) => {
      const params = new URLSearchParams({ q: query })
      if (server) params.set('server', server)
      return api.get<IpamLookup>(`/ipam/lookup?${params}`)
    },
  })
}

// Looks up one recorded address where it's listed, and saves the answer for the table.
function AddressLookup({ address, canWrite }: { address: IpamAddress; canWrite: boolean }) {
  const queryClient = useQueryClient()
  const [ran, setRan] = useState<IpamLookup | null>(null)
  const lookup = useQuery({
    queryKey: ['ipam-lookup', address.id],
    queryFn: async () => {
      const result = await api.get<IpamLookup>(`/ipam/lookup?q=${encodeURIComponent(address.address)}`)
      setRan(result)
      if (canWrite) {
        await api.post(`/ipam/addresses/${address.id}/dns`)
        queryClient.invalidateQueries({ queryKey: ['ipam', 'subnet'] })
      }
      return result
    },
    gcTime: 0,
    staleTime: 0,
    retry: false,
  })
  const useName = useMutation({
    mutationFn: (name: string) => api.put(`/ipam/addresses/${address.id}`, { address: address.address, state: address.state, hostname: name, description: address.description, owner: address.owner, mac: address.mac, client_id: address.client_id, service_id: address.service_id, vlan_id: address.vlan_id, vrf_id: address.vrf_id, custom: address.custom ?? {} }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }),
  })
  if (lookup.isError) return <div className="notice" role="alert">{errorText(lookup.error)}</div>
  if (!ran) return <p role="status" className="dim">Looking up {address.address}…</p>
  return (
    <>
      {useName.isError && <div className="notice" role="alert">{errorText(useName.error)}</div>}
      <LookupResult result={ran} onUseName={canWrite && ran.names.length > 0 ? name => useName.mutate(name) : undefined} />
    </>
  )
}

function AddressRows({ addresses, canWrite, selected, onToggle, onEdit, showSubnet }: { addresses: IpamAddress[]; canWrite: boolean; selected?: Set<string>; onToggle?: (id: string) => void; onEdit?: (a: IpamAddress) => void; showSubnet?: boolean }) {
  const [looking, setLooking] = useState('')
  return (
    <DataTable id={showSubnet ? 'ipam-linked-addresses' : 'ipam-addresses'} exportName="addresses" rows={addresses} rowKey={a => a.id} defaultSort="address" expanded={a => (looking === a.id ? <AddressLookup address={a} canWrite={canWrite} /> : null)} empty="No addresses recorded." columns={[
      ...(selected ? [{ key: 'select', label: '', fixed: true, className: 'ipam-select', render: (a: IpamAddress) => <input type="checkbox" aria-label={`Select ${a.address}`} checked={selected.has(a.id)} onChange={() => onToggle?.(a.id)} /> }] : []),
      { key: 'address', label: 'Address', fixed: true, nowrap: true, className: 'mono', value: a => a.address, sortBy: a => addressSortKey(a.address), render: a => (canWrite && onEdit ? <button type="button" className="ipam-link" onClick={() => onEdit(a)}>{a.address}</button> : <Link to={`/ipam/subnets/${a.subnet_id}`}>{a.address}</Link>) },
      ...(showSubnet ? [{ key: 'subnet', label: 'Subnet', nowrap: true, className: 'mono', value: (a: IpamAddress) => a.subnet_cidr, render: (a: IpamAddress) => <Link to={`/ipam/subnets/${a.subnet_id}`}>{a.subnet_cidr}</Link> }] : []),
      { key: 'state', label: 'State', nowrap: true, value: a => stateLabel(a.state), render: a => <Status kind={a.state === 'active' ? 'good' : a.state === 'offline' ? 'off' : 'warning'}>{stateLabel(a.state)}</Status> },
      { key: 'hostname', label: 'Hostname', value: a => a.hostname },
      { key: 'dns', label: 'DNS name', nowrap: true, value: a => a.dns_name, render: a => <DnsBadge address={a} /> },
      { key: 'client', label: 'Client', nowrap: true, value: a => a.client_name },
      { key: 'service', label: 'Service', nowrap: true, value: a => a.service_name },
      { key: 'vlan', label: 'VLAN', nowrap: true, value: a => a.vlan_number },
      { key: 'vrf', label: 'VRF', nowrap: true, hidden: true, value: a => a.vrf_name },
      { key: 'owner', label: 'Owner', hidden: true, value: a => a.owner },
      { key: 'description', label: 'Description', className: 'ipam-desc', value: a => a.description },
      { key: 'mac', label: 'MAC', nowrap: true, className: 'mono dim', value: a => a.mac },
      { key: 'device', label: 'On device', nowrap: true, value: a => a.device_name || a.seen_on, render: a => <>{a.device_id ? <Link to={`/devices/${a.device_id}`}>{a.device_name}</Link> : (a.seen_on ? <span className="dim">Seen on {a.seen_on}</span> : <span className="dim">–</span>)}{a.device_id && a.port && <span className="dim"> {a.port}</span>}</> },
      { key: 'seen', label: 'Last seen', nowrap: true, value: a => a.last_seen, render: a => <span className="dim">{a.last_seen ? ago(a.last_seen) : 'Never'}</span> },
      { key: 'nslookup', label: '', fixed: true, nowrap: true, render: a => <button type="button" className="btn small" aria-expanded={looking === a.id} aria-label={`nslookup ${a.address}`} onClick={() => setLooking(looking === a.id ? '' : a.id)}><SearchCheck size={13} aria-hidden="true" /> nslookup</button> },
    ]} />
  )
}

export function IpamSubnetPage({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const lists = useLists()
  const detail = useQuery({
    queryKey: ['ipam', 'subnet', id],
    queryFn: () => api.get<IpamSubnetDetail>(`/ipam/subnets/${id}`),
    refetchInterval: query => (query.state.data?.scanning ? 3_000 : 60_000),
  })
  const changes = useQuery({ queryKey: ['ipam', 'changes', id], queryFn: () => api.get<IpamChange[]>(`/ipam/subnets/${id}/changes`) })
  usePageTitle(detail.data?.cidr ?? 'Subnet')
  const [editing, setEditing] = useState(false)
  const [using, setUsing] = useState<string | null>(null)
  const [picking, setPicking] = useState<{ address?: IpamAddress; start?: string } | null>(null)
  const [confirming, setConfirming] = useState(false)
  const [given, setGiven] = useState('')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [tabParams, setTabParams] = useSearchParams()
  const tab = tabParams.get('tab') ?? 'overview'
  const openTab = (next: string) => setTabParams(next === 'overview' ? {} : { tab: next }, { replace: true })
  const scan = useMutation({ mutationFn: () => api.post(`/ipam/subnets/${id}/scan`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }) })
  const next = useMutation({
    mutationFn: () => api.post<{ address: string }>(`/ipam/subnets/${id}/next`, {}),
    onSuccess: reply => { setGiven(reply.address); queryClient.invalidateQueries({ queryKey: ['ipam'] }) },
  })
  const remove = useMutation({ mutationFn: () => api.delete(`/ipam/subnets/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); navigate('/ipam') } })
  const lookupAll = useMutation({ mutationFn: () => api.post<{ checked: number }>(`/ipam/subnets/${id}/dns`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }) })
  if (detail.isPending) return <p role="status" className="loading">Loading…</p>
  if (detail.isError) return <div className="notice" role="alert">{detail.error.message}</div>
  const d = detail.data
  const addresses = d.addresses
  const pick = (address: string) => {
    if (!canWrite) return
    const known = d.addresses.find(a => a.address === address)
    setPicking(known ? { address: known } : { start: address })
  }
  const use = (cidr: string) => {
    if (!canWrite) return
    const [address, bitsText] = cidr.split('/')
    if (bitsText === (address.includes(':') ? '128' : '32')) { setPicking({ start: address }); setUsing(null) } else { setUsing(cidr); setPicking(null) }
    window.scrollTo({ top: 0, behavior: 'smooth' })
  }
  const toggle = (rowId: string) => setSelected(previous => { const nextSet = new Set(previous); if (nextSet.has(rowId)) nextSet.delete(rowId); else nextSet.add(rowId); return nextSet })
  const calc = calculate(d.cidr)
  const isV4Scannable = calc?.family === 4 && calc.prefix >= 22
  return (
    <>
      <div className="head">
        <h1><span className="ipam-crumb"><Link to="/ipam">IP addresses</Link><ChevronRight size={16} aria-hidden="true" /></span><span className="mono">{d.cidr}</span>
          <span className="sub">{[d.description, d.section_name, d.location, calc ? `${calc.firstHost} to ${calc.lastHost}` : ''].filter(Boolean).join(' · ')}</span>
        </h1>
        <div className="ipam-buttons">
          <a className="btn" href={`/api/v1/ipam/subnets/${id}/export.csv`}><Download size={15} aria-hidden="true" /> Export</a>
          {canWrite && isV4Scannable && <button type="button" className="btn" disabled={scan.isPending || d.scanning} onClick={() => scan.mutate()}><Radar size={15} aria-hidden="true" /> {d.scanning ? 'Scanning…' : 'Scan now'}</button>}
          {canWrite && <button type="button" className="btn" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button>}
          {canWrite && <button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button>}
          {canWrite && d.next_free && <button type="button" className="btn primary" disabled={next.isPending} onClick={() => next.mutate()}>Reserve next free</button>}
        </div>
      </div>
      <LinkChips clientId={d.client_id} clientName={d.client_name} serviceId={d.service_id} serviceName={d.service_name} vlanId={d.vlan_id} vlanNumber={d.vlan_number} vlanName={d.vlan_name} vrfId={d.vrf_id} vrfName={d.vrf_name} />
      <CustomValues appliesTo="subnet" fields={lists.fields} values={d.custom} />
      {scan.isError && <div className="notice" role="alert">{errorText(scan.error)}</div>}
      {next.isError && <div className="notice" role="alert">{errorText(next.error)}</div>}
      {given && <p className="problem-result" role="status">Reserved <strong className="mono">{given}</strong>. Click it in the map to add a client and hostname.</p>}
      {editing && <SubnetForm subnet={d} onClose={() => setEditing(false)} />}
      {using && <SubnetForm key={using} defaults={{ cidr: using, section_id: d.section_id, vrf_id: d.vrf_id, vlan_id: d.vlan_id, client_id: d.client_id, service_id: d.service_id, location: d.location }} onClose={newId => { setUsing(null); if (newId) navigate(`/ipam/subnets/${newId}`) }} />}
      {picking && <AddressForm key={picking.address?.id ?? picking.start ?? 'new'} subnet={d} address={picking.address} startAddress={picking.start} onClose={() => setPicking(null)} />}
      <div className="grid ipam-tiles">
        <Tile label="Used IPs" value={count(d.used)} detail={`In use now · ${count(d.reserved)} reserved or offline`} />
        <Tile label="Taken IPs" value={bigCount(d.taken)} detail={`${d.percent > 0 && d.percent < 1 ? d.percent.toFixed(2) : Math.round(d.percent)}% of ${bigCount(d.capacity)}, with smaller subnets`} />
        <Tile label="Free IPs" value={bigCount(d.free_count)} detail={d.next_free ? `Next free: ${d.next_free}` : 'This subnet is full'} />
        <Tile label="Last scan" value={d.last_scan_at ? ago(d.last_scan_at) : d.scan ? 'Waiting' : 'Off'} detail={d.last_scan_at ? `${count(d.last_scan_alive ?? 0)} answered` : d.scan ? 'Every 30 minutes' : 'Not scanned by schedule'} />
      </div>
      <nav className="subtabs" aria-label="Subnet sections">
        {([['overview', 'Overview'], ['addresses', `Addresses (${count(d.addresses.length)})`], ['free', 'Free space'], ['history', 'History']] as const).map(([key, label]) => <button type="button" key={key} aria-current={tab === key ? 'page' : undefined} onClick={() => openTab(key)}>{label}</button>)}
      </nav>
      {tab === 'free' && <FreeSubnets subnet={d} canWrite={canWrite} onUse={use} />}
      {tab === 'overview' && <AddressMap cidr={d.cidr} addresses={d.addresses} childrenList={d.children} onPick={pick} onChild={childId => navigate(`/ipam/subnets/${childId}`)} />}
      {tab === 'overview' && d.children.length > 0 && (
        <section className="card ipam-section">
          <h2 className="panel-title">Subnets inside this one</h2>
          <div className="tbl"><table>
            <thead><tr><th>Subnet</th><th>Client</th><th>Service</th><th>VLAN</th><th>Description</th><th className="num">Used</th><th className="num">Taken</th><th className="num">Free</th><th className="ipam-meter">% taken</th></tr></thead>
            <tbody>{d.children.map(c => <tr key={c.id}><td className="mono nw"><Link to={`/ipam/subnets/${c.id}`}>{c.cidr}</Link></td><td className="nw">{c.client_name || <span className="dim">–</span>}</td><td className="nw">{c.service_name || <span className="dim">–</span>}</td><td>{c.vlan_number ?? <span className="dim">–</span>}</td><td className="ipam-desc">{c.description || <span className="dim">–</span>}</td><td className="num">{count(c.used)}</td><td className="num">{bigCount(c.taken)}</td><td className="num">{bigCount(c.free_count)}</td><td className="ipam-meter"><Meter percent={c.percent} /></td></tr>)}</tbody>
          </table></div>
        </section>
      )}
      {tab === 'addresses' && (
      <section className="card ipam-section">
        <div className="ipam-map-head">
          <h2 className="panel-title">Addresses</h2>
          <div className="ipam-buttons">
                        {canWrite && addresses.length > 0 && <button type="button" className="btn small" onClick={() => setSelected(selected.size === addresses.length ? new Set() : new Set(addresses.map(a => a.id)))}>{selected.size === addresses.length ? 'Select none' : 'Select all'}</button>}
            {canWrite && d.addresses.length > 0 && <button type="button" className="btn small" disabled={lookupAll.isPending} onClick={() => lookupAll.mutate()}><SearchCheck size={13} aria-hidden="true" /> {lookupAll.isPending ? 'Looking up…' : 'nslookup all'}</button>}
            {canWrite && <button type="button" className="btn small" onClick={() => setPicking({ start: d.next_free })}><Plus size={13} aria-hidden="true" /> Record address</button>}
          </div>
        </div>
        {lookupAll.isError && <div className="notice" role="alert">{errorText(lookupAll.error)}</div>}
        {lookupAll.data && <p className="problem-result" role="status">Looked up {count(lookupAll.data.checked)} of {count(d.addresses.length)} addresses.{lookupAll.data.checked < d.addresses.length ? ' The DNS server didn\'t answer for the rest, so what was saved for them is unchanged.' : ''}</p>}
        {canWrite && selected.size > 0 && <BulkBar selected={[...selected]} onDone={() => setSelected(new Set())} />}
        {d.truncated && <p className="dim">Showing the first 5,000 addresses. Export to see them all.</p>}
        {d.addresses.length === 0 ? <p className="dim">No addresses recorded directly in this subnet.</p> : <AddressRows addresses={addresses} canWrite={canWrite} selected={canWrite ? selected : undefined} onToggle={toggle} onEdit={a => setPicking({ address: a })} />}
      </section>
      )}
      {tab === 'free' && (
        <section className="card ipam-section">
          <h2 className="panel-title">Free address ranges</h2>
          {d.free.length === 0 ? <p className="dim">This subnet is full.</p> : (
            <div className="tbl ipam-scroll"><table>
              <thead><tr><th>From</th><th>To</th><th className="num">Addresses</th></tr></thead>
              <tbody>{d.free.map(f => <tr key={f.first}><td className="mono nw">{canWrite ? <button type="button" className="ipam-link" onClick={() => setPicking({ start: f.first })}>{f.first}</button> : f.first}</td><td className="mono nw">{f.last}</td><td className="num">{bigCount(f.count)}</td></tr>)}</tbody>
            </table></div>
          )}
        </section>
      )}
      {tab === 'history' && (
        <section className="card ipam-section">
          <h2 className="panel-title">History</h2>
          {(changes.data ?? []).length === 0 ? <p className="dim">No changes by people yet.</p> : (
            <ul className="events ipam-scroll">
              {(changes.data ?? []).map((c, i) => <li key={`${c.at}-${i}`}><span className="dim">{c.actor}</span><span>{CHANGE_LABELS[c.action] ?? c.action} <span className="mono">{c.target}</span></span><time dateTime={c.at} title={new Date(c.at).toLocaleString()}>{ago(c.at)}</time></li>)}
            </ul>
          )}
        </section>
      )}
      <Confirm open={confirming} title={`Delete ${d.cidr}?`} body={d.parent_id ? `Its ${count(d.addresses.length)} recorded addresses move to the subnet around it.` : `This also deletes its ${count(d.addresses.length)} recorded addresses, including any notes on them. Subnets inside it stay.`} confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}

// What's attached to a client, service, VLAN or VRF.
function LinkedLists({ kind, id, canWrite }: { kind: string; id: string; canWrite: boolean }) {
  const linked = useQuery({ queryKey: ['ipam', 'linked', kind, id], queryFn: () => api.get<IpamLinked>(`/ipam/linked/${kind}/${id}`) })
  if (linked.isPending) return <p role="status" className="loading">Loading…</p>
  if (linked.isError) return <div className="notice" role="alert">{linked.error.message}</div>
  const { subnets, addresses, vlans, ports } = linked.data
  const empty = subnets.length + addresses.length + vlans.length + ports.length === 0
  return (
    <>
      {empty && <div className="card empty"><h2>Nothing linked yet</h2><p>Link subnets, IPs{kind === 'client' || kind === 'service' ? ' and VLANs' : ''} to this when you add or edit them.</p></div>}
      {subnets.length > 0 && (
        <section className="card ipam-section">
          <h2 className="panel-title">Subnets ({count(subnets.length)})</h2>
          <div className="tbl"><table>
            <thead><tr><th>Subnet</th><th>Client</th><th>Service</th><th>VLAN</th><th>VRF</th><th>Description</th><th className="num">Used</th><th className="num">Taken</th><th className="num">Free</th><th className="ipam-meter">% taken</th></tr></thead>
            <tbody>{subnets.map(s => <tr key={s.id}><td className="mono nw"><Link to={`/ipam/subnets/${s.id}`}>{s.cidr}</Link></td><td className="nw">{s.client_id ? <Link to={`/ipam/clients/${s.client_id}`}>{s.client_name}</Link> : <span className="dim">–</span>}</td><td className="nw">{s.service_id ? <Link to={`/ipam/services/${s.service_id}`}>{s.service_name}</Link> : <span className="dim">–</span>}</td><td>{s.vlan_id && s.vlan_number != null ? <Link to={`/ipam/vlans/${s.vlan_id}`}>{s.vlan_number}</Link> : <span className="dim">–</span>}</td><td className="nw">{s.vrf_id ? <Link to={`/ipam/vrfs/${s.vrf_id}`}>{s.vrf_name}</Link> : <span className="dim">–</span>}</td><td className="ipam-desc">{s.description || <span className="dim">–</span>}</td><td className="num">{count(s.used)}</td><td className="num">{bigCount(s.taken)}</td><td className="num">{bigCount(s.free_count)}</td><td className="ipam-meter"><Meter percent={s.percent} /></td></tr>)}</tbody>
          </table></div>
        </section>
      )}
      {vlans.length > 0 && (
        <section className="card ipam-section">
          <h2 className="panel-title">VLANs ({count(vlans.length)})</h2>
          <div className="tbl"><table>
            <thead><tr><th className="num">VLAN</th><th>Name</th><th>Description</th><th className="num">Devices</th></tr></thead>
            <tbody>{vlans.map(v => <tr key={v.id}><td className="num mono"><Link to={`/ipam/vlans/${v.id}`}>{v.number}</Link></td><td>{v.name || <span className="dim">–</span>}</td><td>{v.description || <span className="dim">–</span>}</td><td className="num">{count(v.devices)}</td></tr>)}</tbody>
          </table></div>
        </section>
      )}
      {ports.length > 0 && (
        <section className="card ipam-section">
          <h2 className="panel-title">Monitored ports mentioning this client ({count(ports.length)})</h2>
          <div className="tbl"><table>
            <thead><tr><th>Device</th><th>Port</th><th>Description</th><th>Status</th><th className="num">In</th><th className="num">Out</th></tr></thead>
            <tbody>{ports.map(p => <tr key={p.id}><td className="nw"><Link to={`/devices/${p.device_id}`}>{p.device_name}</Link></td><td className="mono nw"><Link to={`/devices/${p.device_id}/ports/${p.id}`}>{p.name}</Link></td><td className="ipam-desc" title={p.alias}>{p.alias}</td><td className="nw"><PortStatus port={p as unknown as Port} /></td><td className="num nw">{bits(p.in_bps)}</td><td className="num nw">{bits(p.out_bps)}</td></tr>)}</tbody>
          </table></div>
        </section>
      )}
      {addresses.length > 0 && (
        <section className="card ipam-section">
          <h2 className="panel-title">IP addresses ({count(addresses.length)})</h2>
          <AddressRows addresses={addresses} canWrite={canWrite} showSubnet />
        </section>
      )}
    </>
  )
}

function ClientForm({ client, onClose }: { client?: IpamClient; onClose: (id?: string) => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const [name, setName] = useState(client?.name ?? '')
  const [contact, setContact] = useState(client?.contact ?? '')
  const [email, setEmail] = useState(client?.email ?? '')
  const [phone, setPhone] = useState(client?.phone ?? '')
  const [notes, setNotes] = useState(client?.notes ?? '')
  const [custom, setCustom] = useState<Record<string, string>>(client?.custom ?? {})
  const save = useMutation({
    mutationFn: async () => {
      const body = { name, contact, email, phone, notes, custom }
      if (client) { await api.put(`/ipam/clients/${client.id}`, body); return client.id }
      return (await api.post<{ id: string }>('/ipam/clients', body)).id
    },
    onSuccess: id => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose(id) },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{client ? `Edit ${client.name}` : 'Add a client'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <Field label="Name"><input className="input" required autoFocus value={name} onChange={e => setName(e.target.value)} /></Field>
        <Field label="Contact person"><input className="input" value={contact} onChange={e => setContact(e.target.value)} /></Field>
        <Field label="Email"><input className="input" type="email" value={email} onChange={e => setEmail(e.target.value)} /></Field>
        <Field label="Phone"><input className="input" value={phone} onChange={e => setPhone(e.target.value)} /></Field>
        <Field label="Notes"><input className="input" value={notes} onChange={e => setNotes(e.target.value)} /></Field>
        <CustomInputs appliesTo="client" fields={lists.fields} values={custom} onChange={setCustom} />
      </div>
      <div className="ipam-buttons"><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={() => onClose()}>Cancel</button></div>
    </form>
  )
}

export function IpamClients({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Clients')
  const navigate = useNavigate()
  const { clients } = useLists()
  const [adding, setAdding] = useState(false)
  return (
    <>
      <div className="head">
        <h1>Clients<span className="sub">Who each subnet, IP and VLAN is for. Those named in port descriptions like “Cust: Name” are added for you.</span></h1>
        {canWrite && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add client</button></div>}
      </div>
      {adding && <ClientForm onClose={id => { setAdding(false); if (id) navigate(`/ipam/clients/${id}`) }} />}
      <section className="card">
        <DataTable id="ipam-clients" exportName="clients" rows={clients} rowKey={c => c.id} rowClass={() => 'row-link'} defaultSort="name" empty="No clients yet. They appear here as you add them, or from port descriptions like “Cust: Name”." columns={[
          { key: 'name', label: 'Name', fixed: true, nowrap: true, value: c => c.name, render: c => <Link to={`/ipam/clients/${c.id}`}>{c.name}</Link> },
          { key: 'contact', label: 'Contact', value: c => c.contact },
          { key: 'email', label: 'Email', value: c => c.email },
          { key: 'phone', label: 'Phone', nowrap: true, value: c => c.phone },
          { key: 'subnets', label: 'Subnets', num: true, value: c => c.subnets, render: c => count(c.subnets) },
          { key: 'addresses', label: 'IPs', num: true, value: c => c.addresses, render: c => count(c.addresses) },
          { key: 'vlans', label: 'VLANs', num: true, value: c => c.vlans, render: c => count(c.vlans) },
        ]} />
      </section>
    </>
  )
}

export function IpamClientPage({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const lists = useLists()
  const client = lists.clients.find(c => c.id === id)
  usePageTitle(client?.name ?? 'Client')
  const [editing, setEditing] = useState(false)
  const [giving, setGiving] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const remove = useMutation({ mutationFn: () => api.delete(`/ipam/clients/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); navigate('/ipam/clients') } })
  return (
    <>
      <div className="head">
        <h1><span className="ipam-crumb"><Link to="/ipam/clients">Clients</Link><ChevronRight size={16} aria-hidden="true" /></span>{client?.name ?? '…'}
          <span className="sub">{[client?.contact, client?.email, client?.phone, client?.notes].filter(Boolean).join(' · ') || 'No contact details yet'}</span>
        </h1>
        {canWrite && client && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => setGiving(true)}><Plus size={14} aria-hidden="true" /> Give an IP</button><button type="button" className="btn" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button><button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button></div>}
      </div>
      {client && <CustomValues appliesTo="client" fields={lists.fields} values={client.custom} />}
      <ClientSummary id={id} />
      {giving && client && <GiveAddress clientId={id} clientName={client.name} onClose={() => setGiving(false)} />}
      {editing && client && <ClientForm client={client} onClose={() => setEditing(false)} />}
      <LinkedLists kind="client" id={id} canWrite={canWrite} />
      <Confirm open={confirming} title={`Delete ${client?.name}?`} body="Their subnets, IPs and VLANs stay, but are no longer linked to anyone. If a port description still names them, they'll come back." confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}

function ServiceForm({ service, onClose }: { service?: IpamService; onClose: () => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const [name, setName] = useState(service?.name ?? '')
  const [description, setDescription] = useState(service?.description ?? '')
  const [custom, setCustom] = useState<Record<string, string>>(service?.custom ?? {})
  const save = useMutation({
    mutationFn: () => (service ? api.put(`/ipam/services/${service.id}`, { name, description, custom }) : api.post('/ipam/services', { name, description, custom })),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{service ? `Edit ${service.name}` : 'Add a service'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <Field label="Name" hint="For example Internet 1G, MPLS, or Colocation"><input className="input" required autoFocus value={name} onChange={e => setName(e.target.value)} /></Field>
        <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
        <CustomInputs appliesTo="service" fields={lists.fields} values={custom} onChange={setCustom} />
      </div>
      <div className="ipam-buttons"><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={onClose}>Cancel</button></div>
    </form>
  )
}

export function IpamServices({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Services')
  const { services } = useLists()
  const [adding, setAdding] = useState(false)
  return (
    <>
      <div className="head">
        <h1>Services<span className="sub">What you deliver over each subnet, IP and VLAN</span></h1>
        {canWrite && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add service</button></div>}
      </div>
      {adding && <ServiceForm onClose={() => setAdding(false)} />}
      <section className="card">
        <DataTable id="ipam-services" exportName="services" rows={services} rowKey={c => c.id} rowClass={() => 'row-link'} defaultSort="name" empty="No services yet. Add ones like Internet, MPLS or Colocation to link them to subnets and IPs." columns={[
          { key: 'name', label: 'Name', fixed: true, nowrap: true, value: c => c.name, render: c => <Link to={`/ipam/services/${c.id}`}>{c.name}</Link> },
          { key: 'description', label: 'Description', value: c => c.description },
          { key: 'subnets', label: 'Subnets', num: true, value: c => c.subnets, render: c => count(c.subnets) },
          { key: 'addresses', label: 'IPs', num: true, value: c => c.addresses, render: c => count(c.addresses) },
          { key: 'vlans', label: 'VLANs', num: true, value: c => c.vlans, render: c => count(c.vlans) },
        ]} />
      </section>
    </>
  )
}

export function IpamServicePage({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const lists = useLists()
  const service = lists.services.find(c => c.id === id)
  usePageTitle(service?.name ?? 'Service')
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const remove = useMutation({ mutationFn: () => api.delete(`/ipam/services/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); navigate('/ipam/services') } })
  return (
    <>
      <div className="head">
        <h1><span className="ipam-crumb"><Link to="/ipam/services">Services</Link><ChevronRight size={16} aria-hidden="true" /></span>{service?.name ?? '…'}<span className="sub">{service?.description}</span></h1>
        {canWrite && service && <div className="ipam-buttons"><button type="button" className="btn" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button><button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button></div>}
      </div>
      {service && <CustomValues appliesTo="service" fields={lists.fields} values={service.custom} />}
      {editing && service && <ServiceForm service={service} onClose={() => setEditing(false)} />}
      <LinkedLists kind="service" id={id} canWrite={canWrite} />
      <Confirm open={confirming} title={`Delete ${service?.name}?`} body="What's linked to it stays, but is no longer linked to this service." confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}

function VlanForm({ vlan, onClose }: { vlan?: IpamVLAN; onClose: () => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const [number, setNumber] = useState(vlan ? String(vlan.number) : '')
  const [name, setName] = useState(vlan?.name ?? '')
  const [description, setDescription] = useState(vlan?.description ?? '')
  const [client, setClient] = useState(vlan?.client_id ?? '')
  const [newClient, setNewClient] = useState('')
  const [service, setService] = useState(vlan?.service_id ?? '')
  const [newService, setNewService] = useState('')
  const [custom, setCustom] = useState<Record<string, string>>(vlan?.custom ?? {})
  const save = useMutation({
    mutationFn: async () => {
      const body = { number: Number(number), name, description, custom, client_id: await resolveNew(client, newClient, '/ipam/clients'), service_id: await resolveNew(service, newService, '/ipam/services') }
      return vlan ? api.put(`/ipam/vlans/${vlan.id}`, body) : api.post('/ipam/vlans', body)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{vlan ? `Edit VLAN ${vlan.number}` : 'Add a VLAN'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <Field label="VLAN number"><input className="input" type="number" min={1} max={4094} required autoFocus={!vlan} value={number} onChange={e => setNumber(e.target.value)} /></Field>
        <Field label="Name"><input className="input" value={name} onChange={e => setName(e.target.value)} /></Field>
        <Picker label="Client" none="None" value={client} onChange={setClient} options={lists.clients.map(asClientOption)} newName={newClient} onNewName={setNewClient} />
        <Picker label="Service" none="None" value={service} onChange={setService} options={lists.services.map(asServiceOption)} newName={newService} onNewName={setNewService} />
        <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
        <CustomInputs appliesTo="vlan" fields={lists.fields} values={custom} onChange={setCustom} />
      </div>
      <div className="ipam-buttons"><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={onClose}>Cancel</button></div>
    </form>
  )
}

export function IpamVlans({ canWrite }: { canWrite: boolean }) {
  usePageTitle('VLANs')
  const { vlans } = useLists()
  const [adding, setAdding] = useState(false)
  return (
    <>
      <div className="head">
        <h1>VLANs<span className="sub">Found on your devices, and any you add. Open one to see its subnets and IPs.</span></h1>
        {canWrite && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add VLAN</button></div>}
      </div>
      {adding && <VlanForm onClose={() => setAdding(false)} />}
      <section className="card">
        <DataTable id="ipam-vlans" exportName="vlans" rows={vlans} rowKey={v => v.id} rowClass={() => 'row-link'} defaultSort="number" empty="No VLANs yet." columns={[
          { key: 'number', label: 'VLAN', fixed: true, num: true, className: 'mono', value: v => v.number, render: v => <Link to={`/ipam/vlans/${v.id}`}>{v.number}</Link> },
          { key: 'name', label: 'Name', value: v => v.name },
          { key: 'client', label: 'Client', nowrap: true, value: v => v.client_name },
          { key: 'service', label: 'Service', nowrap: true, value: v => v.service_name },
          { key: 'description', label: 'Description', className: 'ipam-desc', value: v => v.description },
          { key: 'subnets', label: 'Subnets', num: true, value: v => v.subnets, render: v => count(v.subnets) },
          { key: 'devices', label: 'Devices', num: true, value: v => v.devices, render: v => count(v.devices) },
          { key: 'source', label: 'Source', nowrap: true, value: v => (v.source === 'discovered' ? 'Found on a device' : 'Added by hand'), render: v => <span className="dim">{v.source === 'discovered' ? 'Found on a device' : 'Added by hand'}</span> },
        ]} />
      </section>
    </>
  )
}

export function IpamVlanPage({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const lists = useLists()
  const vlan = lists.vlans.find(v => v.id === id)
  usePageTitle(vlan ? `VLAN ${vlan.number}` : 'VLAN')
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const remove = useMutation({ mutationFn: () => api.delete(`/ipam/vlans/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); navigate('/ipam/vlans') } })
  return (
    <>
      <div className="head">
        <h1><span className="ipam-crumb"><Link to="/ipam/vlans">VLANs</Link><ChevronRight size={16} aria-hidden="true" /></span>VLAN {vlan?.number ?? '…'}
          <span className="sub">{[vlan?.name, vlan?.description, vlan ? `Seen on ${count(vlan.devices)} ${vlan.devices === 1 ? 'device' : 'devices'}` : ''].filter(Boolean).join(' · ')}</span>
        </h1>
        {canWrite && vlan && <div className="ipam-buttons"><button type="button" className="btn" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button><button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button></div>}
      </div>
      {vlan && <LinkChips clientId={vlan.client_id} clientName={vlan.client_name} serviceId={vlan.service_id} serviceName={vlan.service_name} />}
      {vlan && <CustomValues appliesTo="vlan" fields={lists.fields} values={vlan.custom} />}
      {editing && vlan && <VlanForm vlan={vlan} onClose={() => setEditing(false)} />}
      <LinkedLists kind="vlan" id={id} canWrite={canWrite} />
      <Confirm open={confirming} title={`Delete VLAN ${vlan?.number}?`} body="Its subnets and IPs stay, unlinked. If a device still reports it, it will come back." confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}

function VrfForm({ vrf, onClose }: { vrf?: IpamVRF; onClose: () => void }) {
  const queryClient = useQueryClient()
  const lists = useLists()
  const [name, setName] = useState(vrf?.name ?? '')
  const [rd, setRd] = useState(vrf?.rd ?? '')
  const [description, setDescription] = useState(vrf?.description ?? '')
  const [client, setClient] = useState(vrf?.client_id ?? '')
  const [newClient, setNewClient] = useState('')
  const [custom, setCustom] = useState<Record<string, string>>(vrf?.custom ?? {})
  const save = useMutation({
    mutationFn: async () => {
      const body = { name, rd, description, custom, client_id: await resolveNew(client, newClient, '/ipam/clients') }
      return vrf ? api.put(`/ipam/vrfs/${vrf.id}`, body) : api.post('/ipam/vrfs', body)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{vrf ? `Edit ${vrf.name}` : 'Add a VRF'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <Field label="Name"><input className="input" required autoFocus={!vrf} value={name} onChange={e => setName(e.target.value)} /></Field>
        <Field label="Route distinguisher"><input className="input mono" placeholder="65000:1" value={rd} onChange={e => setRd(e.target.value)} /></Field>
        <Picker label="Client" none="None" value={client} onChange={setClient} options={lists.clients.map(asClientOption)} newName={newClient} onNewName={setNewClient} />
        <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
        <CustomInputs appliesTo="vrf" fields={lists.fields} values={custom} onChange={setCustom} />
      </div>
      <div className="ipam-buttons"><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={onClose}>Cancel</button></div>
    </form>
  )
}

export function IpamVrfs({ canWrite }: { canWrite: boolean }) {
  usePageTitle('VRFs')
  const { vrfs } = useLists()
  const [adding, setAdding] = useState(false)
  return (
    <>
      <div className="head">
        <h1>VRFs<span className="sub">Separate routing tables, in which the same addresses can be used again</span></h1>
        {canWrite && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add VRF</button></div>}
      </div>
      {adding && <VrfForm onClose={() => setAdding(false)} />}
      <section className="card">
        <DataTable id="ipam-vrfs" exportName="vrfs" rows={vrfs} rowKey={v => v.id} rowClass={() => 'row-link'} defaultSort="name" empty="No VRFs yet." columns={[
          { key: 'name', label: 'Name', fixed: true, nowrap: true, value: v => v.name, render: v => <Link to={`/ipam/vrfs/${v.id}`}>{v.name}</Link> },
          { key: 'rd', label: 'Route distinguisher', className: 'mono', value: v => v.rd },
          { key: 'client', label: 'Client', nowrap: true, value: v => v.client_name },
          { key: 'description', label: 'Description', value: v => v.description },
          { key: 'subnets', label: 'Subnets', num: true, value: v => v.subnets, render: v => count(v.subnets) },
          { key: 'source', label: 'Source', nowrap: true, value: v => (v.source === 'discovered' ? 'Found on a device' : 'Added by hand'), render: v => <span className="dim">{v.source === 'discovered' ? 'Found on a device' : 'Added by hand'}</span> },
        ]} />
      </section>
    </>
  )
}

export function IpamVrfPage({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const lists = useLists()
  const vrf = lists.vrfs.find(v => v.id === id)
  usePageTitle(vrf?.name ?? 'VRF')
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const remove = useMutation({ mutationFn: () => api.delete(`/ipam/vrfs/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); navigate('/ipam/vrfs') } })
  return (
    <>
      <div className="head">
        <h1><span className="ipam-crumb"><Link to="/ipam/vrfs">VRFs</Link><ChevronRight size={16} aria-hidden="true" /></span>{vrf?.name ?? '…'}<span className="sub">{[vrf?.rd && `RD ${vrf.rd}`, vrf?.description].filter(Boolean).join(' · ')}</span></h1>
        {canWrite && vrf && <div className="ipam-buttons"><button type="button" className="btn" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button><button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button></div>}
      </div>
      {vrf && <LinkChips clientId={vrf.client_id} clientName={vrf.client_name} />}
      {vrf && <CustomValues appliesTo="vrf" fields={lists.fields} values={vrf.custom} />}
      {editing && vrf && <VrfForm vrf={vrf} onClose={() => setEditing(false)} />}
      {remove.isError && <div className="notice" role="alert">{errorText(remove.error)}</div>}
      <LinkedLists kind="vrf" id={id} canWrite={canWrite} />
      <Confirm open={confirming} title={`Delete ${vrf?.name}?`} body="Its subnets move to the main routing table. If one already exists there with the same range, this will be refused." confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}

function FieldForm({ field, onClose }: { field?: IpamField; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(field?.name ?? '')
  const [appliesTo, setAppliesTo] = useState(field?.applies_to ?? 'subnet')
  const [kind, setKind] = useState(field?.kind ?? 'text')
  const [choices, setChoices] = useState((field?.choices ?? []).join(', '))
  const [required, setRequired] = useState(field?.required ?? false)
  const save = useMutation({
    mutationFn: () => {
      const body = { name, applies_to: appliesTo, kind, required, choices: choices.split(',').map(c => c.trim()).filter(Boolean), position: field?.position ?? 0 }
      return field ? api.put(`/ipam/fields/${field.id}`, body) : api.post('/ipam/fields', body)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{field ? `Edit ${field.name}` : 'Add a field'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <Field label="Name" hint="For example Circuit ID, Contract end or Router"><input className="input" required autoFocus value={name} onChange={e => setName(e.target.value)} /></Field>
        <Field label="Add it to"><select className="input" value={appliesTo} onChange={e => setAppliesTo(e.target.value)}>{FIELD_TARGETS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}</select></Field>
        <Field label="Kind"><select className="input" value={kind} onChange={e => setKind(e.target.value)}>{FIELD_KINDS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}</select></Field>
        {kind === 'choice' && <Field label="Choices" hint="Separated by commas"><input className="input" required value={choices} onChange={e => setChoices(e.target.value)} /></Field>}
      </div>
      <label className="ipam-check"><input type="checkbox" checked={required} onChange={e => setRequired(e.target.checked)} /> Required</label>
      <div className="ipam-buttons"><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={onClose}>Cancel</button></div>
    </form>
  )
}

export function IpamFields({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Custom fields')
  const queryClient = useQueryClient()
  const { fields } = useLists()
  const [editing, setEditing] = useState<IpamField | 'new' | null>(null)
  const remove = useMutation({ mutationFn: (id: string) => api.delete(`/ipam/fields/${id}`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }) })
  return (
    <>
      <div className="head">
        <h1>Custom fields<span className="sub">Add your own information to subnets, IPs, VLANs, VRFs, clients and services</span></h1>
        {canWrite && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => setEditing('new')}><Plus size={15} aria-hidden="true" /> Add field</button></div>}
      </div>
      {editing && <FieldForm key={editing === 'new' ? 'new' : editing.id} field={editing === 'new' ? undefined : editing} onClose={() => setEditing(null)} />}
      {remove.isError && <div className="notice" role="alert">{errorText(remove.error)}</div>}
      <section className="card">
        {fields.length === 0 ? <p className="dim">No custom fields yet. Add one, such as Circuit ID on subnets, and it appears on every form and page for them.</p> : (
          <div className="tbl"><table>
            <thead><tr><th>Name</th><th>Added to</th><th>Kind</th><th>Choices</th><th>Required</th>{canWrite && <th />}</tr></thead>
            <tbody>{fields.map(f => <tr key={f.id}><td>{f.name}</td><td>{FIELD_TARGETS.find(([key]) => key === f.applies_to)?.[1]}</td><td>{FIELD_KINDS.find(([key]) => key === f.kind)?.[1]}</td><td className="dim">{f.choices.join(', ') || '–'}</td><td>{f.required ? 'Yes' : 'No'}</td>{canWrite && <td className="nw"><button type="button" className="btn small" aria-label={`Edit ${f.name}`} onClick={() => setEditing(f)}><Pencil size={13} aria-hidden="true" /></button> <button type="button" className="btn small" aria-label={`Delete ${f.name}`} onClick={() => remove.mutate(f.id)}><Trash2 size={13} aria-hidden="true" /></button></td>}</tr>)}</tbody>
          </table></div>
        )}
      </section>
    </>
  )
}

export function IpamCalculator() {
  usePageTitle('Subnet calculator')
  const [input, setInput] = useState('192.0.2.10/24')
  const result = calculate(input)
  const [splitTo, setSplitTo] = useState('')
  const parts = result && splitTo ? split(input, Number(splitTo)) : null
  const big = (n: bigint) => (n < 1_000_000_000_000n ? count(Number(n)) : n.toString())
  const rows: [string, string | null][] = result ? [
    ['Network', `${result.network}/${result.prefix}`], ['First host', result.firstHost], ['Last host', result.lastHost], ['Broadcast', result.broadcast],
    ['Netmask', result.netmask], ['Wildcard mask', result.wildcard], ['Total addresses', big(result.total)], ['Usable addresses', big(result.usable)], ['Type', result.kind],
  ] : []
  return (
    <>
      <div className="head"><h1>Subnet calculator<span className="sub">IPv4 and IPv6. Nothing you type here is saved.</span></h1></div>
      <section className="card ipam-form">
        <Field label="Address and prefix"><input className="input mono ipam-calc" value={input} onChange={e => setInput(e.target.value)} placeholder="192.0.2.10/24" /></Field>
        {input.trim() && !result && <p className="dim" role="status">Enter an address like 192.0.2.10/24 or 2001:db8::1/64.</p>}
        {result && <dl className="ipam-calc-result">{rows.filter(([, value]) => value).map(([label, value]) => <div key={label}><dt>{label}</dt><dd className="mono">{value}</dd></div>)}</dl>}
      </section>
      {result && (
        <section className="card ipam-section">
          <h2 className="panel-title">Split into smaller subnets</h2>
          <Field label="New prefix length"><input className="input ipam-calc-small" type="number" min={result.prefix + 1} max={result.family === 4 ? 32 : 128} value={splitTo} onChange={e => setSplitTo(e.target.value)} placeholder={String(result.prefix + 1)} /></Field>
          {parts && (
            <>
              <p className="dim">{big(parts.total)} subnets{parts.total > BigInt(parts.subnets.length) ? `, showing the first ${parts.subnets.length}` : ''}</p>
              <ul className="ipam-split mono">{parts.subnets.map(s => <li key={s}>{s}</li>)}</ul>
            </>
          )}
        </section>
      )}
    </>
  )
}

export function IpamDns({ canWrite }: { canWrite: boolean }) {
  usePageTitle('DNS lookup')
  const [params, setParams] = useSearchParams()
  const [query, setQuery] = useState(params.get('q') ?? '')
  const [server, setServer] = useState(() => {
    try { return window.localStorage.getItem('nocone-dns-server') ?? '' } catch { return '' }
  })
  const lookup = useLookup()
  const run = () => {
    const q = query.trim()
    if (!q) return
    setParams({ q }, { replace: true })
    const chosen = canWrite ? server.trim() : ''
    try { window.localStorage.setItem('nocone-dns-server', chosen) } catch { /* It's only a convenience. */ }
    lookup.mutate({ query: q, server: chosen })
  }
  return (
    <>
      <div className="head"><h1>DNS lookup<span className="sub">nslookup for any IP address or name</span></h1></div>
      <form className="card ipam-form ipam-inline" onSubmit={e => { e.preventDefault(); run() }}>
        <Field label="IP address or name"><input className="input mono ipam-calc" required autoFocus value={query} onChange={e => setQuery(e.target.value)} placeholder="192.0.2.1 or example.com" /></Field>
        {canWrite && <Field label="DNS server (optional)"><input className="input mono" value={server} onChange={e => setServer(e.target.value)} placeholder="This server's DNS" /></Field>}
        <button className="btn primary" disabled={lookup.isPending}><SearchCheck size={15} aria-hidden="true" /> {lookup.isPending ? 'Looking up…' : 'Look up'}</button>
      </form>
      {lookup.isError && <div className="notice" role="alert">{errorText(lookup.error)}</div>}
      {lookup.data && <section className="card"><LookupResult result={lookup.data} /></section>}
    </>
  )
}

export function IpamImport() {
  usePageTitle('Import addresses')
  const queryClient = useQueryClient()
  const [text, setText] = useState('')
  const run = useMutation({
    mutationFn: () => api.post<IpamImportResult>('/ipam/import', { csv: text }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }),
  })
  const readFile = async (file?: File) => { if (file) setText(await file.text()) }
  return (
    <>
      <div className="head"><h1>Import<span className="sub">From a CSV file, such as one saved from a spreadsheet</span></h1></div>
      <section className="card ipam-form">
        <p>The first row names the columns. Only <code>cidr</code> or <code>address</code> is required, and columns can be in any order. New clients, services, VLANs and VRFs are added as needed, and a column named like a custom field fills that field.</p>
        <div className="ipam-examples">
          <div><strong>Subnets</strong><pre className="mono">cidr,client,service,section,description,vlan,vrf,location{'\n'}10.20.0.0/24,Acme,Internet 1G,Customers,Office,120,,Tirana</pre></div>
          <div><strong>Addresses</strong><p className="dim">Add their subnets first.</p><pre className="mono">address,client,service,hostname,owner,description,mac,state{'\n'}10.20.0.5,Acme,,printer,Anna,,aa:bb:cc:dd:ee:ff,reserved</pre></div>
        </div>
        <Field label="Choose a file"><input className="input" type="file" accept=".csv,text/csv" onChange={e => readFile(e.target.files?.[0])} /></Field>
        <Field label="Or paste it here"><textarea className="input mono" rows={8} value={text} onChange={e => setText(e.target.value)} /></Field>
        <div className="ipam-buttons"><button type="button" className="btn primary" disabled={!text.trim() || run.isPending} onClick={() => run.mutate()}>{run.isPending ? 'Importing…' : 'Import'}</button></div>
        {run.isError && <div className="notice" role="alert">{errorText(run.error)}</div>}
        {run.data && (
          <div role="status">
            <p><strong>{count(run.data.added)} added</strong>{run.data.skipped > 0 && `, ${count(run.data.skipped)} skipped`}.</p>
            {run.data.errors.length > 0 && <ul className="problem-evidence">{run.data.errors.map(e => <li key={e}>{e}</li>)}</ul>}
          </div>
        )}
      </section>
    </>
  )
}

interface IpamCheckResult {
  quiet_days: number
  conflicts: { address: string; seen: string[]; address_id: string | null; subnet_id: string | null; client_name: string }[]
  quiet: { id: string; address: string; subnet_id: string; subnet_cidr: string; state: string; source: string; hostname: string; description: string; client_name: string; last_seen: string | null; created_at: string }[]
  full: { id: string; cidr: string; description: string; client_name: string; used: number; capacity: number; percent: number; warn: number }[]
}

// What in the plan needs a person, in one place: each list says why, and what to do about it.
export function IpamCheck({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Address check')
  const queryClient = useQueryClient()
  const [days, setDays] = useState('30')
  const [chosen, setChosen] = useState<Set<string>>(new Set())
  const [releasing, setReleasing] = useState(false)
  const check = useQuery({ queryKey: ['ipam', 'check', days], queryFn: () => api.get<IpamCheckResult>(`/ipam/check?days=${days}`) })
  const release = useMutation({
    mutationFn: () => api.post<{ changed: number }>('/ipam/addresses/bulk', { ids: [...chosen], delete: true }),
    onSuccess: () => { setChosen(new Set()); setReleasing(false); queryClient.invalidateQueries({ queryKey: ['ipam'] }) },
    onError: () => setReleasing(false),
  })
  const data = check.data
  const quiet = data?.quiet ?? []
  const toggle = (id: string) => setChosen(prev => { const next = new Set(prev); if (next.has(id)) next.delete(id); else next.add(id); return next })
  const total = data ? data.conflicts.length + data.quiet.length + data.full.length : 0
  return (
    <>
      <div className="head">
        <h1>Address check<span className="sub">What in the address plan needs a person: one address on two pieces of hardware, addresses nothing has seen for a while, and subnets running out.</span></h1>
        <label className="ipam-check-days">Not seen for
          <select className="btn" value={days} onChange={e => { setDays(e.target.value); setChosen(new Set()) }}>
            {[7, 30, 90, 180, 365].map(d => <option key={d} value={d}>{d} days</option>)}
          </select>
        </label>
      </div>
      {check.isPending && <p role="status" className="loading">Checking the plan…</p>}
      {check.isError && <div className="notice" role="alert">{check.error.message}</div>}
      {release.isError && <div className="notice" role="alert">{errorText(release.error)}</div>}
      {data && total === 0 && <div className="card empty"><h2>Nothing needs looking at</h2><p>No address is on two pieces of hardware, every recorded address has been seen in the last {days} days, and no subnet has passed its warning level.</p></div>}
      {data && (
        <div className="ipam-check-tiles">
          <Tile className="" label="On two pieces of hardware" value={count(data.conflicts.length)} detail="Possible conflicts" />
          <Tile className="" label={`Not seen for ${days} days`} value={count(quiet.length)} detail="Could be released" />
          <Tile className="" label="Running out of room" value={count(data.full.length)} detail="Past their warning level" />
        </div>
      )}
      {!!data?.conflicts.length && (
        <section className="card ipam-section">
          <h2 className="panel-title">One address, different hardware ({count(data.conflicts.length)})</h2>
          <p className="dim">Devices see these addresses on different MAC addresses right now. It's a conflict if they're one network, or the same address reused in separate networks, which is fine if they're in separate VRFs.</p>
          <div className="tbl"><table>
            <thead><tr><th>Address</th><th>Seen as</th><th>In the plan</th></tr></thead>
            <tbody>{data.conflicts.map(c => (
              <tr key={c.address}>
                <td className="mono nw">{c.address}</td>
                <td>{c.seen.map(s => <div key={s} className="mono">{s}</div>)}</td>
                <td className="nw">{c.subnet_id ? <Link to={`/ipam/subnets/${c.subnet_id}`}>Open its subnet</Link> : <span className="dim">Not recorded</span>}{c.client_name && <> · {c.client_name}</>}</td>
              </tr>
            ))}</tbody>
          </table></div>
        </section>
      )}
      {quiet.length > 0 && (
        <section className="card ipam-section">
          <div className="ipam-check-head">
            <h2 className="panel-title">Not seen for {days} days ({count(quiet.length)})</h2>
            {canWrite && <button type="button" className="btn small danger" disabled={chosen.size === 0 || release.isPending} onClick={() => setReleasing(true)}><Trash2 size={14} aria-hidden="true" /> Release {chosen.size ? count(chosen.size) : ''} chosen</button>}
          </div>
          <p className="dim">Recorded as in use, but no device has reported them in ARP or on an interface, and no scan has found them. Reserved addresses are held on purpose, so they're never listed.</p>
          <div className="tbl"><table>
            <thead><tr>{canWrite && <th><input type="checkbox" aria-label="Choose all" checked={chosen.size === quiet.length} onChange={e => setChosen(e.target.checked ? new Set(quiet.map(q => q.id)) : new Set())} /></th>}<th>Address</th><th>Subnet</th><th>Name</th><th>Client</th><th>From</th><th>Last seen</th></tr></thead>
            <tbody>{quiet.map(q => (
              <tr key={q.id}>
                {canWrite && <td><input type="checkbox" aria-label={`Choose ${q.address}`} checked={chosen.has(q.id)} onChange={() => toggle(q.id)} /></td>}
                <td className="mono nw">{q.address}</td>
                <td className="mono nw"><Link to={`/ipam/subnets/${q.subnet_id}`}>{q.subnet_cidr}</Link></td>
                <td>{q.hostname || q.description || <span className="dim">–</span>}</td>
                <td className="nw">{q.client_name || <span className="dim">–</span>}</td>
                <td className="nw">{q.source === 'manual' ? 'Added by hand' : q.source === 'scan' ? 'A scan' : 'Discovered'}</td>
                <td className="nw" title={new Date(q.last_seen ?? q.created_at).toLocaleString()}>{q.last_seen ? ago(q.last_seen) : <span className="dim">Never, added {ago(q.created_at)}</span>}</td>
              </tr>
            ))}</tbody>
          </table></div>
        </section>
      )}
      {!!data?.full.length && (
        <section className="card ipam-section">
          <h2 className="panel-title">Running out of room ({count(data.full.length)})</h2>
          <div className="tbl"><table>
            <thead><tr><th>Subnet</th><th>Description</th><th>Client</th><th className="num">Used</th><th className="num">Warning at</th><th className="ipam-meter">Taken</th></tr></thead>
            <tbody>{data.full.map(f => (
              <tr key={f.id}>
                <td className="mono nw"><Link to={`/ipam/subnets/${f.id}`}>{f.cidr}</Link></td>
                <td>{f.description || <span className="dim">–</span>}</td>
                <td className="nw">{f.client_name || <span className="dim">–</span>}</td>
                <td className="num nw">{count(f.used)} of {count(f.capacity)}</td>
                <td className="num">{f.warn}%</td>
                <td className="ipam-meter"><Meter percent={f.percent} /></td>
              </tr>
            ))}</tbody>
          </table></div>
        </section>
      )}
      <Confirm open={releasing} title={`Release ${count(chosen.size)} ${chosen.size === 1 ? 'address' : 'addresses'}?`} body="They're removed from the plan and become free. If a device reports one again, discovery records it again." confirm="Release" busy={release.isPending} onConfirm={() => release.mutate()} onCancel={() => setReleasing(false)} />
    </>
  )
}

// A client's links and traffic at a glance, from the monitored ports that name them.
function ClientSummary({ id }: { id: string }) {
  const linked = useQuery({ queryKey: ['ipam', 'linked', 'client', id], queryFn: () => api.get<IpamLinked>(`/ipam/linked/client/${id}`) })
  if (!linked.data) return null
  const { ports, subnets, addresses, vlans } = linked.data
  const watched = ports.filter(p => p.admin_up)
  const down = watched.filter(p => !p.oper_up).length
  const inBps = ports.reduce((sum, p) => sum + p.in_bps, 0)
  const outBps = ports.reduce((sum, p) => sum + p.out_bps, 0)
  return (
    <div className="ipam-client-tiles">
      <Tile className="" label="Links" value={watched.length ? `${count(watched.length - down)} of ${count(watched.length)} up` : '–'} detail={down ? `${count(down)} down now` : watched.length ? 'All up' : 'No port names them'} />
      <Tile className="" label="Traffic now" value={bits(inBps)} unit="in" detail={`${bits(outBps)} out`} />
      <Tile className="" label="Address space" value={`${count(subnets.length)} ${subnets.length === 1 ? 'subnet' : 'subnets'}`} detail={`${count(addresses.length)} IPs · ${count(vlans.length)} VLANs`} />
    </div>
  )
}

// Takes the next free address in a subnet and gives it to the client, in one step.
function GiveAddress({ clientId, clientName, onClose }: { clientId: string; clientName: string; onClose: () => void }) {
  const queryClient = useQueryClient()
  const subnets = useQuery({ queryKey: ['ipam', 'subnets'], queryFn: () => api.get<IpamSubnet[]>('/ipam/subnets') })
  const usable = (subnets.data ?? []).filter(s => s.free_count !== '0')
  const theirs = usable.filter(s => s.client_id === clientId)
  const others = usable.filter(s => s.client_id !== clientId)
  const [subnet, setSubnet] = useState('')
  const [hostname, setHostname] = useState('')
  const [description, setDescription] = useState('')
  const chosenSubnet = subnet || theirs[0]?.id || ''
  const give = useMutation({
    mutationFn: () => api.post<{ address: string }>(`/ipam/subnets/${chosenSubnet}/next`, { client_id: clientId, state: 'active', hostname, description }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }),
  })
  const label = (s: IpamSubnet) => `${s.cidr}${s.description ? ` – ${s.description}` : ''} (${bigCount(s.free_count)} free)`
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); give.mutate() }}>
      <h2>Give {clientName} an IP</h2>
      {give.isError && <div className="notice" role="alert">{errorText(give.error)}</div>}
      {give.data ? (
        <>
          <p className="ipam-given">Given <strong className="mono">{give.data.address}</strong> to {clientName}. It's in their IP addresses below.</p>
          <div className="ipam-buttons"><button type="button" className="btn" onClick={() => { give.reset(); setHostname(''); setDescription('') }}>Give another</button><button type="button" className="btn primary" onClick={onClose}>Done</button></div>
        </>
      ) : (
        <>
          <div className="ipam-fields">
            <Field label="From subnet" hint="The first free address in it is taken.">
              <select className="input" required value={chosenSubnet} onChange={e => setSubnet(e.target.value)}>
                {!chosenSubnet && <option value="">Choose a subnet</option>}
                {theirs.length > 0 && <optgroup label={`${clientName}'s subnets`}>{theirs.map(s => <option key={s.id} value={s.id}>{label(s)}</option>)}</optgroup>}
                <optgroup label={theirs.length ? 'Other subnets' : 'Subnets'}>{others.map(s => <option key={s.id} value={s.id}>{label(s)}</option>)}</optgroup>
              </select>
            </Field>
            <Field label="Name"><input className="input" value={hostname} onChange={e => setHostname(e.target.value)} placeholder="Optional" /></Field>
            <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} placeholder="Optional" /></Field>
          </div>
          <div className="ipam-buttons"><button className="btn primary" disabled={!chosenSubnet || give.isPending}>{give.isPending ? 'Taking one…' : 'Give the next free IP'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></div>
        </>
      )}
    </form>
  )
}
