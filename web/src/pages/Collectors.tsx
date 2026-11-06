import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Plus } from 'lucide-react'
import { useState } from 'react'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { Collector } from '../lib/types'

// A collector heard from in the last few minutes is working; one never heard from isn't set up yet.
const quiet = (c: Collector) => !c.last_seen_at || Date.now() - new Date(c.last_seen_at).getTime() > 5 * 60_000

export function Collectors() {
  usePageTitle('Collectors')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['collectors'], queryFn: () => api.get<Collector[]>('/collectors'), refetchInterval: 15_000 })
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<Collector | null>(null)
  const [name, setName] = useState('')
  const [site, setSite] = useState('')
  const [token, setToken] = useState('')
  const [deleting, setDeleting] = useState<Collector | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['collectors'] })
  const create = useMutation({
    mutationFn: () => api.post<{ token: string }>('/collectors', { name, site }),
    onSuccess: res => { setToken(res.token); refresh() },
  })
  const remove = useMutation({
    mutationFn: (c: Collector) => api.delete(`/collectors/${c.id}`),
    onSuccess: () => { setDeleting(null); setOpen(null); refresh() },
    onError: () => setDeleting(null),
  })
  function closeAdd() {
    setAdding(false); setToken(''); setName(''); setSite(''); create.reset()
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Remote collectors</h1>
          <p>A collector polls the devices at a site this server can't reach, and reports back over HTTPS. Two at one site cover for each other.</p>
        </div>
        <div className="actions">
          <a className="btn" href="/api/v1/collectors/download" download><Download size={15} aria-hidden="true" /> Download</a>
          <button type="button" className="btn primary" onClick={() => setAdding(true)}><Plus size={15} aria-hidden="true" /> Add collector</button>
        </div>
      </div>
      {list.isError && <div className="notice" role="alert">Couldn't load collectors.</div>}
      {list.data && (
        <ul className="slist" aria-label="Collectors">
          {list.data.length === 0 && <li className="slist-empty">No collectors. Every device is polled from this server. Add one for a site this server can't reach.</li>}
          {list.data.map(c => (
            <li key={c.id} className="slist-row" onClick={() => setOpen(c)}>
              <div><span className="slist-name">{c.name}</span><span className="slist-sub">Site {c.site}</span></div>
              <div className="slist-facts">{c.devices === 0 ? 'No devices yet' : `Polls ${count(c.devices)} ${c.devices === 1 ? 'device' : 'devices'}`}</div>
              <div className="slist-flags">{quiet(c) && <span className="flag warn">{c.last_seen_at ? 'Not heard from' : 'Never connected'}</span>}</div>
              <div className="slist-side">
                <span className="slist-when" title="Last heard from">{c.last_seen_at ? ago(c.last_seen_at) : 'Never'}</span>
                <button type="button" className="btn small" onClick={e => { e.stopPropagation(); setOpen(c) }}>Open</button>
              </div>
            </li>
          ))}
        </ul>
      )}

      <Drawer open={adding} onClose={closeAdd} title={token ? 'Install it at the site' : 'Add collector'}
        sub={token ? 'Copy the token now. It isn\'t shown again.' : 'You get a token for it next, and a command that installs it.'}
        onSubmit={token ? undefined : () => create.mutate()}
        footer={token ? <button type="button" className="btn primary" onClick={closeAdd}>Done</button> : <>
          <button className="btn primary" disabled={create.isPending}>Add collector</button>
          <button type="button" className="btn" onClick={closeAdd}>Cancel</button>
        </>}>
        {create.isError && <div className="flash" role="alert">{create.error.message}</div>}
        {!token ? (
          <>
            <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="Branch office 1" /></label>
            <label className="field">Site<input className="input" required maxLength={128} spellCheck={false} value={site} onChange={e => setSite(e.target.value)} placeholder="branch-1" /><span className="hint">Devices with this as their remote site are polled by it. Give two collectors the same site to have a spare.</span></label>
          </>
        ) : (
          <>
            <div className="field">Token<pre className="token-box"><code>{token}</code></pre></div>
            <div className="field">Install with one command
              <pre className="token-box collector-cmd"><code>{installCommand(token)}</code></pre>
              <span className="hint">Paste it on a Linux machine at the site. It downloads the collector, installs it and starts it as a service.</span>
            </div>
            <p className="dim" style={{ margin: 0 }}>Or download the collector above, copy it over, and run <code>sudo ./nocone-collector/install.sh</code>. Then set Remote site on the devices there.</p>
          </>
        )}
      </Drawer>

      <Drawer open={!!open} onClose={() => setOpen(null)} title={open?.name ?? ''} sub={open && `Site ${open.site}`}>
        {open && (
          <>
            <dl className="field-list">
              <div><dt>Polls</dt><dd>{count(open.devices)} {open.devices === 1 ? 'device' : 'devices'}</dd></div>
              <div><dt>Last heard from</dt><dd>{open.last_seen_at ? ago(open.last_seen_at) : 'Never'}</dd></div>
            </dl>
            <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(open)}>Delete collector</button></DrawerDanger>
          </>
        )}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete collector ${deleting?.name}?`} body="Its token stops working straight away. Devices at this site stop being polled unless another collector serves it." confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

// installCommand fetches the package with the collector's own token and installs it in one go.
function installCommand(token: string) {
  const origin = window.location.origin
  return `curl -fsSL -H "Authorization: Bearer ${token}" ${origin}/api/v1/collector/download | tar xz && sudo env NOCONE_COLLECTOR_TOKEN=${token} ./nocone-collector/install.sh`
}
