import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Pause, Pencil, Play, Plus, Route, RotateCw, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { Sparkline } from '../charts/Sparkline'
import { UPlotChart } from '../charts/UPlotChart'
import { DataTable } from '../components/DataTable'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { RangeResult, TraceDetail, TraceHop, TraceList, TraceOnce, TraceTarget } from '../lib/types'
import { Drawer } from '../components/Drawer'
import { brandName } from '../lib/brand'

const SPANS = [['', 'Last 60 samples'], ['5m', '5 min'], ['1h', '1 hour'], ['6h', '6 hours'], ['24h', '24 hours'], ['7d', '7 days'], ['30d', '30 days']] as const
const INTERVALS = [[5, 'Every 5 seconds'], [10, 'Every 10 seconds'], [30, 'Every 30 seconds'], [60, 'Every minute'], [300, 'Every 5 minutes']] as const
const STATE = {
  waiting: { kind: 'off', label: 'Collecting' },
  ok: { kind: 'good', label: 'Healthy' },
  latency: { kind: 'warning', label: 'High latency' },
  loss: { kind: 'serious', label: 'Packet loss' },
  unreachable: { kind: 'critical', label: 'Unreachable' },
  loop: { kind: 'critical', label: 'Routing loop' },
  error: { kind: 'critical', label: 'Can\'t trace' },
} as const

const errorText = (error: unknown) => (error instanceof Error ? error.message : 'That didn\'t work.')
const ms = (v: number | null | undefined) => (v == null ? '–' : v >= 100 ? `${v.toFixed(0)} ms` : `${v.toFixed(1)} ms`)
const percent = (v: number) => `${v < 10 && v > 0 ? v.toFixed(1) : v.toFixed(0)}%`

