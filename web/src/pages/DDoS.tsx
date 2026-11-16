import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Network, Settings2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Status, usePageTitle } from '../components/ui'
import { Drawer } from '../components/Drawer'
import { Blackholing } from '../components/Blackholing'
import { api } from '../lib/api'
import { ago, count, duration } from '../lib/format'
import { brandName } from '../lib/brand'

interface Ranked { key: string; packets: number }
interface DDoSEvent {
  id: string
  device_id: string
  device_name: string
  source: 'flow' | 'snmp'
  target: string
  vector: string
  summary: string
  started_at: string
  last_seen_at: string
  ended_at: string | null
  peak_pps: number
  peak_bps: number
  usual_pps: number
  usual_bps: number
  sources: number
  top_sources: Ranked[]
  top_ports: Ranked[]
  protocols: Record<string, number>
  signs: string
  fingerprint: string
  /** The customer the target belongs to in the address plan. */
  client: string
}
interface DDoSSettings { enabled: boolean; min_pps: number; min_mbps: number; factor: number; networks: string; watch_ports: boolean; min_sources: number; min_syn_pps: number }
interface DDoSData { settings: DDoSSettings; events: DDoSEvent[] }

// Packet and bit rates stay in the units attacks are reported in, whatever the traffic preference.
function rate(v: number, unit: string) {
  if (v >= 1e9) return `${(v / 1e9).toFixed(1)} G${unit}`
  if (v >= 1e6) return `${(v / 1e6).toFixed(1)} M${unit}`
  if (v >= 1e3) return `${Math.round(v / 1e3)} k${unit}`
  return `${Math.round(v)} ${unit}`
}

const lasted = (e: DDoSEvent) => duration(Math.max(60, (new Date(e.ended_at ?? e.last_seen_at).getTime() - new Date(e.started_at).getTime()) / 1000))

function share(e: DDoSEvent) {
  const p = e.protocols
  if (!p?.total) return ''
  const parts = (['udp', 'tcp', 'icmp'] as const).filter(k => p[k] > 0).map(k => `${k.toUpperCase()} ${Math.round((p[k] / p.total) * 100)}%`)
  if (p.syn > 0) parts.push(`SYN ${Math.round((p.syn / p.total) * 100)}%`)
  return parts.join(', ')
}

function Attack({ e }: { e: DDoSEvent }) {
  const live = !e.ended_at
  const amplification = e.vector.endsWith('amplification')
  return (
    <li className={`problem ${live ? 'critical' : 'resolved'}`}>
      <div className="problem-head">
        {live ? <Status kind="critical">Going on</Status> : <Status kind="good">Ended</Status>}
        <strong>{e.vector} on <span className="mono">{e.target}</span>{e.client && <>, customer {e.client}</>}</strong>
      </div>
      <p className="problem-meta">
        {e.device_id ? <span>{e.source === 'flow' ? 'Seen by ' : 'On '}<Link to={`/devices/${e.device_id}`}>{e.device_name}</Link></span> : <span className="problem-scope"><Network size={13} aria-hidden="true" /> Whole network</span>}
        <span>Started {ago(e.started_at)}</span>
        <span>{live ? `Going on for ${lasted(e)}` : `Lasted ${lasted(e)}, ended ${ago(e.ended_at)}`}</span>
        <span>{e.source === 'flow' ? 'From flows' : 'From SNMP port counters: a sudden surge, not a named target'}</span>
      </p>
      {e.signs && <p><span className="dim">What gave it away:</span> {e.signs}</p>}
      {e.fingerprint && <p><span className="dim">What its packets have in common:</span> <span className="mono">{e.fingerprint}</span></p>}
      <dl className="facts ddos-facts">
        <div><dt>Peak packets</dt><dd>{rate(e.peak_pps, 'pps')}</dd></div>
        <div><dt>Peak traffic</dt><dd>{rate(e.peak_bps, 'bps')}</dd></div>
        <div><dt>{e.source === 'flow' ? 'Usually' : 'Minutes before'}</dt><dd>{e.usual_pps > 0 || e.usual_bps > 0 ? `${rate(e.usual_pps, 'pps')}, ${rate(e.usual_bps, 'bps')}` : 'Little or nothing'}</dd></div>
        {e.source === 'flow' && <div><dt>Sources</dt><dd>{e.sources > 0 ? count(e.sources) : 'Not counted'}</dd></div>}
        {share(e) && <div><dt>Packets</dt><dd>{share(e)}</dd></div>}
      </dl>
      {(e.top_sources?.length > 0 || e.top_ports?.length > 0) && (
        <div className="ddos-tops">
          {e.top_sources?.length > 0 && (
            <div>
              <h3>Biggest sources</h3>
              <ol className="mono">{e.top_sources.map(s => <li key={s.key}><span>{s.key}</span><span className="dim">{count(s.packets)} packets</span></li>)}</ol>
            </div>
          )}
          {e.top_ports?.length > 0 && (
            <div>
              <h3>{amplification ? 'From ports' : 'To ports'}</h3>
              <ol className="mono">{e.top_ports.map(s => <li key={s.key}><span>{s.key === '0' ? '0 (fragments, or no port)' : s.key}</span><span className="dim">{count(s.packets)} packets</span></li>)}</ol>
            </div>
          )}
        </div>
      )}
    </li>
  )
}

