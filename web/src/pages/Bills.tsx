import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { UPlotChart } from '../charts/UPlotChart'
import { Drawer } from '../components/Drawer'
import { Confirm, Meter, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { bits, count } from '../lib/format'
import { dataSize } from '../lib/ports'
import type { Bill, BillPeriod, Device, Port, RangeResult } from '../lib/types'

const day = (at: string) => new Date(at).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric', timeZone: 'UTC' })
const percentText = (v: number) => `${v.toFixed(v >= 10 ? 0 : 1)}%`
const KIND_LABEL = { cdr: 'CDR / 95th', quota: 'Transfer quota' }
const allowed = (b: Pick<Bill, 'kind' | 'commit_bps' | 'quota_bytes'>) => (b.kind === 'cdr' ? bits(b.commit_bps) : dataSize(b.quota_bytes))
const used = (b: Bill) => (b.kind === 'cdr' ? bits(b.usage.rate_95_bps) : dataSize(b.usage.in_bytes + b.usage.out_bytes))
const over = (b: Pick<Bill, 'kind' | 'over_bps' | 'over_bytes'>) => (b.kind === 'cdr' ? (b.over_bps > 0 ? bits(b.over_bps) : '') : (b.over_bytes > 0 ? dataSize(b.over_bytes) : ''))
const coverage = (samples: number, expected: number) => (expected > 0 ? Math.min(100, (samples / expected) * 100) : 100)

export function Bills({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Traffic accounting')
  const bills = useQuery({ queryKey: ['bills'], queryFn: () => api.get<Bill[]>('/bills'), refetchInterval: 60_000 })
  return (
    <>
      <div className="head">
        <h1>Traffic accounting<span className="sub">What each customer's ports moved this billing period</span></h1>
        {canWrite && <Link className="btn primary" to="/bills/new">Add bill</Link>}
      </div>
      <section className="panel">
        {bills.isError && <div className="notice" role="alert">{bills.error.message}</div>}
        {bills.isPending && <p role="status" className="loading">Loading…</p>}
        {bills.data?.length === 0 && <p className="dim">No bills yet. A bill measures one or more ports against a committed rate or a transfer quota. {canWrite && <>You can also start one from a port's page.</>}</p>}
        {!!bills.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Bill</th><th>Customer</th><th>Type</th><th className="num">Allowed</th><th className="num">Used</th><th /><th className="num">Over</th><th className="num">Ports</th><th>Period</th></tr></thead>
              <tbody>
                {bills.data.map(b => (
                  <tr key={b.id}>
                    <td className="nw"><Link to={`/bills/${b.id}`}><strong>{b.name}</strong></Link></td>
                    <td className="dim">{b.customer_id || '–'}</td>
                    <td className="nw">{KIND_LABEL[b.kind]}</td>
                    <td className="num nw">{allowed(b)}</td>
                    <td className="num nw">{used(b)}</td>
                    <td style={{ width: 150 }}><div className="bill-used"><Meter percent={Math.min(b.used_percent, 100)} /><small>{percentText(b.used_percent)}</small></div></td>
                    <td className={`num nw${over(b) ? ' bill-over' : ''}`}>{over(b) || '–'}</td>
                    <td className="num">{count(b.port_ids.length)}</td>
                    <td className="nw dim">{day(b.period_start)} to {day(b.period_end)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  )
}

const RATE_UNITS = { Kbps: 1e3, Mbps: 1e6, Gbps: 1e9 }
const SIZE_UNITS = { MB: 1e6, GB: 1e9, TB: 1e12 }

function best<T extends Record<string, number>>(value: number, units: T): [string, keyof T & string] {
  const names = Object.keys(units) as (keyof T & string)[]
  const chosen = [...names].reverse().find(name => value >= units[name] && Number.isInteger(value / units[name])) ?? names[names.length - 1]
  return [String(value / units[chosen]), chosen]
}

// One device and one port, chosen together.
function PortPicker({ devices, value, onChange, onRemove }: { devices: Device[]; value: { device: string; port: string }; onChange: (next: { device: string; port: string }) => void; onRemove: () => void }) {
  const ports = useQuery({ queryKey: ['device-ports', value.device], enabled: !!value.device, queryFn: () => api.get<Port[]>(`/devices/${value.device}/ports`) })
  const list = [...(ports.data ?? [])].sort((a, b) => a.if_index - b.if_index)
  return (
    <div className="bill-port-row">
      <select className="input" aria-label="Device" required value={value.device} onChange={e => onChange({ device: e.target.value, port: '' })}>
        <option value="">Choose a device…</option>
        {devices.map(d => <option key={d.id} value={d.id}>{d.display_name || d.sys_name || d.host}</option>)}
      </select>
      <select className="input" aria-label="Port" required value={value.port} disabled={!value.device} onChange={e => onChange({ ...value, port: e.target.value })}>
        <option value="">Choose a port…</option>
        {list.map(p => <option key={p.id} value={p.id}>{p.name}{p.alias ? ` (${p.alias})` : ''}</option>)}
      </select>
      <button type="button" className="btn small danger" aria-label="Remove this port" onClick={onRemove}><Trash2 size={14} aria-hidden="true" /></button>
    </div>
  )
}

export function BillForm() {
  const { id } = useParams()
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  usePageTitle(id ? 'Edit bill' : 'Add bill')
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices?limit=5000') })
  const existing = useQuery({ queryKey: ['bill', id], enabled: !!id, queryFn: () => api.get<{ bill: Bill; periods: BillPeriod[] }>(`/bills/${id}`) })
  const [name, setName] = useState('')
  const [kind, setKind] = useState<'cdr' | 'quota'>('cdr')
  const [basis, setBasis] = useState<'max' | 'sum'>('max')
  const [rate, setRate] = useState('')
  const [rateUnit, setRateUnit] = useState<keyof typeof RATE_UNITS>('Mbps')
  const [size, setSize] = useState('')
  const [sizeUnit, setSizeUnit] = useState<keyof typeof SIZE_UNITS>('GB')
  const [billingDay, setBillingDay] = useState('1')
  const [customer, setCustomer] = useState('')
  const [reference, setReference] = useState('')
  const [notes, setNotes] = useState('')
  const [ports, setPorts] = useState<{ device: string; port: string }[]>(() => (params.get('port') ? [{ device: params.get('device') ?? '', port: params.get('port') ?? '' }] : [{ device: '', port: '' }]))
  const [error, setError] = useState('')
  const bill = existing.data?.bill
  useEffect(() => {
    if (!bill) return
    setName(bill.name); setKind(bill.kind); setBasis(bill.basis); setBillingDay(String(bill.billing_day)); setCustomer(bill.customer_id); setReference(bill.reference); setNotes(bill.notes)
    if (bill.kind === 'cdr') { const [v, u] = best(bill.commit_bps, RATE_UNITS); setRate(v); setRateUnit(u as keyof typeof RATE_UNITS) }
    else { const [v, u] = best(bill.quota_bytes, SIZE_UNITS); setSize(v); setSizeUnit(u as keyof typeof SIZE_UNITS) }
    setPorts((bill.ports ?? []).filter(p => !p.removed).map(p => ({ device: p.device_id, port: p.id })))
  }, [bill])
  const save = useMutation({
    mutationFn: () => {
      const body = { name, kind, basis, commit_bps: kind === 'cdr' ? Math.round(Number(rate) * RATE_UNITS[rateUnit]) : 0, quota_bytes: kind === 'quota' ? Math.round(Number(size) * SIZE_UNITS[sizeUnit]) : 0, billing_day: Number(billingDay), customer_id: customer, reference, notes, port_ids: ports.map(p => p.port) }
      return id ? api.put(`/bills/${id}`, body) : api.post<{ id: string }>('/bills', body)
    },
    onSuccess: result => {
      queryClient.invalidateQueries({ queryKey: ['bills'] })
      queryClient.invalidateQueries({ queryKey: ['bill', id] })
      const created = result as { id: string } | undefined
      navigate(`/bills/${id ?? created?.id}`)
    },
    onError: e => setError(e.message),
  })
  const close = () => navigate(id ? `/bills/${id}` : '/bills')
  const loading = !!id && existing.isPending
  return (
    <Drawer wide open onClose={close} onSubmit={loading ? undefined : () => { setError(''); save.mutate() }}
      title={id ? (bill?.name ?? 'Edit bill') : 'Add bill'}
      sub={id ? 'Changes apply to the current period. Finished periods keep what they were billed on.' : 'Measure ports against a committed rate or a transfer quota.'}
      footer={<>
        {!loading && !existing.isError && <button className="btn primary" disabled={save.isPending}>{id ? 'Save bill' : 'Add bill'}</button>}
        <button type="button" className="btn" onClick={close}>Cancel</button>
      </>}>
      {loading ? <p role="status" className="loading">Loading…</p> : existing.isError ? <div className="notice" role="alert">{existing.error.message}</div> : <>
        {error && <div className="flash" role="alert">{error}</div>}
        <section className="drawer-group">
          <h3>Details</h3>
          <label className="field">Description<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
          <div className="row even">
            <label className="field">Type
              <select className="input" value={kind} onChange={e => setKind(e.target.value as 'cdr' | 'quota')}>
                <option value="cdr">CDR / 95th percentile</option>
                <option value="quota">Transfer quota</option>
              </select>
            </label>
            <label className="field">Billing day <span className="hint">In UTC. The 31st falls on the last day of shorter months.</span>
              <select className="input" value={billingDay} onChange={e => setBillingDay(e.target.value)}>
                {Array.from({ length: 31 }, (_, i) => <option key={i + 1} value={i + 1}>{i + 1}</option>)}
              </select>
            </label>
          </div>
          {kind === 'cdr' ? (
            <>
            <div className="drawer-pair">
              <label className="field">CDR / 95th threshold<input className="input" required type="number" min={0} step="any" value={rate} onChange={e => setRate(e.target.value)} /></label>
              <label className="field">Unit
                <select className="input" value={rateUnit} onChange={e => setRateUnit(e.target.value as keyof typeof RATE_UNITS)}>
                  <option value="Kbps">Kilobits/sec</option><option value="Mbps">Megabits/sec</option><option value="Gbps">Gigabits/sec</option>
                </select>
              </label>
            </div>
              <label className="field">Measured on
                <select className="input" value={basis} onChange={e => setBasis(e.target.value as 'max' | 'sum')}>
                  <option value="max">The higher of in and out</option>
                  <option value="sum">In and out added together</option>
                </select>
              </label>
            </>
          ) : (
            <div className="drawer-pair">
              <label className="field">Usage quota<input className="input" required type="number" min={0} step="any" value={size} onChange={e => setSize(e.target.value)} /></label>
              <label className="field">Unit
                <select className="input" value={sizeUnit} onChange={e => setSizeUnit(e.target.value as keyof typeof SIZE_UNITS)}>
                  <option value="MB">Megabytes</option><option value="GB">Gigabytes</option><option value="TB">Terabytes</option>
                </select>
              </label>
            </div>
          )}
          <div className="drawer-pair">
            <label className="field">Customer ID<input className="input" maxLength={128} value={customer} onChange={e => setCustomer(e.target.value)} /></label>
            <label className="field">Reference<input className="input" maxLength={128} value={reference} onChange={e => setReference(e.target.value)} /></label>
          </div>
          <label className="field">Notes<textarea className="input" rows={3} maxLength={2000} value={notes} onChange={e => setNotes(e.target.value)} /></label>
        </section>
        <section className="drawer-group">
          <h3>Ports</h3>
          <p className="dim">Traffic on these ports is added together. {!id && 'Measuring starts when the bill is added, and traffic from before then isn\'t counted.'}</p>
          <div className="bill-ports">
            {ports.map((p, i) => <PortPicker key={i} devices={devices.data ?? []} value={p} onChange={next => setPorts(ports.map((old, k) => (k === i ? next : old)))} onRemove={() => setPorts(ports.filter((_, k) => k !== i))} />)}
            <div><button type="button" className="btn small" onClick={() => setPorts([...ports, { device: '', port: '' }])}>Add port</button></div>
          </div>
        </section>
      </>}
    </Drawer>
  )
}

function exportPeriods(bill: Bill, periods: BillPeriod[]) {
  const rows = [['Start', 'End', 'Type', 'Allowed', '95th in (bps)', '95th out (bps)', 'Billable 95th (bps)', 'In (bytes)', 'Out (bytes)', 'Over (bps)', 'Over (bytes)', 'Samples', 'Expected samples'].join(',')]
  for (const p of periods) rows.push([p.period_start, p.period_end, p.kind, p.kind === 'cdr' ? p.commit_bps : p.quota_bytes, p.in_95_bps, p.out_95_bps, p.rate_95_bps, p.in_bytes, p.out_bytes, p.over_bps, p.over_bytes, p.samples, p.expected_samples].join(','))
  const url = URL.createObjectURL(new Blob([rows.join('\n') + '\n'], { type: 'text/csv' }))
  const link = document.createElement('a')
  link.href = url
  link.download = `${bill.name.replaceAll(/[^A-Za-z0-9.-]+/g, '-').toLowerCase()}-periods.csv`
  link.click()
  URL.revokeObjectURL(url)
}

export function BillDetail({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [at, setAt] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const data = useQuery({ queryKey: ['bill', id], queryFn: () => api.get<{ bill: Bill; periods: BillPeriod[] }>(`/bills/${id}`), refetchInterval: 60_000 })
  const graph = useQuery({
    queryKey: ['bill-samples', id, at],
    queryFn: () => api.get<RangeResult>(`/bills/${id}/samples${at ? `?at=${encodeURIComponent(at)}` : ''}`),
    refetchInterval: at ? false : 60_000,
    placeholderData: previous => previous,
  })
  const remove = useMutation({
    mutationFn: () => api.delete(`/bills/${id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['bills'] }); navigate('/bills') },
    onError: () => setDeleting(false),
  })
  usePageTitle(data.data?.bill.name ?? 'Bill')
  if (data.isError) return <div className="card empty"><h2>{data.error.message}</h2><Link className="btn" to="/bills">Back to bills</Link></div>
  if (!data.data) return <p role="status" className="loading">Loading…</p>
  const { bill, periods } = data.data
  const u = bill.usage
  const seen = coverage(u.samples, bill.expected_so_far)
  return (
    <>
      <div className="head">
        <h1>{bill.name}<span className="sub">{KIND_LABEL[bill.kind]}, billed on day {bill.billing_day}{bill.customer_id ? `, customer ${bill.customer_id}` : ''}{bill.reference ? `, reference ${bill.reference}` : ''}</span></h1>
        {canWrite && <Link className="btn" to={`/bills/${bill.id}/edit`}>Edit</Link>}
        {canWrite && <button type="button" className="btn danger" onClick={() => setDeleting(true)}>Delete</button>}
      </div>
      {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
      <section className="panel" style={{ marginBottom: 12 }}>
        <h2 className="panel-title">This period<span className="dim" style={{ fontWeight: 400 }}>{day(bill.period_start)} to {day(bill.period_end)}</span></h2>
        <dl className="bill-summary">
          <div><dt>Allowed</dt><dd>{allowed(bill)}</dd></div>
          <div><dt>{bill.kind === 'cdr' ? (bill.basis === 'sum' ? '95th, in and out added' : '95th, higher of in and out') : 'Transferred'}</dt><dd>{used(bill)}<small>{percentText(bill.used_percent)} of allowed</small></dd></div>
          <div><dt>Over</dt><dd className={over(bill) ? 'bill-over' : undefined}>{over(bill) || 'Nothing'}</dd></div>
          {bill.kind === 'cdr' && <div><dt>95th in, out</dt><dd>{bits(u.in_95_bps)}<small>{bits(u.out_95_bps)} out</small></dd></div>}
          <div><dt>Transferred in, out</dt><dd>{dataSize(u.in_bytes)}<small>{dataSize(u.out_bytes)} out</small></dd></div>
          <div title="How much of this period so far has been measured. Anything missing wasn't counted."><dt>Measured</dt><dd className={seen < 95 && u.samples > 0 ? 'hero-warn' : undefined}>{percentText(seen)}<small>{count(u.samples)} of {count(bill.expected_so_far)} samples</small></dd></div>
        </dl>
        {u.samples === 0 && <p className="dim" style={{ marginTop: 10 }}>The first samples appear about five minutes after a bill is added.</p>}
        {bill.notes && <p className="dim" style={{ marginTop: 10, whiteSpace: 'pre-wrap' }}>{bill.notes}</p>}
      </section>
      <section className="panel" style={{ marginBottom: 12 }}>
        <h2 className="panel-title">Traffic{at && <button type="button" className="btn small" onClick={() => setAt(null)}>Back to this period</button>}</h2>
        <div className="chart bill-chart"><UPlotChart data={graph.data} mirror colors={['--series-1', '--series-2', '--series-3', '--series-4']} fmt={bits} label={`${bill.name} traffic`} emptyText="The graph appears once there are two samples." /></div>
      </section>
      <section className="panel" style={{ marginBottom: 12 }}>
        <h2 className="panel-title">Ports<span className="dim" style={{ fontWeight: 400 }}>{count(bill.ports?.length ?? 0)}</span></h2>
        <div className="tbl"><table>
          <thead><tr><th>Device</th><th>Port</th><th>Description</th></tr></thead>
          <tbody>
            {bill.ports?.map(p => (
              <tr key={p.id}>
                <td className="nw">{p.device_id ? <Link to={`/devices/${p.device_id}`}>{p.device_name}</Link> : '–'}</td>
                <td className="mono nw">{p.device_id ? <Link to={`/devices/${p.device_id}/ports/${p.id}`}>{p.name || 'Unknown port'}</Link> : (p.name || 'Unknown port')}{p.removed && <span className="dim"> (removed)</span>}</td>
                <td className="dim">{p.alias || '–'}</td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </section>
      <section className="panel">
        <h2 className="panel-title">Past periods{periods.length > 0 && <button type="button" className="btn small" onClick={() => exportPeriods(bill, periods)}><Download size={14} aria-hidden="true" /> CSV</button>}</h2>
        {periods.length === 0 && <p className="dim">The first period closes on {day(bill.period_end)}.</p>}
        {periods.length > 0 && (
          <div className="tbl"><table>
            <thead><tr><th>Period</th><th className="num">Allowed</th><th className="num">Used</th><th className="num">Over</th><th className="num">In</th><th className="num">Out</th><th className="num">Measured</th><th /></tr></thead>
            <tbody>
              {periods.map(p => {
                const pastOver = p.kind === 'cdr' ? (p.over_bps > 0 ? bits(p.over_bps) : '') : (p.over_bytes > 0 ? dataSize(p.over_bytes) : '')
                return (
                  <tr key={p.id}>
                    <td className="nw">{day(p.period_start)} to {day(p.period_end)}</td>
                    <td className="num nw">{p.kind === 'cdr' ? bits(p.commit_bps) : dataSize(p.quota_bytes)}</td>
                    <td className="num nw">{p.kind === 'cdr' ? bits(p.rate_95_bps) : dataSize(p.in_bytes + p.out_bytes)}</td>
                    <td className={`num nw${pastOver ? ' bill-over' : ''}`}>{pastOver || '–'}</td>
                    <td className="num nw">{dataSize(p.in_bytes)}</td>
                    <td className="num nw">{dataSize(p.out_bytes)}</td>
                    <td className={`num nw${coverage(p.samples, p.expected_samples) < 95 ? ' hero-warn' : ''}`}>{percentText(coverage(p.samples, p.expected_samples))}</td>
                    <td className="num"><button type="button" className="btn small" onClick={() => setAt(p.period_start)}>Graph</button></td>
                  </tr>
                )
              })}
            </tbody>
          </table></div>
        )}
      </section>
      <Confirm open={deleting} title={`Delete ${bill.name}?`} body="Its measurements and past periods are removed for good." confirm="Delete bill" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </>
  )
}
