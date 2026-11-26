import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { Card, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'
import type { SystemConfig } from '../lib/types'

interface Detection { enabled: boolean; min_pps: number; min_mbps: number; factor: number; networks: string; watch_ports: boolean; min_sources: number; min_syn_pps: number }
interface Blackholing { mode: 'off' | 'manual' | 'auto'; minutes: number; max_active: number; communities: string; next_hop: string; next_hop6: string; protected: string }

// One line with a switch, as on the automatic checks page, and room for its limits beside it.
function Rule({ on, onChange, name, text, disabled, fixed, children }: { on: boolean; onChange?: (on: boolean) => void; name: string; text: string; disabled?: boolean; fixed?: boolean; children?: ReactNode }) {
  return (
    <li className={on ? 'check-row' : 'check-row off'}>
      <label className="check-switch">
        <input type="checkbox" role="switch" checked={on} disabled={disabled || fixed} title={fixed ? 'Always on while detection is on' : undefined} onChange={e => onChange?.(e.target.checked)} />
        <span className="check-name">{name}</span>
        <span className="check-desc">{text}</span>
      </label>
      {children && <div className="check-limits">{children}</div>}
    </li>
  )
}

function Limit({ label, unit, value, onChange, min, step, disabled }: { label: string; unit: string; value: number; onChange: (v: number) => void; min: number; step?: number; disabled?: boolean }) {
  return (
    <label className="check-limit">
      <span>{label}</span>
      <span className="check-input"><input className="input" type="number" min={min} step={step} disabled={disabled} value={value} onChange={e => onChange(Number(e.target.value))} /><span className="dim">{unit}</span></span>
    </label>
  )
}

export function DDoSSettings({ platformAdmin }: { platformAdmin: boolean }) {
  usePageTitle('DDoS protection')
  const queryClient = useQueryClient()
  const detection = useQuery({ queryKey: ['ddos'], queryFn: () => api.get<{ settings: Detection }>('/ddos') })
  const mitigation = useQuery({ queryKey: ['ddos-mitigation'], queryFn: () => api.get<{ settings: Blackholing; peers: { enabled: boolean; established: boolean }[] }>('/ddos/mitigation') })
  const system = useQuery({ queryKey: ['system-config'], queryFn: () => api.get<SystemConfig>('/platform/config'), enabled: platformAdmin, refetchInterval: 5_000 })

  const [draft, setDraft] = useState<Detection | null>(null)
  useEffect(() => { if (detection.data) setDraft(detection.data.settings) }, [detection.data])
  const saved = detection.data?.settings
  const dirty = !!draft && !!saved && JSON.stringify(draft) !== JSON.stringify(saved)

  const save = useMutation({
    mutationFn: (next: Detection) => api.put('/ddos/settings', next),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ddos'] }),
  })
  // A switch takes effect at once; numbers wait for Save, so a half-typed limit isn't used.
  const flip = (change: Partial<Detection>) => {
    if (!saved || !draft) return
    setDraft({ ...draft, ...change })
    save.mutate({ ...saved, ...change })
  }
  const setMode = useMutation({
    mutationFn: (mode: Blackholing['mode']) => api.put('/ddos/mitigation/settings', { ...mitigation.data!.settings, mode }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ddos-mitigation'] }),
  })
  const [listen, setListen] = useState<{ port: number; address: string } | null>(null)
  useEffect(() => { if (system.data && !listen) setListen({ port: system.data.listeners.flow_port, address: system.data.listeners.listen_address }) }, [system.data, listen])
  const setFlows = useMutation({
    mutationFn: (change: { flow_enabled?: boolean; flow_port?: number; listen_address?: string }) => api.put('/platform/config/listeners', { ...system.data!.listeners, ...change }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['system-config'] }),
  })

  if (detection.isError) return <div className="notice" role="alert">{detection.error.message}</div>
  if (!draft || !saved) return <p role="status" className="loading">Loading…</p>
  const off = !saved.enabled
  const flows = system.data?.status?.flows
  const flowsOn = system.data?.listeners.flow_enabled ?? false
  const mode = mitigation.data?.settings.mode ?? 'off'
  const routers = mitigation.data?.peers ?? []
  return (
    <>
      <div className="head"><h1>DDoS protection<span className="sub">Turn each part on or off, and set what counts as an attack. Attacks show under <Link to="/ddos">Alerts, DDoS attacks</Link>.</span></h1></div>
      <div className="form settings-form">
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        {setMode.isError && <div className="flash" role="alert">{setMode.error.message}</div>}
        {setFlows.isError && <div className="flash" role="alert">{setFlows.error.message}</div>}

        <Card title="Detection">
          <ul className="check-list">
            <Rule on={saved.enabled} onChange={enabled => flip({ enabled })} name="Watch for DDoS attacks" text={`${brandName()} looks at the flows your routers send, once a minute, and raises a "DDoS attack" alert. Off stops all of it, for this organization.`} />
          </ul>
        </Card>

        <Card title="What counts as an attack">
          <p className="dim">Each rule works by itself. An address is under attack when one of them is over its minimum and also many times what is usual for that address.</p>
          <ul className="check-list ddos-rules">
            <Rule on={saved.enabled} fixed name="A lot of traffic to one address" text="Packets or bits a second, from any number of senders. The classic flood.">
              <Limit label="Packets a second" unit="pps" min={100} disabled={off} value={draft.min_pps} onChange={min_pps => setDraft({ ...draft, min_pps })} />
              <Limit label="Traffic" unit="Mbps" min={1} disabled={off} value={draft.min_mbps} onChange={min_mbps => setDraft({ ...draft, min_mbps })} />
            </Rule>
            <Rule on={saved.min_sources > 0} disabled={off} onChange={on => flip({ min_sources: on ? 300 : 0 })} name="Many different outside addresses reaching one of yours" text="Thousands of senders with a little traffic each: a botnet. Found even when the traffic itself is small. Only addresses outside your networks count.">
              {saved.min_sources > 0 && <Limit label="Different addresses in a minute" unit="addresses" min={10} disabled={off} value={draft.min_sources} onChange={min_sources => setDraft({ ...draft, min_sources })} />}
            </Rule>
            <Rule on={saved.min_syn_pps > 0} disabled={off} onChange={on => flip({ min_syn_pps: on ? 2000 : 0 })} name="Many new connections to one address" text="Connection attempts (TCP SYN) a second: a SYN flood, or a flood of requests to a service.">
              {saved.min_syn_pps > 0 && <Limit label="New connections a second" unit="a second" min={10} disabled={off} value={draft.min_syn_pps} onChange={min_syn_pps => setDraft({ ...draft, min_syn_pps })} />}
            </Rule>
            <Rule on={saved.watch_ports} disabled={off} onChange={watch_ports => flip({ watch_ports })} name="A sudden surge on a port, over SNMP" text="Needs no flows, but can't name the address under attack. A jump within minutes together with a change in packet size. A port that was about this busy around the same time on three of the last seven days isn't reported: that is its working day starting, not an attack." />
          </ul>
          <div className="row even" style={{ marginTop: 12 }}>
            <label className="field">Times the usual level <span className="hint">For every rule. Lower catches smaller attacks, but may report busy moments.</span>
              <input className="input" type="number" min={1.5} max={100} step={0.5} disabled={off} value={draft.factor} onChange={e => setDraft({ ...draft, factor: Number(e.target.value) })} /></label>
          </div>
          <label className="field">Your networks <span className="hint">One prefix a line. Only traffic to these is judged, and only senders outside them count as outside. Blackholing needs them. Empty watches every destination.</span>
            <textarea className="input mono" rows={4} spellCheck={false} disabled={off} value={draft.networks} onChange={e => setDraft({ ...draft, networks: e.target.value })} placeholder={'203.0.113.0/24\n2001:db8::/32'} /></label>
          <div className="form-actions">
            <button type="button" className="btn primary" disabled={!dirty || save.isPending} onClick={() => save.mutate(draft)}>{save.isPending ? 'Saving…' : 'Save limits'}</button>
            {dirty && <button type="button" className="btn" onClick={() => setDraft(saved)}>Discard</button>}
            {save.isSuccess && !dirty && <span className="saved" role="status">Saved</span>}
          </div>
        </Card>

        <Card title="Flows from your routers">
          {platformAdmin && system.data && listen ? (
            <>
              <ul className="check-list">
                <Rule on={flowsOn} disabled={flows?.fixed || setFlows.isPending} onChange={flow_enabled => setFlows.mutate({ flow_enabled })} name="Receive flows" text="sFlow, NetFlow v5 and v9, and IPFIX, all on one UDP port. Only flows from the addresses of your monitored devices are used.">
                  <span className="check-limit">{flows?.fixed ? <Status kind="warning">Set in the config file</Status> : flows?.error ? <Status kind="critical">Problem</Status> : flows?.listening ? <Status kind="good">Listening on port {flows.port}</Status> : <Status kind="off">Off</Status>}</span>
                </Rule>
              </ul>
              {flows?.error && <p className="config-error" role="alert">{flows.error}</p>}
              {!flows?.fixed && (
                <div className="row even" style={{ marginTop: 10 }}>
                  <label className="field">UDP port<input className="input" type="number" min={1} max={65535} value={listen.port} onChange={e => setListen({ ...listen, port: Number(e.target.value) })} /></label>
                  <label className="field">Listen on address <span className="hint">A private address keeps it off the internet. It is shared with the syslog and trap listeners.</span><input className="input mono" spellCheck={false} value={listen.address} onChange={e => setListen({ ...listen, address: e.target.value })} placeholder="All addresses" /></label>
                </div>
              )}
              {!flows?.fixed && (listen.port !== system.data.listeners.flow_port || listen.address !== system.data.listeners.listen_address) && (
                <div className="form-actions"><button type="button" className="btn primary" disabled={setFlows.isPending} onClick={() => setFlows.mutate({ flow_port: listen.port, listen_address: listen.address })}>Save</button></div>
              )}
              <p className="dim">Then set each router to send its flows to this server on that port. Without flows, only the port rule above can work.</p>
            </>
          ) : <p className="dim">Receiving flows is turned on and off by the installation's administrator, under Settings, System. Without flows, only the port rule above can work.</p>}
        </Card>

        <Card title="Blackholing">
          <p className="dim">What to do about an attack on one of your addresses, beyond the alert: tell your routers over BGP to drop all traffic to it for a while.</p>
          <fieldset className="rule-action" disabled={!mitigation.data || setMode.isPending}>
            <legend className="sr-label">Blackholing</legend>
            {([['off', 'Off', 'Attacks are reported, and nothing is announced to your routers.'], ['manual', 'Offer it, and a person decides', 'The attack shows with a button. Nothing happens until someone presses it.'], ['auto', 'Blackhole it at once', 'Fastest, with nobody asked. Only single addresses in your networks, for a limited time.']] as const).map(([value, title, text]) => (
              <label key={value} className={mode === value ? 'rule-choice on' : 'rule-choice'}>
                <input type="radio" name="blackholing-mode" checked={mode === value} onChange={() => setMode.mutate(value)} />
                <span className="rule-choice-title">{title}</span>
                <span className="rule-choice-text">{text}</span>
              </label>
            ))}
          </fieldset>
          <p className="dim">{routers.length === 0 ? 'No router is set up to announce to yet.' : `${routers.filter(r => r.established).length} of ${routers.length} ${routers.length === 1 ? 'router is' : 'routers are'} connected.`} Routers, the time limit and protected addresses are on the <Link to="/ddos">DDoS attacks</Link> page.</p>
        </Card>
      </div>
    </>
  )
}
