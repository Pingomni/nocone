import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Settings2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Confirm, Status } from './ui'
import { Drawer, DrawerDanger } from './Drawer'
import { api } from '../lib/api'
import { ago } from '../lib/format'

interface Settings { mode: 'off' | 'manual' | 'auto'; minutes: number; max_active: number; communities: string; next_hop: string; next_hop6: string; protected: string }
interface Peer { id: string; name: string; address: string; port: number; local_as: number; peer_as: number; router_id: string; enabled: boolean; established: boolean; state_detail: string; state_at: string | null; announced: number }
interface Mitigation { id: string; target: string; state: 'proposed' | 'active' | 'ended' | 'refused'; reason: string; requested_at: string; started_at: string | null; ends_at: string | null; ended_at: string | null; started_by: string; ended_by: string }
interface Data { settings: Settings; peers: Peer[]; mitigations: Mitigation[] }

const MODE = { off: 'Off', manual: 'A person decides', auto: 'Automatic' }
const clock = (iso: string | null) => (iso ? new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }) : '')

function SettingsDrawer({ open, current, onClose }: { open: boolean; current: Settings; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [form, setForm] = useState(current)
  useEffect(() => { if (open) setForm(current) }, [open, current])
  const save = useMutation({
    mutationFn: () => api.put('/ddos/mitigation/settings', form),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ddos-mitigation'] }); onClose() },
  })
  const choice = (mode: Settings['mode'], title: string, text: string) => (
    <label className={form.mode === mode ? 'rule-choice on' : 'rule-choice'}>
      <input type="radio" name="blackhole-mode" checked={form.mode === mode} onChange={() => setForm({ ...form, mode })} />
      <span className="rule-choice-title">{title}</span>
      <span className="rule-choice-text">{text}</span>
    </label>
  )
  return (
    <Drawer wide open={open} onClose={onClose} title="Blackholing" onSubmit={() => save.mutate()}
      sub="Tells your routers to drop all traffic to an address under attack. The address goes offline, and the rest of your network stays up."
      footer={<><button className="btn primary" disabled={save.isPending}>Save</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      <fieldset className="rule-action">
        <legend>When an attack is found</legend>
        {choice('off', 'Do nothing', 'Attacks are reported, and nothing is announced to your routers.')}
        {choice('manual', 'Offer it, and a person decides', 'The attack shows here with a button. Nothing happens until someone presses it.')}
        {choice('auto', 'Blackhole it at once', 'Fastest, with nobody asked. The safety rules below still apply.')}
      </fieldset>
      <div className="row even">
        <label className="field">A blackhole lasts (minutes) <span className="hint">Then it ends by itself. If the attack is still there, it is found again.</span>
          <input className="input" required type="number" min={5} max={1440} value={form.minutes} onChange={e => setForm({ ...form, minutes: Number(e.target.value) })} /></label>
        <label className="field">At most this many at once <span className="hint">More are refused, so a mistake can't take down many addresses.</span>
          <input className="input" required type="number" min={1} max={100} value={form.max_active} onChange={e => setForm({ ...form, max_active: Number(e.target.value) })} /></label>
      </div>
      <label className="field">Never blackhole <span className="hint">Addresses or networks, one a line: name servers, mail, anything that must stay reachable. Monitored devices' own addresses are never blackholed either.</span>
        <textarea className="input mono" rows={4} spellCheck={false} value={form.protected} onChange={e => setForm({ ...form, protected: e.target.value })} placeholder={'203.0.113.53\n203.0.113.128/28'} /></label>
      <label className="field">Communities on each route <span className="hint">What your routers match to drop the traffic. 65535:666 is the standard blackhole community. Separate several with spaces.</span>
        <input className="input mono" required spellCheck={false} value={form.communities} onChange={e => setForm({ ...form, communities: e.target.value })} /></label>
      <div className="row even">
        <label className="field">IPv4 next hop <span className="hint">An address your routers send to nowhere.</span><input className="input mono" required spellCheck={false} value={form.next_hop} onChange={e => setForm({ ...form, next_hop: e.target.value })} /></label>
        <label className="field">IPv6 next hop<input className="input mono" required spellCheck={false} value={form.next_hop6} onChange={e => setForm({ ...form, next_hop6: e.target.value })} /></label>
      </div>
    </Drawer>
  )
}

function PeerDrawer({ peer, onClose }: { peer: Peer | 'new'; onClose: () => void }) {
  const queryClient = useQueryClient()
  const existing = peer === 'new' ? null : peer
  const [form, setForm] = useState({ name: existing?.name ?? '', address: existing?.address ?? '', port: existing?.port ?? 179, local_as: existing?.local_as ?? 65010, peer_as: existing?.peer_as ?? 0, router_id: existing?.router_id ?? '', enabled: existing?.enabled ?? true })
  const [deleting, setDeleting] = useState(false)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['ddos-mitigation'] })
  const save = useMutation({
    mutationFn: () => (existing ? api.put(`/ddos/mitigation/peers/${existing.id}`, form) : api.post('/ddos/mitigation/peers', form)),
    onSuccess: () => { refresh(); onClose() },
  })
  const remove = useMutation({ mutationFn: () => api.delete(`/ddos/mitigation/peers/${existing?.id}`), onSuccess: () => { refresh(); onClose() } })
  return (
    <Drawer open onClose={onClose} title={existing ? existing.name : 'Add router'} onSubmit={() => save.mutate()}
      sub="A router this server opens a BGP session to. It only ever announces blackhole routes, and ignores what the router sends."
      footer={<><button className="btn primary" disabled={save.isPending}>{existing ? 'Save changes' : 'Add router'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      <label className="field">Name<input className="input" required autoFocus maxLength={128} value={form.name} onChange={e => setForm({ ...form, name: e.target.value })} placeholder="Border router 1" /></label>
      <div className="row even">
        <label className="field">Router's address<input className="input mono" required spellCheck={false} value={form.address} onChange={e => setForm({ ...form, address: e.target.value })} placeholder="10.10.10.4" /></label>
        <label className="field">Port<input className="input" required type="number" min={1} max={65535} value={form.port} onChange={e => setForm({ ...form, port: Number(e.target.value) })} /></label>
      </div>
      <div className="row even">
        <label className="field">Router's AS<input className="input" required type="number" min={1} max={4294967295} value={form.peer_as || ''} onChange={e => setForm({ ...form, peer_as: Number(e.target.value) })} /></label>
        <label className="field">This server's AS <span className="hint">The same as the router's, or a private one such as 65010.</span><input className="input" required type="number" min={1} max={4294967295} value={form.local_as} onChange={e => setForm({ ...form, local_as: Number(e.target.value) })} /></label>
      </div>
      <label className="field">This server's router ID <span className="hint">Written like an IPv4 address; use the address the router sees this server at.</span>
        <input className="input mono" required spellCheck={false} value={form.router_id} onChange={e => setForm({ ...form, router_id: e.target.value })} placeholder="10.10.10.50" /></label>
      <label className="check"><input type="checkbox" checked={form.enabled} onChange={e => setForm({ ...form, enabled: e.target.checked })} /> Connect to it</label>
      {existing && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(true)}>Remove router</button></DrawerDanger>}
      <Confirm open={deleting} title={`Remove ${existing?.name}?`} body="The session closes, and the router drops any blackholes announced to it." confirm="Remove router" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </Drawer>
  )
}

/** Blackholes on the DDoS page: what is active or offered, a way to add one, and the set-up. */
export function Blackholing({ canAct, canSet }: { canAct: boolean; canSet: boolean }) {
  const queryClient = useQueryClient()
  const data = useQuery({ queryKey: ['ddos-mitigation'], queryFn: () => api.get<Data>('/ddos/mitigation'), refetchInterval: 10_000 })
  const [editing, setEditing] = useState(false)
  const [peer, setPeer] = useState<Peer | 'new' | null>(null)
  const [target, setTarget] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['ddos-mitigation'] })
  const start = useMutation({ mutationFn: (address: string) => api.post('/ddos/mitigations', { target: address }), onSuccess: () => { setTarget(''); refresh() } })
  const stop = useMutation({ mutationFn: (id: string) => api.post(`/ddos/mitigations/${id}/stop`), onSettled: refresh })
  if (!data.data) return data.isError ? <div className="notice" role="alert">Couldn't load blackholing.</div> : null
  const { settings, peers, mitigations } = data.data
  const live = mitigations.filter(m => m.state === 'active' || m.state === 'proposed')
  const past = mitigations.filter(m => m.state === 'ended' || m.state === 'refused').slice(0, 20)
  const off = settings.mode === 'off'
  return (
    <section className="blackholing">
      <div className="list-tools">
        <div>
          <h2 className="ddos-heading" style={{ margin: 0 }}>Blackholing</h2>
          <p className="dim ddos-limits" style={{ margin: '2px 0 0' }}>
            {off ? 'Off. Attacks are reported, and nothing is announced to your routers.'
              : `${MODE[settings.mode]}. A blackhole lasts ${settings.minutes} minutes, at most ${settings.max_active} at once, only for single addresses in your networks.`}
          </p>
        </div>
        {canSet && <button type="button" className="btn" onClick={() => setEditing(true)}><Settings2 size={15} aria-hidden="true" /> Blackholing settings</button>}
      </div>
      {start.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{start.error.message}</div>}
      {stop.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{stop.error.message}</div>}
      {live.length > 0 && (
        <ul className="problems" style={{ marginBottom: 12 }}>
          {live.map(m => (
            <li key={m.id} className={m.state === 'active' ? 'problem critical' : 'problem warning'}>
              <div className="problem-head">
                {m.state === 'active' ? <Status kind="critical">Blackholed</Status> : <Status kind="warning">Under attack</Status>}
                <strong className="mono">{m.target}</strong>
                {canAct && m.state === 'proposed' && <button type="button" className="btn small primary" disabled={start.isPending} onClick={() => start.mutate(m.target)}>Blackhole for {settings.minutes} min</button>}
                {canAct && <button type="button" className="btn small" disabled={stop.isPending} onClick={() => stop.mutate(m.id)}>{m.state === 'active' ? 'End now' : 'Leave it'}</button>}
              </div>
              <p className="problem-meta">
                {m.state === 'active'
                  ? <><span>All traffic to it is being dropped until {clock(m.ends_at)}</span><span>Started {ago(m.started_at)} by {m.started_by}</span></>
                  : <span>Found {ago(m.requested_at)}. Blackholing it takes it offline, and keeps the attack off the rest of your network.</span>}
              </p>
            </li>
          ))}
        </ul>
      )}
      {canAct && !off && (
        <form className="blackhole-add" onSubmit={e => { e.preventDefault(); if (target.trim()) start.mutate(target.trim()) }}>
          <label className="sr-label" htmlFor="blackhole-target">Address to blackhole</label>
          <input id="blackhole-target" className="input mono" spellCheck={false} value={target} onChange={e => setTarget(e.target.value)} placeholder="An address of yours, such as 203.0.113.10" />
          <button className="btn" disabled={start.isPending || !target.trim()}>Blackhole for {settings.minutes} min</button>
        </form>
      )}
      {canSet && (
        <>
          <div className="list-tools" style={{ marginTop: 16 }}>
            <h3 className="escalation-title">Routers</h3>
            <button type="button" className="btn small" onClick={() => setPeer('new')}><Plus size={13} aria-hidden="true" /> Add router</button>
          </div>
          <ul className="slist" aria-label="Routers">
            {peers.length === 0 && <li className="slist-empty">No router. Add one of your border routers, and set this server as a BGP neighbour on it.</li>}
            {peers.map(p => (
              <li key={p.id} className={p.enabled ? 'slist-row' : 'slist-row off'} onClick={() => setPeer(p)}>
                <div><span className="slist-name">{p.name}</span><span className="slist-sub mono">{p.address}{p.port !== 179 ? `:${p.port}` : ''}, AS {p.peer_as}</span></div>
                <div className="slist-facts">{p.state_detail}{p.state_at && p.state_detail !== 'Off' ? `, ${ago(p.state_at)}` : ''}{p.established ? `, holds ${p.announced} ${p.announced === 1 ? 'blackhole' : 'blackholes'}` : ''}</div>
                <div className="slist-flags">{p.established ? <Status kind="good">Connected</Status> : !p.enabled || off ? <Status kind="off">Off</Status> : <Status kind="critical">Not connected</Status>}</div>
                <div className="slist-side" />
              </li>
            ))}
          </ul>
          <details className="blackhole-help">
            <summary>Setting up a router</summary>
            <p>On the router, add this server as a BGP neighbour, accept only host routes that carry your blackhole community, and send them to a blackhole. As a starting point on MikroTik RouterOS 7, with this server at 10.10.10.50 and AS 65010 (check it against your RouterOS version before using it):</p>
            <pre className="mono ddos-cmd">{`/routing filter rule add chain=nocone-in rule="if (bgp-communities includes ${settings.communities.split(/[\s,]+/)[0] || '65535:666'} && dst-len == 32) { set blackhole yes; accept } else { reject }"\n/routing filter rule add chain=nocone-out rule="reject"\n/routing bgp connection add name=nocone remote.address=10.10.10.50 remote.as=65010 local.role=ebgp input.filter=nocone-in output.filter-chain=nocone-out`}</pre>
            <p className="dim">Have the router accept nothing else from this server and send it nothing. To drop the traffic before it reaches you, pass the route on to your upstream with the community they ask for.</p>
          </details>
        </>
      )}
      {past.length > 0 && (
        <details className="blackhole-help">
          <summary>Earlier blackholes and refusals</summary>
          <ul className="slist static">
            {past.map(m => (
              <li key={m.id} className="slist-row">
                <div><span className="slist-name mono">{m.target}</span><span className="slist-sub">{m.state === 'refused' ? `Not blackholed: ${m.reason}` : m.started_at ? `Blackholed ${ago(m.started_at)} by ${m.started_by}, ended by ${m.ended_by || 'the time limit'}` : m.reason || 'Not blackholed'}</span></div>
                <div className="slist-facts">{ago(m.requested_at)}</div>
                <div className="slist-flags" />
                <div className="slist-side" />
              </li>
            ))}
          </ul>
        </details>
      )}
      <SettingsDrawer open={editing} current={settings} onClose={() => setEditing(false)} />
      {peer && <PeerDrawer key={peer === 'new' ? 'new' : peer.id} peer={peer} onClose={() => setPeer(null)} />}
    </section>
  )
}
