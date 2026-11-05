import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { UPlotChart } from '../charts/UPlotChart'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { Card, Confirm } from './ui'
import { api, ApiError } from '../lib/api'
import { ago } from '../lib/format'
import type { RangeResult } from '../lib/types'

interface Target {
  address: string
  username: string
  paths: string[]
  status: string
  detail: string
  last_update: string | null
}

interface Value {
  path: string
  value: number
}

const STATUS: Record<string, string> = { waiting: 'Waiting to connect', streaming: 'Streaming', failed: 'Failed' }

function number(v: number): string {
  return Math.abs(v) >= 1e15 ? v.toExponential(3) : v.toLocaleString(undefined, { maximumFractionDigits: 3 })
}

// Stays out of the way for viewers of devices that don't stream. Settings hold credentials, so only administrators load them.
export function StreamingTelemetry({ deviceId, isAdmin }: { deviceId: string; isAdmin: boolean }) {
  const queryClient = useQueryClient()
  const base = `/devices/${deviceId}`
  const [range, setRange] = useState<Range>('6h')
  const [selected, setSelected] = useState<string | null>(null)
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const [address, setAddress] = useState('')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [paths, setPaths] = useState('')

  const values = useQuery({ queryKey: ['telemetry', deviceId], queryFn: () => api.get<Value[]>(`${base}/telemetry`), refetchInterval: 30_000 })
  const target = useQuery({
    queryKey: ['gnmi', deviceId],
    enabled: isAdmin,
    refetchInterval: 15_000,
    retry: false,
    queryFn: () => api.get<Target>(`${base}/gnmi`).catch(e => {
      if (e instanceof ApiError && e.status === 404) return null
      throw e
    }),
  })
  const graph = useQuery({
    queryKey: ['telemetry-graph', deviceId, selected, range],
    enabled: selected !== null,
    refetchInterval: 60_000,
    queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=gnmi&range=${range}&path=${encodeURIComponent(selected ?? '')}`),
  })

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ['gnmi', deviceId] })
    queryClient.invalidateQueries({ queryKey: ['telemetry', deviceId] })
  }
  const save = useMutation({
    mutationFn: () => api.put(`${base}/gnmi`, {
      address,
      username,
      password,
      paths: paths.split('\n').map(p => p.trim()).filter(Boolean),
    }),
    onSuccess: () => { setEditing(false); setPassword(''); refresh() },
  })
  const remove = useMutation({
    mutationFn: () => api.delete(`${base}/gnmi`),
    onSuccess: () => { setConfirming(false); setSelected(null); refresh() },
    onError: () => setConfirming(false),
  })

  const rows = values.data ?? []
  const info = target.data
  if (!isAdmin && !rows.length && !values.isError) return null

  function startEditing() {
    setAddress(info?.address ?? '')
    setUsername(info?.username ?? '')
    setPassword('')
    setPaths(info?.paths.join('\n') ?? '')
    save.reset()
    setEditing(true)
  }

  function submit(event: FormEvent) {
    event.preventDefault()
    save.mutate()
  }

  return (
    <Card className="s12" title="Streaming telemetry" note="Numbers the device pushes over gNMI." action={isAdmin && !editing && target.isSuccess && (
      <>
        <button className="btn small" onClick={startEditing}>{info ? 'Edit' : 'Set up'}</button>
        {info && <button className="btn small danger" onClick={() => setConfirming(true)}>Remove</button>}
      </>
    )}>
      {values.isError && <div className="notice" role="alert">{values.error.message}</div>}
      {target.isError && <div className="notice" role="alert">{target.error.message}</div>}
      {remove.isError && <div className="notice" role="alert">{remove.error.message}</div>}
      {info && !editing && (
        <dl className="facts">
          <div><dt>Status</dt><dd>{STATUS[info.status] ?? info.status}</dd></div>
          <div><dt>Target</dt><dd className="mono">{info.address}</dd></div>
          <div><dt>Username</dt><dd>{info.username}</dd></div>
          <div><dt>Last update</dt><dd>{info.last_update ? ago(info.last_update) : 'None yet'}</dd></div>
        </dl>
      )}
      {info?.status === 'failed' && !editing && <div className="notice" role="alert">{info.detail || "The stream couldn't connect."}</div>}
      {editing && (
        <form className="form" onSubmit={submit}>
          {save.isError && <div className="notice" role="alert">{save.error.message}</div>}
          <label className="field">Target address<input className="input mono" required spellCheck={false} placeholder="router.example.net:9339" value={address} onChange={e => setAddress(e.target.value)} /></label>
          <label className="field">Username<input className="input" required autoComplete="off" spellCheck={false} value={username} onChange={e => setUsername(e.target.value)} /></label>
          <label className="field">Password<input className="input" type="password" required autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} /></label>
          <label className="field">Paths, one on each line. Leave empty for interface counters<textarea className="input mono" rows={4} spellCheck={false} value={paths} onChange={e => setPaths(e.target.value)} /></label>
          <div style={{ display: 'flex', gap: 8 }}>
            <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
            <button className="btn" type="button" onClick={() => setEditing(false)}>Cancel</button>
          </div>
        </form>
      )}
      {!editing && isAdmin && target.isSuccess && !info && <p className="dim">Not set up for this device.</p>}
      {!editing && info && !rows.length && !values.isError && <p className="dim">No values in the last 15 minutes.</p>}
      {selected !== null && !editing && (
        <>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center', justifyContent: 'space-between', marginTop: 12 }}>
            <span className="mono" style={{ overflowWrap: 'anywhere', minWidth: 0 }}>{selected}</span>
            <span style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
              <RangeSelect value={range} onChange={setRange} />
              <button className="btn small" onClick={() => setSelected(null)}>Close</button>
            </span>
          </div>
          <div className="chart small"><UPlotChart data={graph.data} colors={['--series-1']} fmt={number} label={`${selected} over time`} history={{ src: `${base}/metrics?kind=gnmi&path=${encodeURIComponent(selected)}` }} /></div>
        </>
      )}
      {!!rows.length && !editing && (
        <div className="tbl">
          <table>
            <thead><tr><th>Path</th><th className="num">Latest</th></tr></thead>
            <tbody>
              {rows.map(row => (
                <tr key={row.path}>
                  <td className="mono"><button className="link" style={{ textAlign: 'left', overflowWrap: 'anywhere' }} aria-pressed={selected === row.path} onClick={() => setSelected(selected === row.path ? null : row.path)}>{row.path}</button></td>
                  <td className="num nw">{number(row.value)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Confirm open={confirming} title="Remove streaming?" body="The stream stops and its settings are deleted. Stored graphs are kept until they age out." confirm="Remove" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} />
    </Card>
  )
}
