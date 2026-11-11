import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'

interface Config { url?: string; secret?: string; token?: string; host?: string; port?: number; protocol?: string }
interface Forwarder { id: string; name: string; kind: 'syslog' | 'webhook' | 'splunk'; enabled: boolean; target: string; sent: number; behind: number; last_sent_at: string | null; last_error: string; failing_since: string | null; config?: Config }

const KIND = { syslog: 'Syslog', splunk: 'Splunk', webhook: 'Web address (JSON)' }

function Editor({ item, onClose }: { item: Forwarder | null; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(item?.name ?? '')
  const [kind, setKind] = useState<Forwarder['kind']>(item?.kind ?? 'syslog')
  const [host, setHost] = useState(item?.config?.host ?? '')
  const [port, setPort] = useState(String(item?.config?.port ?? 6514))
  const [protocol, setProtocol] = useState(item?.config?.protocol ?? 'tls')
  const [url, setUrl] = useState(item?.config?.url ?? '')
  const [secret, setSecret] = useState('')
  const [deleting, setDeleting] = useState(false)
  const config = (): Config => (kind === 'syslog' ? { host, port: Number(port), protocol } : kind === 'splunk' ? { url, token: secret } : { url, secret })
  const body = () => ({ id: item?.id ?? '', name, kind, enabled: item?.enabled ?? true, config: config() })
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['audit-forwarders'] })
  const save = useMutation({ mutationFn: () => (item ? api.put(`/audit/forwarders/${item.id}`, body()) : api.post('/audit/forwarders', body())), onSuccess: () => { refresh(); onClose() } })
  const test = useMutation({ mutationFn: () => api.post<{ message: string }>('/audit/forwarders/test', body()) })
  const remove = useMutation({ mutationFn: () => api.delete(`/audit/forwarders/${item?.id}`), onSuccess: () => { refresh(); onClose() } })
  return (
    <Drawer open onClose={onClose} onSubmit={() => save.mutate()} title={item ? item.name : 'Add destination'}
      sub="Every audit record written from now on is sent here, in order. If it can't be reached, records wait and are sent when it is back."
      footer={<><button className="btn primary" disabled={save.isPending}>{item ? 'Save changes' : 'Add destination'}</button><button type="button" className="btn" disabled={test.isPending} onClick={() => test.mutate()}>{test.isPending ? 'Sending…' : 'Send a test'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      {test.isError && <div className="flash" role="alert">{test.error.message}</div>}
      {test.isSuccess && <div className="saved" role="status">{test.data.message}</div>}
      <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="SIEM" /></label>
      <label className="field">Send as<select className="input" value={kind} onChange={e => setKind(e.target.value as Forwarder['kind'])}>
        <option value="syslog">Syslog (RFC 5424)</option>
        <option value="splunk">Splunk HTTP Event Collector</option>
        <option value="webhook">JSON to a web address</option>
      </select></label>
      {kind === 'syslog' ? (
        <>
          <label className="field">Server<input className="input mono" required spellCheck={false} value={host} onChange={e => setHost(e.target.value)} placeholder="siem.example.com" /></label>
          <div className="row even">
            <label className="field">Over<select className="input" value={protocol} onChange={e => { setProtocol(e.target.value); setPort(e.target.value === 'tls' ? '6514' : '514') }}>
              <option value="tls">TLS, encrypted</option>
              <option value="tcp">TCP</option>
              <option value="udp">UDP</option>
            </select></label>
            <label className="field">Port<input className="input" required type="number" min={1} max={65535} value={port} onChange={e => setPort(e.target.value)} /></label>
          </div>
          {protocol !== 'tls' && <p className="hint">{protocol === 'udp' ? 'UDP can lose records without anyone knowing, and anyone on the path can read them.' : 'Anyone on the path can read records sent over plain TCP.'} Use TLS where the server offers it.</p>}
        </>
      ) : (
        <>
          <label className="field">URL<input className="input mono" required spellCheck={false} maxLength={1000} value={url} onChange={e => setUrl(e.target.value)} placeholder={kind === 'splunk' ? 'https://splunk.example.com:8088/services/collector/event' : 'https://siem.example.com/ingest'} /></label>
          <label className="field">{kind === 'splunk' ? 'Collector token' : 'Signing secret'} <span className="hint">{kind === 'splunk' ? 'Stored encrypted.' : 'Optional. Signs each request in the X-NOCOne-Signature header.'}{item && item.kind === kind ? ' Leave empty to keep the one saved.' : ''}</span>
            <input className="input" type="password" autoComplete="new-password" required={kind === 'splunk' && !(item && item.kind === kind)} value={secret} onChange={e => setSecret(e.target.value)} /></label>
        </>
      )}
      {item && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(true)}>Remove destination</button></DrawerDanger>}
      <Confirm open={deleting} title={`Remove ${item?.name}?`} body="Records stop being sent there. Anything it hasn't had yet is not sent." confirm="Remove" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </Drawer>
  )
}

export function AuditForwarding() {
  usePageTitle('Audit forwarding')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['audit-forwarders'], queryFn: () => api.get<Forwarder[]>('/audit/forwarders'), refetchInterval: 15_000 })
  const [open, setOpen] = useState<Forwarder | 'new' | null>(null)
  const toggle = useMutation({
    mutationFn: (f: Forwarder) => api.put(`/audit/forwarders/${f.id}`, { name: f.name, kind: f.kind, enabled: !f.enabled, config: f.config ?? {} }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['audit-forwarders'] }),
  })
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Audit forwarding</h1>
          <p>Send the audit log on as it is written: every sign-in, every change to a device, rule, user or setting, and what the system did by itself. For a SIEM, a log archive, or anything that should react to changes.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => setOpen('new')}><Plus size={15} aria-hidden="true" /> Add destination</button>
      </div>
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {toggle.isError && <div className="flash" role="alert">{toggle.error.message}</div>}
      {list.data && (
        <ul className="slist" aria-label="Destinations">
          {list.data.length === 0 && <li className="slist-empty">No destinations. The audit log is kept here, and can be read and exported under Audit log.</li>}
          {list.data.map(f => (
            <li key={f.id} className={f.enabled ? 'slist-row' : 'slist-row off'} onClick={() => setOpen(f)}>
              <div><span className="slist-name">{f.name}</span><span className="slist-sub">{KIND[f.kind]} to {f.target}</span></div>
              <div className="slist-facts" title={f.last_error}>
                {f.failing_since ? `Failing since ${ago(f.failing_since)}: ${f.last_error}. ${count(f.behind)} waiting.`
                  : f.sent === 0 ? 'Nothing sent yet' : `${count(f.sent)} sent, last ${ago(f.last_sent_at)}${f.behind > 0 ? `, ${count(f.behind)} waiting` : ''}`}
              </div>
              <div className="slist-flags">{!f.enabled ? <Status kind="off">Off</Status> : f.failing_since ? <Status kind="critical">Failing</Status> : <Status kind="good">Sending</Status>}</div>
              <div className="slist-side"><button type="button" className="btn small" disabled={toggle.isPending} onClick={e => { e.stopPropagation(); toggle.mutate(f) }}>{f.enabled ? 'Turn off' : 'Turn on'}</button></div>
            </li>
          ))}
        </ul>
      )}
      {open && <Editor key={open === 'new' ? 'new' : open.id} item={open === 'new' ? null : open} onClose={() => setOpen(null)} />}
    </>
  )
}
