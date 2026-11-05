import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Calculator, ChevronRight, Download, FileUp, Layers, Network, Plus, Radar, Search, Trash2, Waypoints } from 'lucide-react'
import { useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { Confirm, Meter, Status, Tile, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import { calculate, hostsOf, split } from '../lib/ipcalc'
import type { IpamAddress, IpamChange, IpamImportResult, IpamSection, IpamSubnet, IpamSubnetDetail, IpamVLAN, IpamVRF } from '../lib/types'

const STATES = [['active', 'In use'], ['reserved', 'Reserved'], ['dhcp', 'DHCP'], ['offline', 'Offline']] as const
const stateLabel = (state: string) => STATES.find(([key]) => key === state)?.[1] ?? state
const CHANGE_LABELS: Record<string, string> = {
  'ipam.subnet_add': 'Added subnet', 'ipam.subnet_change': 'Changed subnet', 'ipam.subnet_delete': 'Deleted subnet',
  'ipam.address_add': 'Added address', 'ipam.address_change': 'Changed address', 'ipam.address_delete': 'Deleted address', 'ipam.address_reserve': 'Reserved next free address',
}

function useErrorText() {
  return (error: unknown) => (error instanceof Error ? error.message : 'That didn\'t work.')
}

function Field({ label, children, hint }: { label: string; children: ReactNode; hint?: string }) {
  return <label className="ipam-field"><span>{label}</span>{children}{hint && <small className="dim">{hint}</small>}</label>
}

function Tabs({ active }: { active: string }) {
  const tabs = [
    { to: '/ipam', key: 'subnets', label: 'Subnets', icon: Network },
    { to: '/ipam/vlans', key: 'vlans', label: 'VLANs', icon: Layers },
    { to: '/ipam/vrfs', key: 'vrfs', label: 'VRFs', icon: Waypoints },
    { to: '/ipam/calculator', key: 'calculator', label: 'Calculator', icon: Calculator },
    { to: '/ipam/import', key: 'import', label: 'Import', icon: FileUp },
  ]
  return <nav className="subtabs ipam-tabs" aria-label="IP address management">{tabs.map(t => <Link key={t.key} to={t.to} aria-current={t.key === active ? 'page' : undefined}><t.icon size={15} aria-hidden="true" />{t.label}</Link>)}</nav>
}

// Each subnet's depth, from which subnet it sits inside.
function depths(subnets: IpamSubnet[]) {
  const byId = new Map(subnets.map(s => [s.id, s]))
  const depth = (s: IpamSubnet): number => {
    let level = 0
    let parent = s.parent_id ? byId.get(s.parent_id) : undefined
    while (parent && level < 32) {
      level++
      parent = parent.parent_id ? byId.get(parent.parent_id) : undefined
    }
    return level
  }
  return new Map(subnets.map(s => [s.id, depth(s)]))
}

function SubnetForm({ subnet, parentCidr, onClose }: { subnet?: IpamSubnet; parentCidr?: string; onClose: (id?: string) => void }) {
  const queryClient = useQueryClient()
  const errorText = useErrorText()
  const sections = useQuery({ queryKey: ['ipam-sections'], queryFn: () => api.get<IpamSection[]>('/ipam/sections') })
  const vlans = useQuery({ queryKey: ['ipam-vlans'], queryFn: () => api.get<IpamVLAN[]>('/ipam/vlans') })
  const vrfs = useQuery({ queryKey: ['ipam-vrfs'], queryFn: () => api.get<IpamVRF[]>('/ipam/vrfs') })
  const [cidr, setCidr] = useState(subnet?.cidr ?? parentCidr ?? '')
  const [section, setSection] = useState(subnet?.section_id ?? '')
  const [newSection, setNewSection] = useState('')
  const [vlan, setVlan] = useState(subnet?.vlan_id ?? '')
  const [vrf, setVrf] = useState(subnet?.vrf_id ?? '')
  const [description, setDescription] = useState(subnet?.description ?? '')
  const [location, setLocation] = useState(subnet?.location ?? '')
  const [threshold, setThreshold] = useState(subnet?.threshold ?? 90)
  const [scan, setScan] = useState(subnet?.scan ?? false)
  const chosen = section || sections.data?.[0]?.id || ''
  const save = useMutation({
    mutationFn: async () => {
      let sectionId = chosen
      if (newSection.trim()) sectionId = (await api.post<{ id: string }>('/ipam/sections', { name: newSection.trim() })).id
      const body = { cidr, section_id: sectionId, vlan_id: vlan || null, vrf_id: vrf || null, description, location, threshold, scan }
      if (subnet) {
        await api.put(`/ipam/subnets/${subnet.id}`, body)
        return subnet.id
      }
      return (await api.post<{ id: string }>('/ipam/subnets', body)).id
    },
    onSuccess: id => {
      queryClient.invalidateQueries({ queryKey: ['ipam'] })
      queryClient.invalidateQueries({ queryKey: ['ipam-sections'] })
      onClose(id)
    },
  })
  const submit = (event: FormEvent) => { event.preventDefault(); save.mutate() }
  return (
    <form className="card ipam-form" onSubmit={submit}>
      <h2>{subnet ? `Edit ${subnet.cidr}` : 'Add a subnet'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        {!subnet && <Field label="Subnet" hint="For example 192.0.2.0/24 or 2001:db8::/64"><input className="input mono" required autoFocus value={cidr} onChange={e => setCidr(e.target.value)} /></Field>}
        <Field label="Section">
          <select className="input" value={chosen} onChange={e => setSection(e.target.value)} disabled={Boolean(newSection.trim())}>
            {(sections.data ?? []).map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
          </select>
        </Field>
        <Field label="Or a new section"><input className="input" value={newSection} onChange={e => setNewSection(e.target.value)} placeholder="Customers" /></Field>
        <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
        <Field label="Location"><input className="input" value={location} onChange={e => setLocation(e.target.value)} /></Field>
        <Field label="VLAN">
          <select className="input" value={vlan} onChange={e => setVlan(e.target.value)}>
            <option value="">None</option>
            {(vlans.data ?? []).map(v => <option key={v.id} value={v.id}>{v.number}{v.name ? ` ${v.name}` : ''}</option>)}
          </select>
        </Field>
        <Field label="VRF">
          <select className="input" value={vrf} onChange={e => setVrf(e.target.value)}>
            <option value="">Main routing table</option>
            {(vrfs.data ?? []).map(v => <option key={v.id} value={v.id}>{v.name}</option>)}
          </select>
        </Field>
        <Field label="Warn when used (%)" hint="0 turns the warning off. Shown under Problems."><input className="input" type="number" min={0} max={100} value={threshold} onChange={e => setThreshold(Number(e.target.value))} /></Field>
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
  const filter = params.get('q') ?? ''
  const sectionFilter = params.get('section') ?? ''
  const discover = useMutation({
    mutationFn: () => api.post('/ipam/discover'),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }),
  })
  const all = useMemo(() => subnets.data ?? [], [subnets.data])
  const level = useMemo(() => depths(all), [all])
  const sections = useMemo(() => [...new Set(all.map(s => s.section_name))].sort(), [all])
  const needle = filter.trim().toLowerCase()
  const shown = all.filter(s => (!sectionFilter || s.section_name === sectionFilter) && (!needle || [s.cidr, s.description, s.location, s.vrf_name, s.vlan_name, String(s.vlan_number ?? '')].some(v => v.toLowerCase().includes(needle))))
  const crowded = all.filter(s => s.threshold > 0 && s.percent >= s.threshold && !s.cidr.endsWith('/30') && !s.cidr.endsWith('/31'))
  const update = (key: string, value: string) => setParams(previous => { const next = new URLSearchParams(previous); if (value) next.set(key, value); else next.delete(key); return next }, { replace: true })
  return (
    <>
      <div className="head">
        <h1>IP addresses<span className="sub">Your address plan, kept up to date from what your devices report</span></h1>
        <div className="ipam-buttons">
          <a className="btn" href="/api/v1/ipam/export.csv"><Download size={15} aria-hidden="true" /> Export</a>
          {canWrite && <button type="button" className="btn" disabled={discover.isPending} onClick={() => discover.mutate()}><Radar size={15} aria-hidden="true" /> {discover.isPending ? 'Reading devices…' : 'Read devices now'}</button>}
          {canWrite && <button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add subnet</button>}
        </div>
      </div>
      <Tabs active="subnets" />
      {subnets.isError && <div className="notice" role="alert">{subnets.error.message}</div>}
      {discover.isError && <div className="notice" role="alert">{discover.error.message}</div>}
      {adding && <SubnetForm onClose={id => { setAdding(false); if (id) navigate(`/ipam/subnets/${id}`) }} />}
      <div className="grid ipam-tiles">
        <Tile label="Subnets" value={count(all.length)} detail={`${count(all.filter(s => s.source === 'discovered').length)} found on devices`} />
        <Tile label="Addresses recorded" value={count(all.filter(s => !s.parent_id).reduce((sum, s) => sum + s.used, 0))} detail="Across the top-level subnets" />
        <Tile label="Sections" value={count(sections.length)} detail={sections.slice(0, 3).join(', ')} />
        <Tile label="Nearly full" value={count(crowded.length)} detail={crowded.length ? crowded.slice(0, 2).map(s => s.cidr).join(', ') : 'None past their warning level'} />
      </div>
      <div className="ipam-filters">
        <label className="ipam-search"><Search size={15} aria-hidden="true" /><span className="sr-label">Filter subnets</span><input className="input" type="search" placeholder="Filter by address, description, VLAN…" value={filter} onChange={e => update('q', e.target.value)} /></label>
        <label><span className="sr-label">Section</span>
          <select className="input" value={sectionFilter} onChange={e => update('section', e.target.value)}>
            <option value="">All sections</option>
            {sections.map(s => <option key={s} value={s}>{s}</option>)}
          </select>
        </label>
      </div>
      {subnets.isPending ? <p role="status">Loading…</p> : all.length === 0 ? (
        <div className="card empty"><h2>No subnets yet</h2><p>NOCOne reads subnets from your devices every 5 minutes, or you can add one yourself.</p></div>
      ) : (
        <section className="card">
          <div className="tbl"><table>
            <thead><tr><th>Subnet</th><th>Description</th><th>Section</th><th>VLAN</th><th>VRF</th><th>Location</th><th className="num">Used</th><th className="ipam-meter">Use</th></tr></thead>
            <tbody>
              {shown.map(s => (
                <tr key={s.id} className="row-link">
                  <td className="mono nw" style={{ paddingLeft: 12 + (needle || sectionFilter ? 0 : (level.get(s.id) ?? 0) * 18) }}>
                    <Link to={`/ipam/subnets/${s.id}`}>{s.cidr}</Link>
                    {s.source === 'discovered' && <span className="ipam-tag" title="Found on a device">found</span>}
                  </td>
                  <td>{s.description || '–'}</td>
                  <td className="dim nw">{s.section_name}</td>
                  <td className="dim nw">{s.vlan_number ?? '–'}</td>
                  <td className="dim nw">{s.vrf_name || '–'}</td>
                  <td className="dim">{s.location || '–'}</td>
                  <td className="num nw">{count(s.used)} / {s.capacity.length > 12 ? 'many' : count(Number(s.capacity))}</td>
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
  const errorText = useErrorText()
  const [text, setText] = useState(address?.address ?? startAddress ?? '')
  const [state, setState] = useState(address?.state ?? 'active')
  const [hostname, setHostname] = useState(address?.hostname ?? '')
  const [description, setDescription] = useState(address?.description ?? '')
  const [owner, setOwner] = useState(address?.owner ?? '')
  const [mac, setMac] = useState(address?.mac ?? '')
  const save = useMutation({
    mutationFn: () => {
      const body = { subnet_id: subnet.id, address: text, state, hostname, description, owner, mac }
      return address ? api.put(`/ipam/addresses/${address.id}`, body) : api.post('/ipam/addresses', body)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  const remove = useMutation({
    mutationFn: () => api.delete(`/ipam/addresses/${address?.id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); onClose() },
  })
  return (
    <form className="card ipam-form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <h2>{address ? `Edit ${address.address}` : 'Record an address'}</h2>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      {remove.isError && <div className="notice" role="alert">{errorText(remove.error)}</div>}
      <div className="ipam-fields">
        {!address && <Field label="Address"><input className="input mono" required autoFocus value={text} onChange={e => setText(e.target.value)} /></Field>}
        <Field label="State"><select className="input" value={state} onChange={e => setState(e.target.value)}>{STATES.map(([key, label]) => <option key={key} value={key}>{label}</option>)}</select></Field>
        <Field label="Hostname"><input className="input" value={hostname} onChange={e => setHostname(e.target.value)} /></Field>
        <Field label="Owner or customer"><input className="input" value={owner} onChange={e => setOwner(e.target.value)} /></Field>
        <Field label="MAC address"><input className="input mono" value={mac} onChange={e => setMac(e.target.value)} /></Field>
        <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
      </div>
      <div className="ipam-buttons">
        <button className="btn primary" disabled={save.isPending}>Save</button>
        <button type="button" className="btn" onClick={onClose}>Cancel</button>
        {address && <button type="button" className="btn danger" disabled={remove.isPending} onClick={() => remove.mutate()}><Trash2 size={14} aria-hidden="true" /> Delete</button>}
      </div>
      {address?.source === 'discovered' && <p className="dim">If a device still reports this address, NOCOne will add it back after you delete it.</p>}
    </form>
  )
}

// A square for each usable address. Colour shows its state, and the title and table say the same in words.
function AddressMap({ cidr, addresses, onPick }: { cidr: string; addresses: IpamAddress[]; onPick: (address: string) => void }) {
  const hosts = useMemo(() => hostsOf(cidr), [cidr])
  const byAddress = useMemo(() => new Map(addresses.map(a => [a.address, a])), [addresses])
  if (!hosts) return null
  return (
    <section className="card">
      <div className="ipam-map-head">
        <h2 className="panel-title">Address map</h2>
        <div className="ipam-key">
          <span><i className="used" />In use</span><span><i className="reserved" />Reserved</span><span><i className="dhcp" />DHCP</span><span><i className="offline" />Offline</span><span><i className="free" />Free</span>
        </div>
      </div>
      <div className="ipam-map">
        {hosts.map(host => {
          const a = byAddress.get(host)
          const last = host.slice(host.lastIndexOf('.') + 1)
          const state = a ? (a.state === 'active' ? 'used' : a.state) : 'free'
          const label = a ? `${host}: ${stateLabel(a.state)}${a.hostname ? `, ${a.hostname}` : ''}${a.description ? `, ${a.description}` : ''}` : `${host}: free`
          return <button type="button" key={host} className={`ipam-cell ${state}`} title={label} aria-label={label} onClick={() => onPick(host)}>{last}</button>
        })}
      </div>
    </section>
  )
}

export function IpamSubnetPage({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const errorText = useErrorText()
  const detail = useQuery({
    queryKey: ['ipam', 'subnet', id],
    queryFn: () => api.get<IpamSubnetDetail>(`/ipam/subnets/${id}`),
    refetchInterval: query => (query.state.data?.scanning ? 3_000 : 60_000),
  })
  const changes = useQuery({ queryKey: ['ipam', 'changes', id], queryFn: () => api.get<IpamChange[]>(`/ipam/subnets/${id}/changes`) })
  usePageTitle(detail.data?.cidr ?? 'Subnet')
  const [editing, setEditing] = useState(false)
  const [picking, setPicking] = useState<{ address?: IpamAddress; start?: string } | null>(null)
  const [confirming, setConfirming] = useState(false)
  const [filter, setFilter] = useState('')
  const [given, setGiven] = useState('')
  const scan = useMutation({ mutationFn: () => api.post(`/ipam/subnets/${id}/scan`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }) })
  const next = useMutation({
    mutationFn: () => api.post<{ address: string }>(`/ipam/subnets/${id}/next`, {}),
    onSuccess: reply => { setGiven(reply.address); queryClient.invalidateQueries({ queryKey: ['ipam'] }) },
  })
  const remove = useMutation({ mutationFn: () => api.delete(`/ipam/subnets/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); navigate('/ipam') } })
  if (detail.isPending) return <p role="status">Loading…</p>
  if (detail.isError) return <div className="notice" role="alert">{detail.error.message}</div>
  const d = detail.data
  const needle = filter.trim().toLowerCase()
  const addresses = d.addresses.filter(a => !needle || [a.address, a.hostname, a.description, a.owner, a.mac, a.device_name, a.port, a.seen_on].some(v => v.toLowerCase().includes(needle)))
  const pick = (address: string) => {
    if (!canWrite) return
    const known = d.addresses.find(a => a.address === address)
    setPicking(known ? { address: known } : { start: address })
  }
  const calc = calculate(d.cidr)
  const isV4Scannable = calc?.family === 4 && calc.prefix >= 22
  return (
    <>
      <div className="head">
        <h1><span className="ipam-crumb"><Link to="/ipam">IP addresses</Link><ChevronRight size={16} aria-hidden="true" /></span><span className="mono">{d.cidr}</span>
          <span className="sub">{[d.description, d.section_name, d.vlan_number != null ? `VLAN ${d.vlan_number}${d.vlan_name ? ` ${d.vlan_name}` : ''}` : '', d.vrf_name ? `VRF ${d.vrf_name}` : '', d.location].filter(Boolean).join(' · ') || 'No description yet'}</span>
        </h1>
        <div className="ipam-buttons">
          <a className="btn" href={`/api/v1/ipam/subnets/${id}/export.csv`}><Download size={15} aria-hidden="true" /> Export</a>
          {canWrite && isV4Scannable && <button type="button" className="btn" disabled={scan.isPending || d.scanning} onClick={() => scan.mutate()}><Radar size={15} aria-hidden="true" /> {d.scanning ? 'Scanning…' : 'Scan now'}</button>}
          {canWrite && <button type="button" className="btn" onClick={() => setEditing(true)}>Edit</button>}
          {canWrite && <button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button>}
          {canWrite && d.next_free && <button type="button" className="btn primary" disabled={next.isPending} onClick={() => next.mutate()}>Reserve next free</button>}
        </div>
      </div>
      {scan.isError && <div className="notice" role="alert">{errorText(scan.error)}</div>}
      {next.isError && <div className="notice" role="alert">{errorText(next.error)}</div>}
      {given && <p className="problem-result" role="status">Reserved <strong className="mono">{given}</strong>. Click it to add a hostname and owner.</p>}
      {editing && <SubnetForm subnet={d} onClose={() => setEditing(false)} />}
      {picking && <AddressForm key={picking.address?.id ?? picking.start ?? 'new'} subnet={d} address={picking.address} startAddress={picking.start} onClose={() => setPicking(null)} />}
      <div className="grid ipam-tiles">
        <Tile label="Used" value={`${d.percent < 1 && d.percent > 0 ? d.percent.toFixed(2) : Math.round(d.percent)}%`} visual={undefined} detail={`${count(d.used)} of ${d.capacity.length > 12 ? d.capacity : count(Number(d.capacity))} addresses`} />
        <Tile label="Next free" value={<span className="mono ipam-next">{d.next_free || 'Full'}</span>} detail={d.free.length ? `${count(d.free.length)}${d.free.length >= 200 ? '+' : ''} free ${d.free.length === 1 ? 'range' : 'ranges'}` : 'No free addresses'} />
        <Tile label="Range" value={<span className="mono ipam-next">{calc?.firstHost}</span>} detail={`to ${calc?.lastHost}${calc?.netmask ? ` · mask ${calc.netmask}` : ''}`} />
        <Tile label="Last scan" value={d.last_scan_at ? ago(d.last_scan_at) : d.scan ? 'Waiting' : 'Off'} detail={d.last_scan_at ? `${count(d.last_scan_alive ?? 0)} answered` : d.scan ? 'Every 30 minutes' : 'Not scanned by schedule'} />
      </div>
      <AddressMap cidr={d.cidr} addresses={d.addresses} onPick={pick} />
      {d.children.length > 0 && (
        <section className="card ipam-section">
          <h2 className="panel-title">Subnets inside this one</h2>
          <div className="tbl"><table>
            <thead><tr><th>Subnet</th><th>Description</th><th className="num">Used</th><th className="ipam-meter">Use</th></tr></thead>
            <tbody>{d.children.map(c => <tr key={c.id} className="row-link"><td className="mono nw"><Link to={`/ipam/subnets/${c.id}`}>{c.cidr}</Link></td><td>{c.description || '–'}</td><td className="num nw">{count(c.used)} / {c.capacity.length > 12 ? 'many' : count(Number(c.capacity))}</td><td className="ipam-meter"><Meter percent={c.percent} /></td></tr>)}</tbody>
          </table></div>
        </section>
      )}
      <section className="card ipam-section">
        <div className="ipam-map-head">
          <h2 className="panel-title">Addresses</h2>
          <div className="ipam-buttons">
            <label><span className="sr-label">Filter addresses</span><input className="input" type="search" placeholder="Filter…" value={filter} onChange={e => setFilter(e.target.value)} /></label>
            {canWrite && <button type="button" className="btn small" onClick={() => setPicking({ start: d.next_free })}><Plus size={13} aria-hidden="true" /> Record address</button>}
          </div>
        </div>
        {d.truncated && <p className="dim">Showing the first 5,000 addresses. Export to see them all.</p>}
        {d.addresses.length === 0 ? <p className="dim">No addresses recorded yet.</p> : (
          <div className="tbl"><table>
            <thead><tr><th>Address</th><th>State</th><th>Hostname</th><th>Owner</th><th>Description</th><th>MAC</th><th>On device</th><th>Last seen</th></tr></thead>
            <tbody>
              {addresses.map(a => (
                <tr key={a.id}>
                  <td className="mono nw">{canWrite ? <button type="button" className="ipam-link" onClick={() => setPicking({ address: a })}>{a.address}</button> : a.address}</td>
                  <td className="nw"><Status kind={a.state === 'active' ? 'good' : a.state === 'offline' ? 'off' : 'warning'}>{stateLabel(a.state)}</Status></td>
                  <td>{a.hostname || '–'}</td>
                  <td>{a.owner || '–'}</td>
                  <td>{a.description || '–'}</td>
                  <td className="mono nw dim">{a.mac || '–'}</td>
                  <td className="nw">{a.device_id ? <Link to={`/devices/${a.device_id}`}>{a.device_name}</Link> : (a.seen_on ? <span className="dim">Seen on {a.seen_on}</span> : '–')}{a.device_id && a.port && <span className="dim"> {a.port}</span>}</td>
                  <td className="dim nw">{a.last_seen ? ago(a.last_seen) : 'Never'}</td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </section>
      <div className="grid ipam-section">
        <section className="card s6">
          <h2 className="panel-title">Free space</h2>
          {d.free.length === 0 ? <p className="dim">This subnet is full.</p> : (
            <div className="tbl ipam-scroll"><table>
              <thead><tr><th>From</th><th>To</th><th className="num">Addresses</th></tr></thead>
              <tbody>{d.free.map(f => <tr key={f.first}><td className="mono nw">{canWrite ? <button type="button" className="ipam-link" onClick={() => setPicking({ start: f.first })}>{f.first}</button> : f.first}</td><td className="mono nw">{f.last}</td><td className="num">{f.count.length > 12 ? f.count : count(Number(f.count))}</td></tr>)}</tbody>
            </table></div>
          )}
        </section>
        <section className="card s6">
          <h2 className="panel-title">History</h2>
          {(changes.data ?? []).length === 0 ? <p className="dim">No changes by people yet.</p> : (
            <ul className="events ipam-scroll">
              {(changes.data ?? []).map((c, i) => <li key={`${c.at}-${i}`}><span className="dim">{c.actor}</span><span>{CHANGE_LABELS[c.action] ?? c.action} <span className="mono">{c.target}</span></span><time dateTime={c.at} title={new Date(c.at).toLocaleString()}>{ago(c.at)}</time></li>)}
            </ul>
          )}
        </section>
      </div>
      <Confirm open={confirming} title={`Delete ${d.cidr}?`} body={d.parent_id ? `Its ${count(d.addresses.length)} recorded addresses move to the subnet around it.` : `This also deletes its ${count(d.addresses.length)} recorded addresses, including any notes on them. Subnets inside it stay.`} confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}

export function IpamVlans({ canWrite }: { canWrite: boolean }) {
  usePageTitle('VLANs')
  const queryClient = useQueryClient()
  const errorText = useErrorText()
  const vlans = useQuery({ queryKey: ['ipam-vlans'], queryFn: () => api.get<IpamVLAN[]>('/ipam/vlans') })
  const [number, setNumber] = useState('')
  const [name, setName] = useState('')
  const [filter, setFilter] = useState('')
  const add = useMutation({
    mutationFn: () => api.post('/ipam/vlans', { number: Number(number), name }),
    onSuccess: () => { setNumber(''); setName(''); queryClient.invalidateQueries({ queryKey: ['ipam-vlans'] }) },
  })
  const remove = useMutation({ mutationFn: (id: string) => api.delete(`/ipam/vlans/${id}`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam-vlans'] }) })
  const needle = filter.trim().toLowerCase()
  const shown = (vlans.data ?? []).filter(v => !needle || String(v.number).includes(needle) || v.name.toLowerCase().includes(needle) || v.description.toLowerCase().includes(needle))
  return (
    <>
      <div className="head"><h1>VLANs<span className="sub">Found on your devices, and any you add</span></h1></div>
      <Tabs active="vlans" />
      {canWrite && (
        <form className="card ipam-form ipam-inline" onSubmit={e => { e.preventDefault(); add.mutate() }}>
          <Field label="VLAN number"><input className="input" type="number" min={1} max={4094} required value={number} onChange={e => setNumber(e.target.value)} /></Field>
          <Field label="Name"><input className="input" value={name} onChange={e => setName(e.target.value)} /></Field>
          <button className="btn primary" disabled={add.isPending}>Add VLAN</button>
        </form>
      )}
      {add.isError && <div className="notice" role="alert">{errorText(add.error)}</div>}
      <section className="card">
        <label><span className="sr-label">Filter VLANs</span><input className="input ipam-filter" type="search" placeholder="Filter…" value={filter} onChange={e => setFilter(e.target.value)} /></label>
        {shown.length === 0 ? <p className="dim">{vlans.isPending ? 'Loading…' : 'No VLANs to show.'}</p> : (
          <div className="tbl"><table>
            <thead><tr><th className="num">VLAN</th><th>Name</th><th>Description</th><th className="num">Subnets</th><th className="num">Devices</th><th>Source</th>{canWrite && <th />}</tr></thead>
            <tbody>{shown.map(v => <tr key={v.id}><td className="num mono">{v.number}</td><td>{v.name || '–'}</td><td>{v.description || '–'}</td><td className="num">{count(v.subnets)}</td><td className="num">{count(v.devices)}</td><td className="dim">{v.source === 'discovered' ? 'Found on a device' : 'Added by hand'}</td>{canWrite && <td><button type="button" className="btn small" aria-label={`Delete VLAN ${v.number}`} onClick={() => remove.mutate(v.id)}><Trash2 size={13} aria-hidden="true" /></button></td>}</tr>)}</tbody>
          </table></div>
        )}
      </section>
    </>
  )
}

export function IpamVrfs({ canWrite }: { canWrite: boolean }) {
  usePageTitle('VRFs')
  const queryClient = useQueryClient()
  const errorText = useErrorText()
  const vrfs = useQuery({ queryKey: ['ipam-vrfs'], queryFn: () => api.get<IpamVRF[]>('/ipam/vrfs') })
  const [name, setName] = useState('')
  const [rd, setRd] = useState('')
  const [description, setDescription] = useState('')
  const add = useMutation({
    mutationFn: () => api.post('/ipam/vrfs', { name, rd, description }),
    onSuccess: () => { setName(''); setRd(''); setDescription(''); queryClient.invalidateQueries({ queryKey: ['ipam-vrfs'] }) },
  })
  const remove = useMutation({ mutationFn: (id: string) => api.delete(`/ipam/vrfs/${id}`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['ipam-vrfs', 'ipam'] }) })
  return (
    <>
      <div className="head"><h1>VRFs<span className="sub">Separate routing tables, in which the same addresses can be used again</span></h1></div>
      <Tabs active="vrfs" />
      {canWrite && (
        <form className="card ipam-form ipam-inline" onSubmit={e => { e.preventDefault(); add.mutate() }}>
          <Field label="Name"><input className="input" required value={name} onChange={e => setName(e.target.value)} /></Field>
          <Field label="Route distinguisher"><input className="input mono" placeholder="65000:1" value={rd} onChange={e => setRd(e.target.value)} /></Field>
          <Field label="Description"><input className="input" value={description} onChange={e => setDescription(e.target.value)} /></Field>
          <button className="btn primary" disabled={add.isPending}>Add VRF</button>
        </form>
      )}
      {add.isError && <div className="notice" role="alert">{errorText(add.error)}</div>}
      {remove.isError && <div className="notice" role="alert">{errorText(remove.error)}</div>}
      <section className="card">
        {(vrfs.data ?? []).length === 0 ? <p className="dim">{vrfs.isPending ? 'Loading…' : 'No VRFs yet.'}</p> : (
          <div className="tbl"><table>
            <thead><tr><th>Name</th><th>Route distinguisher</th><th>Description</th><th className="num">Subnets</th><th>Source</th>{canWrite && <th />}</tr></thead>
            <tbody>{(vrfs.data ?? []).map(v => <tr key={v.id}><td>{v.name}</td><td className="mono">{v.rd || '–'}</td><td>{v.description || '–'}</td><td className="num">{count(v.subnets)}</td><td className="dim">{v.source === 'discovered' ? 'Found on a device' : 'Added by hand'}</td>{canWrite && <td><button type="button" className="btn small" aria-label={`Delete VRF ${v.name}`} onClick={() => remove.mutate(v.id)}><Trash2 size={13} aria-hidden="true" /></button></td>}</tr>)}</tbody>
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
      <Tabs active="calculator" />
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

export function IpamImport() {
  usePageTitle('Import addresses')
  const queryClient = useQueryClient()
  const errorText = useErrorText()
  const [text, setText] = useState('')
  const run = useMutation({
    mutationFn: () => api.post<IpamImportResult>('/ipam/import', { csv: text }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ipam'] }),
  })
  const readFile = async (file?: File) => { if (file) setText(await file.text()) }
  return (
    <>
      <div className="head"><h1>Import<span className="sub">From a CSV file, such as one saved from a spreadsheet</span></h1></div>
      <Tabs active="import" />
      <section className="card ipam-form">
        <p>The first row names the columns. Only <code>cidr</code> or <code>address</code> is required, and columns can be in any order.</p>
        <div className="ipam-examples">
          <div><strong>Subnets</strong><pre className="mono">cidr,section,description,vlan,vrf,location{'\n'}10.20.0.0/24,Customers,Office,120,,Tirana</pre></div>
          <div><strong>Addresses</strong><p className="dim">Add their subnets first.</p><pre className="mono">address,hostname,owner,description,mac,state{'\n'}10.20.0.5,printer,Anna,,aa:bb:cc:dd:ee:ff,reserved</pre></div>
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