function PathForm({ target, startHost, onClose }: { target?: TraceTarget; startHost?: string; onClose: (id?: string) => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(target?.name ?? '')
  const [host, setHost] = useState(target?.host ?? startHost ?? '')
  const [method, setMethod] = useState(target?.method ?? 'icmp')
  const [port, setPort] = useState(target?.port ?? 443)
  const [interval, setIntervalSeconds] = useState(target?.interval_s ?? 10)
  const [lossWarn, setLossWarn] = useState(target?.loss_warn ?? 5)
  const [latencyWarn, setLatencyWarn] = useState(target?.latency_warn ?? 0)
  const save = useMutation({
    mutationFn: async () => {
      const body = { name, host, method, port, interval_s: interval, max_hops: target?.max_hops ?? 30, loss_warn: lossWarn, latency_warn: latencyWarn, enabled: target?.enabled ?? true }
      if (target) { await api.put(`/traces/${target.id}`, body); return target.id }
      return (await api.post<{ id: string }>('/traces', body)).id
    },
    onSuccess: id => { queryClient.invalidateQueries({ queryKey: ['traces'] }); onClose(id) },
  })
  return (
    <Drawer wide open onClose={() => onClose()} onSubmit={() => save.mutate()} title={target ? target.name : 'Monitor a path'}
      sub={`${brandName()} traces to it continually and shows where trouble starts.`}
      footer={<><button className="btn primary" disabled={save.isPending}>{target ? 'Save changes' : 'Start monitoring'}</button><button type="button" className="btn" onClick={() => onClose()}>Cancel</button></>}>
      {save.isError && <div className="notice" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-fields">
        <label className="ipam-field"><span>Trace to</span><input className="input mono" required autoFocus={!target} placeholder="8.8.8.8 or example.com" value={host} onChange={e => setHost(e.target.value)} /></label>
        <label className="ipam-field"><span>Name</span><input className="input" placeholder="The same as the address" value={name} onChange={e => setName(e.target.value)} /></label>
        <label className="ipam-field"><span>Packet type</span>
          <select className="input" value={method} onChange={e => setMethod(e.target.value)}>
            <option value="icmp">ICMP (ping)</option><option value="udp">UDP</option><option value="tcp">TCP</option>
          </select>
          <small className="dim">{method === 'tcp' ? 'Connects to the port below. Use it when firewalls block ping.' : method === 'udp' ? 'Like Unix traceroute.' : 'Works for most destinations.'}</small>
        </label>
        {method === 'tcp' && <label className="ipam-field"><span>TCP port</span><input className="input" type="number" min={1} max={65535} value={port} onChange={e => setPort(Number(e.target.value))} /></label>}
        <label className="ipam-field"><span>How often</span>
          <select className="input" value={interval} onChange={e => setIntervalSeconds(Number(e.target.value))}>{INTERVALS.map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select>
        </label>
        <label className="ipam-field"><span>Warn at loss (%)</span><input className="input" type="number" min={0} max={100} step="any" value={lossWarn} onChange={e => setLossWarn(Number(e.target.value))} /></label>
        <label className="ipam-field"><span>Warn at latency (ms)</span><input className="input" type="number" min={0} step="any" value={latencyWarn} onChange={e => setLatencyWarn(Number(e.target.value))} /><small className="dim">0 turns it off.</small></label>
      </div>
    </Drawer>
  )
}

// Each hop as a row, with its range of latency drawn on one scale, so the slow hop stands out.
function HopTable({ hops, ignored, trouble, selected, onSelect, lossWarn }: { hops: TraceHop[]; ignored: number[]; trouble: number; selected?: number; onSelect?: (hop: number) => void; lossWarn: number }) {
  const scale = Math.max(1, ...hops.map(h => h.max_ms ?? 0))
  const place = (v: number) => `${Math.min(100, (v / scale) * 100)}%`
  return (
    <div className="tbl"><table className="path-table">
      <thead><tr><th className="num">Hop</th><th className="num">Loss</th><th>Address</th><th>Name</th><th className="num">Average</th><th className="num">Best</th><th className="num">Latest</th><th className="num">Worst</th><th className="path-graph">Latency, 0 to {ms(scale)}</th></tr></thead>
      <tbody>
        {hops.map(h => {
          const lossy = h.loss >= Math.max(lossWarn, 1) && !ignored.includes(h.hop)
          return (
            <tr key={h.hop} className={`${selected === h.hop ? 'path-selected' : ''}${trouble === h.hop ? ' path-trouble' : ''}`}>
              <td className="num">{onSelect ? <button type="button" className="ipam-link" aria-pressed={selected === h.hop} aria-label={`Graph hop ${h.hop}`} onClick={() => onSelect(h.hop)}>{h.hop}</button> : h.hop}</td>
              <td className={`num${lossy ? ' path-loss' : ''}`} title={ignored.includes(h.hop) ? 'Later hops don\'t lose anything, so this router is only ignoring probes.' : undefined}>{h.sent ? percent(h.loss) : '–'}{ignored.includes(h.hop) && <span className="dim"> ignored</span>}</td>
              <td className="mono nw">{h.ip || <span className="dim">No answer</span>}</td>
              <td className="path-name" title={h.name}>{h.name || <span className="dim">–</span>}</td>
              <td className="num nw"><strong>{ms(h.avg_ms)}</strong></td>
              <td className="num nw dim">{ms(h.min_ms)}</td>
              <td className="num nw dim">{ms(h.last_ms)}</td>
              <td className="num nw dim">{ms(h.max_ms)}</td>
              <td className="path-graph">
                {h.avg_ms != null && h.min_ms != null && h.max_ms != null && (
                  <div className="path-bar" role="img" aria-label={`Best ${ms(h.min_ms)}, average ${ms(h.avg_ms)}, worst ${ms(h.max_ms)}`}>
                    <i className="path-range" style={{ left: place(h.min_ms), width: `max(2px, calc(${place(h.max_ms)} - ${place(h.min_ms)}))` }} />
                    <i className="path-avg" style={{ left: place(h.avg_ms) }} />
                  </div>
                )}
              </td>
            </tr>
          )
        })}
      </tbody>
    </table></div>
  )
}

function Callout({ state, text, label }: { state: keyof typeof STATE; text: string; label?: string }) {
  const s = STATE[state] ?? STATE.waiting
  return <div className={`path-callout ${s.kind}`} role="status"><Status kind={s.kind}>{label ?? s.label}</Status><span>{text}</span></div>
}

function QuickTrace({ canWrite, onMonitor }: { canWrite: boolean; onMonitor: (host: string) => void }) {
  const [host, setHost] = useState('')
  const [method, setMethod] = useState('icmp')
  const run = useMutation({ mutationFn: () => api.post<TraceOnce>('/traces/once', { host, method, loss_warn: 5 }) })
  if (!canWrite) return null
  return (
    <section className="card ipam-section">
      <h2 className="panel-title">Trace once</h2>
      <form className="ipam-inline" onSubmit={e => { e.preventDefault(); run.mutate() }}>
        <label className="ipam-field"><span>Trace to</span><input className="input mono" required placeholder="8.8.8.8 or example.com" value={host} onChange={e => setHost(e.target.value)} /></label>
        <label className="ipam-field"><span>Packet type</span><select className="input" value={method} onChange={e => setMethod(e.target.value)}><option value="icmp">ICMP</option><option value="udp">UDP</option><option value="tcp">TCP (port 443)</option></select></label>
        <button className="btn primary" disabled={run.isPending}><Route size={15} aria-hidden="true" /> {run.isPending ? 'Tracing…' : 'Trace'}</button>
      </form>
      {run.isError && <div className="notice path-gap" role="alert">{errorText(run.error)}</div>}
      {run.data && (
        <div className="path-gap">
          <p className="dim">{run.data.address}: {run.data.diagnosis.summary}</p>
          <HopTable hops={run.data.hops} ignored={run.data.diagnosis.ignored} trouble={run.data.diagnosis.hop} lossWarn={5} />
          <div className="ipam-buttons path-gap"><button type="button" className="btn small" onClick={() => onMonitor(host)}><Plus size={13} aria-hidden="true" /> Monitor this path</button></div>
        </div>
      )}
    </section>
  )
}

export function Paths({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Path monitor')
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const start = params.get('host') ?? ''
  const [adding, setAdding] = useState(Boolean(start))
  const [formHost, setFormHost] = useState(start)
  const list = useQuery({ queryKey: ['traces', 'list'], queryFn: () => api.get<TraceList>('/traces'), refetchInterval: 15_000 })
  const targets = list.data?.targets ?? []
  // From its first sample, so that a new path's line isn't squeezed against one edge of an empty hour.
  const spark = (id: string): RangeResult | undefined => {
    const values = list.data?.latency[id]
    if (!values) return undefined
    const start = Math.max(0, values.findIndex(v => v != null))
    return { times: (list.data?.times ?? []).slice(start), series: [{ name: 'Latency', values: values.slice(start) }] }
  }
  const worst = targets.filter(t => t.state === 'loss' || t.state === 'unreachable' || t.state === 'loop' || t.state === 'error' || t.state === 'latency').length
  return (
    <>
      <div className="head">
        <h1>Path monitor<span className="sub">{targets.length ? `${count(targets.length)} ${targets.length === 1 ? 'path' : 'paths'}, ${worst ? `${count(worst)} with a problem` : 'all healthy'}. Traced from this server, hop by hop.` : 'See which hop along a route adds delay or loses packets, over time.'}</span></h1>
        {canWrite && <div className="ipam-buttons"><button type="button" className="btn primary" onClick={() => { setFormHost(''); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Monitor a path</button></div>}
      </div>
      {adding && <PathForm key={formHost} startHost={formHost} onClose={id => { setAdding(false); if (start) setParams({}, { replace: true }); if (id) navigate(`/paths/${id}`) }} />}
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {list.isPending ? <p role="status" className="loading">Loading…</p> : targets.length === 0 ? (
        <div className="card empty"><h2>No paths yet</h2><p>Add a destination your customers rely on, such as an upstream, a DNS server or a website. {brandName()} will trace to it continually and show where trouble starts.</p></div>
      ) : (
        <section className="card">
          <DataTable id="paths" exportName="paths" rows={targets} rowKey={t => t.id} rowClass={() => 'row-link'} defaultSort="status" columns={[
            { key: 'name', label: 'Path', fixed: true, nowrap: true, value: t => t.name, render: t => <Link to={`/paths/${t.id}`}>{t.name}</Link> },
            { key: 'status', label: 'Status', nowrap: true, value: t => (t.enabled ? (STATE[t.state] ?? STATE.waiting).label : 'Paused'), sortBy: t => (t.enabled ? (STATE[t.state] ?? STATE.waiting).label.replace('Healthy', 'zHealthy') : 'zzPaused'), render: t => (t.enabled ? <Status kind={(STATE[t.state] ?? STATE.waiting).kind}>{(STATE[t.state] ?? STATE.waiting).label}</Status> : <Status kind="off">Paused</Status>) },
            { key: 'host', label: 'Trace to', nowrap: true, className: 'mono', value: t => t.host },
            { key: 'exit', label: 'Leaves through', nowrap: true, value: t => t.exit_device ?? '', render: t => (t.exit_device_id ? <Link to={`/devices/${t.exit_device_id}`}>{t.exit_device}</Link> : <span className="dim">–</span>) },
            { key: 'packet', label: 'Packet', nowrap: true, value: t => `${t.method.toUpperCase()}${t.method === 'tcp' ? ` ${t.port}` : ''}`, render: t => <span className="dim">{t.method.toUpperCase()}{t.method === 'tcp' ? ` ${t.port}` : ''}</span> },
            { key: 'hops', label: 'Hops', num: true, value: t => t.hops, render: t => count(t.hops) },
            { key: 'latest', label: 'Latest', num: true, nowrap: true, value: t => t.final_ms, render: t => ms(t.final_ms) },
            { key: 'average', label: 'Average', num: true, nowrap: true, value: t => t.final_avg_ms, render: t => <strong>{ms(t.final_avg_ms)}</strong> },
            { key: 'loss', label: 'Loss', num: true, value: t => t.final_loss, render: t => <span className={t.final_loss >= Math.max(t.loss_warn, 1) ? 'path-loss' : undefined}>{t.samples ? percent(t.final_loss) : '–'}</span> },
            { key: 'spark', label: 'Latency, last hour', className: 'path-spark', render: t => <Sparkline data={spark(t.id)} label={`Latency to ${t.name} over the last hour`} /> },
            { key: 'last', label: 'Last trace', nowrap: true, value: t => t.last_run_at, render: t => <span className="dim">{t.last_run_at ? ago(t.last_run_at) : 'Not yet'}</span> },
          ]} />
        </section>
      )}
      <QuickTrace canWrite={canWrite} onMonitor={host => { setFormHost(host); setAdding(true); window.scrollTo({ top: 0, behavior: 'smooth' }) }} />
    </>
  )
}

export function PathDetail({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [span, setSpan] = useState('')
  const [picked, setPicked] = useState<number | null>(null)
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const detail = useQuery({ queryKey: ['traces', 'detail', id, span], queryFn: () => api.get<TraceDetail>(`/traces/${id}${span ? `?range=${span}` : ''}`), refetchInterval: span ? 60_000 : 5_000, placeholderData: previous => previous })
  const target = detail.data?.target
  const hops = detail.data?.hops ?? []
  usePageTitle(target?.name ?? 'Path')
  const hop = picked ?? hops[hops.length - 1]?.hop
  const graphSpan = span || '1h'
  const series = useQuery({
    queryKey: ['traces', 'series', id, hop, graphSpan],
    queryFn: () => api.get<RangeResult>(`/traces/${id}/series?hop=${hop}&range=${graphSpan}`),
    enabled: hop != null,
    refetchInterval: 30_000,
    placeholderData: previous => previous,
  })
  const run = useMutation({ mutationFn: () => api.post(`/traces/${id}/run`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['traces'] }) })
  const pause = useMutation({
    mutationFn: () => api.put(`/traces/${id}`, { ...target, enabled: !target?.enabled }),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['traces'] }),
  })
  const remove = useMutation({ mutationFn: () => api.delete(`/traces/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['traces'] }); navigate('/paths') } })
  if (detail.isPending) return <p role="status" className="loading">Loading…</p>
  if (detail.isError) return <div className="notice" role="alert">{detail.error.message}</div>
  if (!target || !detail.data) return null
  const { diagnosis, changes, notice } = detail.data
  const latency: RangeResult | undefined = series.data && { times: series.data.times, series: series.data.series.filter(s => s.name !== 'Packet loss') }
  const loss: RangeResult | undefined = series.data && { times: series.data.times, series: series.data.series.filter(s => s.name === 'Packet loss') }
  const chosen = hops.find(h => h.hop === hop)
  const exportHops = () => {
    const safe = (text: string) => (/^[=+\-@\t\r]/.test(text) ? `'${text}` : text)
    const rows = [['hop', 'loss_percent', 'address', 'name', 'avg_ms', 'min_ms', 'last_ms', 'max_ms', 'sent', 'lost'], ...hops.map(h => [h.hop, h.loss.toFixed(2), h.ip, safe(h.name), h.avg_ms ?? '', h.min_ms ?? '', h.last_ms ?? '', h.max_ms ?? '', h.sent, h.lost])]
    const url = URL.createObjectURL(new Blob([rows.map(row => row.map(cell => `"${String(cell).replaceAll('"', '""')}"`).join(',')).join('\n')], { type: 'text/csv' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `nocone-path-${target.name.replace(/[^\w.-]+/g, '_')}.csv`
    link.click()
    URL.revokeObjectURL(url)
  }
  return (
    <>
      <div className="head">
        <h1>{target.name}<span className="sub">{target.host}{target.address && target.address !== target.host ? ` (${target.address})` : ''}, {target.method.toUpperCase()}{target.method === 'tcp' ? ` port ${target.port}` : ''}, every {target.interval_s} seconds{target.last_run_at ? `, last traced ${ago(target.last_run_at)}` : ''}{target.exit_device_id && <>, leaves your network through <Link to={`/devices/${target.exit_device_id}`}>{target.exit_device}</Link></>}</span></h1>
        <div className="ipam-buttons">
          <button type="button" className="btn" onClick={exportHops}><Download size={15} aria-hidden="true" /> Export</button>
          {canWrite && <button type="button" className="btn" disabled={run.isPending || !target.enabled} onClick={() => run.mutate()}><RotateCw size={14} aria-hidden="true" /> Trace now</button>}
          {canWrite && <button type="button" className="btn" disabled={pause.isPending} onClick={() => pause.mutate()}>{target.enabled ? <Pause size={14} aria-hidden="true" /> : <Play size={14} aria-hidden="true" />} {target.enabled ? 'Pause' : 'Resume'}</button>}
          {canWrite && <button type="button" className="btn" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button>}
          {canWrite && <button type="button" className="btn danger" onClick={() => setConfirming(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button>}
        </div>
      </div>
      {editing && <PathForm target={target} onClose={() => setEditing(false)} />}
      {pause.isError && <div className="notice" role="alert">{errorText(pause.error)}</div>}
      {notice && <div className="notice" role="status">{notice}</div>}
      {target.last_error ? <Callout state="error" text={target.last_error} /> : target.enabled ? <Callout state={diagnosis.state as keyof typeof STATE} text={diagnosis.summary} /> : <Callout state="waiting" label="Paused" text="Not being traced. What's below is from before it was paused." />}
      <section className="card ipam-section">
        <div className="ipam-map-head">
          <h2 className="panel-title">Route, hop by hop</h2>
          <div className="range" role="group" aria-label="Measure over">
            {SPANS.map(([value, label]) => <button type="button" key={value} className="btn small" aria-pressed={span === value} onClick={() => setSpan(value)}>{label}</button>)}
          </div>
        </div>
        {hops.length === 0 ? <p className="dim">Waiting for the first trace.</p> : <HopTable hops={hops} ignored={diagnosis.ignored} trouble={diagnosis.hop} selected={hop} onSelect={setPicked} lossWarn={target.loss_warn} />}
        {hops.length > 0 && <p className="dim path-gap">Choose a hop number to graph it. Loss only matters if it carries on to the destination.</p>}
      </section>
      {hop != null && (
        <div className="grid ipam-section">
          <section className="card s8">
            <h2 className="panel-title">Latency at hop {hop}{chosen?.ip ? `, ${chosen.ip}` : ''}, {SPANS.find(([value]) => value === graphSpan)?.[1]}</h2>
            <div className="chart"><UPlotChart data={latency} colors={['--series-1', '--series-2']} fmt={ms} label={`Latency at hop ${hop} over time`} history={{ src: `/traces/${id}/series?hop=${hop}`, unit: 'ms', pick: ['Average latency', 'Worst latency'] }} /></div>
          </section>
          <section className="card s4">
            <h2 className="panel-title">Packet loss at hop {hop}</h2>
            <div className="chart"><UPlotChart data={loss} colors={['--critical']} fmt={v => percent(v)} yMax={100} area bare label={`Packet loss at hop ${hop} over time`} history={{ src: `/traces/${id}/series?hop=${hop}`, unit: 'percent', pick: ['Packet loss'], yMax: 100, area: true }} /></div>
          </section>
        </div>
      )}
      <section className="card ipam-section">
        <h2 className="panel-title">Route changes</h2>
        {changes.length === 0 ? <p className="dim">The route hasn't changed since monitoring began. A change is noted once the new route has held for a few traces.</p> : (
          <ul className="events">
            {changes.map(c => {
              const differs = c.now.flatMap((ip, i) => (ip !== c.was[i] && ip !== '*' ? [`hop ${i + 1}: ${c.was[i] ?? 'none'} to ${ip}`] : []))
              return <li key={c.at}><Status kind="warning"><span className="sr-label">Changed</span></Status><span className="mono">{differs.join(', ') || `${c.was.length} hops to ${c.now.length} hops`}</span><time dateTime={c.at} title={new Date(c.at).toLocaleString()}>{ago(c.at)}</time></li>
            })}
          </ul>
        )}
      </section>
      <Confirm open={confirming} title={`Stop monitoring ${target.name}?`} body="This removes the path and its route changes. Its graphs stop being available." confirm="Delete" onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} busy={remove.isPending} />
    </>
  )
}