function SettingsDrawer({ open, current, onClose }: { open: boolean; current: DDoSSettings; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [form, setForm] = useState(current)
  useEffect(() => { if (open) setForm(current) }, [open, current])
  const save = useMutation({
    mutationFn: () => api.put('/ddos/settings', form),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ddos'] }); onClose() },
  })
  return (
    <Drawer open={open} onClose={onClose} title="DDoS detection" onSubmit={() => save.mutate()}
      footer={<><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      <label className="check"><input type="checkbox" checked={form.enabled} onChange={e => setForm({ ...form, enabled: e.target.checked })} /> Watch for attacks</label>
      <label className="check"><input type="checkbox" checked={form.watch_ports} onChange={e => setForm({ ...form, watch_ports: e.target.checked })} /> Also watch ports for sudden surges, over SNMP</label>
      <p className="hint">From flows, traffic to one address is an attack when it is over a minimum and many times that address's usual level. On a port, it is a jump of that many times within minutes, with a change in packet size, which a busy evening or moved traffic doesn't cause. Turn the port check off to rely on flows alone.</p>
      <div className="row even">
        <label className="field">Minimum packets a second<input className="input" type="number" min={100} value={form.min_pps} onChange={e => setForm({ ...form, min_pps: Number(e.target.value) })} /></label>
        <label className="field">Minimum Mbps<input className="input" type="number" min={1} value={form.min_mbps} onChange={e => setForm({ ...form, min_mbps: Number(e.target.value) })} /></label>
      </div>
      <div className="row even">
        <label className="field">Different outside addresses in a minute <span className="hint">Reaching one of your addresses at once. 0 turns this rule off.</span><input className="input" type="number" min={0} value={form.min_sources} onChange={e => setForm({ ...form, min_sources: Number(e.target.value) })} /></label>
        <label className="field">New connections a second <span className="hint">Connection attempts (TCP SYN) to one address. 0 turns this rule off.</span><input className="input" type="number" min={0} value={form.min_syn_pps} onChange={e => setForm({ ...form, min_syn_pps: Number(e.target.value) })} /></label>
      </div>
      <p className="hint">Each rule works by itself: an address is under attack when its traffic, the number of different outside addresses reaching it, or the connection attempts to it is over the minimum and also many times what is usual for that address. Flows that are sampled show fewer addresses than there really are, so set the number of addresses for what your routers report.</p>
      <label className="field">Times the usual level <span className="hint">For every rule. Lower catches smaller attacks but may report busy moments. 4 is a good start.</span>
        <input className="input" type="number" min={1.5} max={100} step={0.5} value={form.factor} onChange={e => setForm({ ...form, factor: Number(e.target.value) })} /></label>
      <label className="field">Your networks <span className="hint">One prefix a line, such as 203.0.113.0/24. Only traffic to these is watched, which keeps your own users' downloads from being judged. Leave empty to watch every destination.</span>
        <textarea className="input mono" rows={6} spellCheck={false} value={form.networks} onChange={e => setForm({ ...form, networks: e.target.value })} placeholder={'203.0.113.0/24\n2001:db8::/32'} /></label>
    </Drawer>
  )
}

export function DDoS({ isAdmin, platformAdmin, canMitigate }: { isAdmin: boolean; platformAdmin: boolean; canMitigate: boolean }) {
  usePageTitle('DDoS attacks')
  const data = useQuery({ queryKey: ['ddos'], queryFn: () => api.get<DDoSData>('/ddos'), refetchInterval: 30_000 })
  const [editing, setEditing] = useState(false)
  const events = data.data?.events ?? []
  const live = events.filter(e => !e.ended_at)
  const past = events.filter(e => e.ended_at)
  const settings = data.data?.settings
  return (
    <>
      <div className="page-head">
        <div>
          <h1>DDoS attacks</h1>
          <p>Floods aimed at your network, found in the flows your routers send and in port counters. Each one raises a "DDoS attack" alert, sent to your notification contacts.</p>
        </div>
        {isAdmin && settings && <span className="actions"><Link className="btn" to="/settings/ddos">Turn parts on or off</Link><button type="button" className="btn" onClick={() => setEditing(true)}><Settings2 size={15} aria-hidden="true" /> Detection settings</button></span>}
      </div>
      {data.isError && <div className="notice" role="alert">Couldn't load attacks.</div>}
      {settings && !settings.enabled && <div className="notice" role="status">Detection is off. {isAdmin ? 'Turn it on in Detection settings.' : 'An administrator can turn it on.'}</div>}
      {settings && data.data && (
        <>
          <dl className="ddos-status">
            <div className={settings.enabled ? 'good' : 'off'}><dt>Detection</dt><dd>{settings.enabled ? 'Watching' : 'Off'}</dd><dd className="more">{settings.enabled ? (settings.watch_ports ? 'Flows and port counters' : 'Flows only') : 'Nothing is checked'}</dd></div>
            <div className={live.length > 0 ? 'critical' : 'good'}><dt>Right now</dt><dd>{live.length === 0 ? 'No attack' : live.length === 1 ? '1 attack' : `${live.length} attacks`}</dd><dd className="more">{live.length > 0 ? `Peak ${rate(Math.max(...live.map(e => e.peak_bps)), 'bps')}` : 'Checked every minute'}</dd></div>
            <div><dt>Last 30 days</dt><dd>{past.length === 0 ? 'None' : past.length === 1 ? '1 attack' : `${past.length} attacks`}</dd><dd className="more">{past.length > 0 ? `Biggest ${rate(Math.max(...past.map(e => e.peak_bps)), 'bps')}` : 'Nothing reported'}</dd></div>
            <div><dt>Counts as an attack</dt><dd>{settings.factor}× the usual level</dd><dd className="more">and over one of the limits below</dd></div>
          </dl>
          <ul className="ddos-chips" aria-label="Limits for one address">
            <li><b>{count(settings.min_pps)}</b> packets a second</li>
            <li><b>{count(settings.min_mbps)}</b> Mbps</li>
            {settings.min_sources > 0 && <li><b>{count(settings.min_sources)}</b> outside addresses in a minute</li>}
            {settings.min_syn_pps > 0 && <li><b>{count(settings.min_syn_pps)}</b> new connections a second</li>}
            <li className="dim">{settings.networks.trim() ? 'Watching your networks only' : 'Watching every destination'}</li>
          </ul>
        </>
      )}
      <h2 className="ddos-heading">Going on now</h2>
      {data.data && (live.length === 0
        ? <p className="slist-empty ddos-empty">No attack right now.</p>
        : <ul className="problems">{live.map(e => <Attack key={e.id} e={e} />)}</ul>)}
      <Blackholing canAct={canMitigate} canSet={isAdmin} />
      <h2 className="ddos-heading">Last 30 days</h2>
      {data.data && (past.length === 0
        ? <p className="slist-empty ddos-empty">None in the last 30 days.</p>
        : <ul className="problems">{past.map(e => <Attack key={e.id} e={e} />)}</ul>)}
      <section className="panel ddos-help">
        <h2>Sending flows</h2>
        <p>Flows name the address under attack, the kind of attack and where it comes from. Without them, {brandName()} only sees a sudden surge on a port over SNMP: it can't say which address is the target, and it reports a surge for about half an hour at most.</p>
        <p>{platformAdmin ? <>Turn on the NetFlow and IPFIX listener in <Link to="/settings/system">System settings</Link>, then</> : 'Once your administrator has turned on flow collection,'} set each border router to export flows to this server: NetFlow v5 or v9, IPFIX or sFlow, all on the same port. Use a short active timeout so an attack is reported within a minute or two. On MikroTik RouterOS:</p>
        <pre className="mono ddos-cmd">{'/ip traffic-flow set enabled=yes interfaces=all active-flow-timeout=1m inactive-flow-timeout=15s\n/ip traffic-flow target add dst-address=<this server> port=<flow port> version=ipfix'}</pre>
        <p className="dim">The router must be a device in {brandName()}, with the address it sends flows from.</p>
      </section>
      {settings && <SettingsDrawer open={editing} current={settings} onClose={() => setEditing(false)} />}
    </>
  )
}
