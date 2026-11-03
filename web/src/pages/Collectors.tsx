import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago } from '../lib/format'
import type { Collector } from '../lib/types'

export function Collectors() {
  usePageTitle('Collectors')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['collectors'], queryFn: () => api.get<Collector[]>('/collectors'), refetchInterval: 15_000 })
  const [name, setName] = useState('')
  const [site, setSite] = useState('')
  const [token, setToken] = useState('')
  const [error, setError] = useState('')
  const [deleting, setDeleting] = useState<Collector | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['collectors'] })
  const create = useMutation({
    mutationFn: () => api.post<{ token: string }>('/collectors', { name, site }),
    onSuccess: res => { setToken(res.token); setName(''); setSite(''); setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({
    mutationFn: (c: Collector) => api.delete(`/collectors/${c.id}`),
    onSuccess: () => { setDeleting(null); refresh() },
    onError: e => { setDeleting(null); setError(e.message) },
  })

  function submit(event: FormEvent) {
    event.preventDefault()
    setToken('')
    create.mutate()
  }

  return (
    <>
      <div className="head"><h1>Collectors<span className="sub">Poll devices at a remote site and report back over HTTPS. Several at one site cover for each other.</span></h1></div>
      {error && <div className="flash" role="alert">{error}</div>}
      {token && (
        <div className="flash" role="status">
          Copy this token now. It won't be shown again. Run the collector with it in <code>NOCONE_COLLECTOR_TOKEN</code>:
          <pre><code>{token}</code></pre>
          <pre><code>nocone collector --server {window.location.origin}</code></pre>
        </div>
      )}
      <section className="card">
        <form className="form" onSubmit={submit}>
          <div className="row even">
            <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
            <label className="field">Site<input className="input" required maxLength={128} spellCheck={false} value={site} onChange={e => setSite(e.target.value)} /></label>
          </div>
          <div className="form-actions"><button className="btn primary" disabled={create.isPending}>Add collector</button></div>
        </form>
      </section>
      <section className="card">
        {list.isError && <p role="alert">Couldn't load collectors.</p>}
        {list.data?.length === 0 && <p>No collectors yet. All devices are polled from this server.</p>}
        {!!list.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Name</th><th>Site</th><th className="num">Devices</th><th>Last heard</th><th /></tr></thead>
              <tbody>
                {list.data.map(c => (
                  <tr key={c.id}>
                    <td>{c.name}</td>
                    <td>{c.site}</td>
                    <td className="num">{c.devices}</td>
                    <td>{c.last_seen_at ? ago(c.last_seen_at) : 'Never'}</td>
                    <td><button className="btn" onClick={() => setDeleting(c)}>Delete</button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <Confirm open={!!deleting} title={`Delete collector ${deleting?.name}?`} body="Its token stops working straight away. Devices at this site stop being polled unless another collector serves it." confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
