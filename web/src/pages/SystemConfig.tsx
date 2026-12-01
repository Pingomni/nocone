import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ShieldAlert, Trash2 } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Card, Status } from '../components/ui'
import { api } from '../lib/api'
import type { ListenerState, ListenerValues, ServiceView, SystemConfig } from '../lib/types'
import { brandName } from '../lib/brand'
import { ago, count } from '../lib/format'

const errorText = (error: unknown) => (error instanceof Error ? error.message : 'That didn\'t work.')

function Text({ label, value, onChange, hint, type = 'text', placeholder, required, mono }: { label: string; value: string; onChange: (v: string) => void; hint?: ReactNode; type?: string; placeholder?: string; required?: boolean; mono?: boolean }) {
  return <label className="ipam-field"><span>{label}</span><input className={`input${mono ? ' mono' : ''}`} type={type} required={required} placeholder={placeholder} autoComplete={type === 'password' ? 'new-password' : 'off'} spellCheck={false} value={value} onChange={e => onChange(e.target.value)} />{hint && <small className="dim">{hint}</small>}</label>
}

function Pem({ label, value, onChange, hint, placeholder }: { label: string; value: string; onChange: (v: string) => void; hint?: ReactNode; placeholder?: string }) {
  return <label className="ipam-field config-wide"><span>{label}</span><textarea className="input mono" rows={4} spellCheck={false} placeholder={placeholder} value={value} onChange={e => onChange(e.target.value)} />{hint && <small className="dim">{hint}</small>}</label>
}

function Secret({ label, stored, value, onChange, clear, onClear, hint }: { label: string; stored: boolean; value: string; onChange: (v: string) => void; clear?: boolean; onClear?: (v: boolean) => void; hint?: ReactNode }) {
  return (
    <div className="ipam-field">
      <label className="ipam-field"><span>{label}</span><input className="input" type="password" autoComplete="new-password" placeholder={stored && !clear ? 'Saved. Leave empty to keep it.' : ''} disabled={clear} value={value} onChange={e => onChange(e.target.value)} /></label>
      {hint && <small className="dim">{hint}</small>}
      {stored && onClear && <label className="ipam-check config-clear"><input type="checkbox" checked={clear} onChange={e => onClear(e.target.checked)} /> Remove the saved one</label>}
    </div>
  )
}

function SignInRole({ value, onChange, directory }: { value: string; onChange: (v: string) => void; directory?: boolean }) {
  return (
    <label className="ipam-field"><span>New accounts get</span>
      <select className="input" value={value} onChange={e => onChange(e.target.value)}>
        <option value="">Viewer (read only)</option><option value="operator">Operator</option>
        {directory && <option value="none">No access unless in a group below</option>}
      </select>
      {!directory && <small className="dim">Make someone an administrator yourself once they've signed in.</small>}
    </label>
  )
}

function stateOf(view?: ServiceView): { kind: 'good' | 'off' | 'critical' | 'warning'; label: string } {
  switch (view?.status.state) {
    case 'on': return { kind: 'good', label: 'On' }
    case 'error': return { kind: 'critical', label: 'Problem' }
    case 'fixed': return { kind: 'warning', label: 'In config file' }
    default: return { kind: 'off', label: 'Off' }
  }
}

function listenerState(enabled: boolean, state?: ListenerState): { kind: 'good' | 'off' | 'critical' | 'warning'; label: string } {
  if (state?.fixed) return { kind: 'warning', label: 'In config file' }
  if (state?.error) return { kind: 'critical', label: 'Problem' }
  if (state?.listening) return { kind: 'good', label: `On, port ${state.port}` }
  return enabled ? { kind: 'warning', label: 'Starting' } : { kind: 'off', label: 'Off' }
}

// What every service form does: enable it, test it, save it.
function useService(kind: string, onClose: () => void) {
  const queryClient = useQueryClient()
  const save = useMutation({
    mutationFn: (body: object) => api.put(`/platform/config/${kind}`, body),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['system-config'] }); onClose() },
  })
  const test = useMutation({ mutationFn: (body: object) => api.post<{ message: string }>(`/platform/config/${kind}/test`, body) })
  return { save, test }
}

function FormFoot({ save, test, body, onClose, canTest = true }: { save: ReturnType<typeof useService>['save']; test: ReturnType<typeof useService>['test']; body: object; onClose: () => void; canTest?: boolean }) {
  return (
    <>
      {save.isError && <div className="notice config-gap" role="alert">{errorText(save.error)}</div>}
      {test.isError && <div className="notice config-gap" role="alert">{errorText(test.error)}</div>}
      {test.data && <div className="path-callout good config-gap" role="status"><Status kind="good">Works</Status><span>{test.data.message}</span></div>}
      <div className="ipam-buttons config-gap">
        <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
        {canTest && <button type="button" className="btn" disabled={test.isPending} onClick={() => test.mutate(body)}>{test.isPending ? 'Testing…' : 'Test without saving'}</button>}
        <button type="button" className="btn" onClick={onClose}>Cancel</button>
      </div>
    </>
  )
}

function Enable({ value, onChange, label }: { value: boolean; onChange: (v: boolean) => void; label: string }) {
  return <label className="ipam-check"><input type="checkbox" checked={value} onChange={e => onChange(e.target.checked)} /> {label}</label>
}

function LdapForm({ view, onClose }: { view?: ServiceView; onClose: () => void }) {
  const { save, test } = useService('ldap', onClose)
  const [enabled, setEnabled] = useState(view?.enabled ?? false)
  const [url, setUrl] = useState(view?.url ?? '')
  const [startTLS, setStartTLS] = useState(view?.start_tls ?? false)
  const [bindDN, setBindDN] = useState(view?.bind_dn ?? '')
  const [secret, setSecret] = useState('')
  const [clear, setClear] = useState(false)
  const [baseDN, setBaseDN] = useState(view?.base_dn ?? '')
  const [filter, setFilter] = useState(view?.user_filter ?? '')
  const [admin, setAdmin] = useState(view?.admin_group ?? '')
  const [operator, setOperator] = useState(view?.operator_group ?? '')
  const [role, setRole] = useState(view?.role ?? '')
  const [tenant, setTenant] = useState(view?.tenant ?? 'Default')
  const [ca, setCa] = useState(view?.ca_pem ?? '')
  const body = { enabled, url, start_tls: startTLS, bind_dn: bindDN, secret, clear_secret: clear, base_dn: baseDN, user_filter: filter, admin_group: admin, operator_group: operator, role, tenant, ca_pem: ca }
  return (
    <form onSubmit={e => { e.preventDefault(); save.mutate(body) }}>
      <Enable value={enabled} onChange={setEnabled} label="Let people sign in with their directory password" />
      <p className="dim config-note">Local accounts such as yours always keep their own password, so you can still get in if the directory is down.</p>
      <div className="ipam-fields">
        <Text label="Directory address" value={url} onChange={setUrl} required={enabled} mono placeholder="ldaps://dc1.example.com" hint="ldaps://, or ldap:// with StartTLS, so passwords are never sent in the clear." />
        <Text label="Base DN" value={baseDN} onChange={setBaseDN} required={enabled} mono placeholder="dc=example,dc=com" />
        <Text label="Search account DN" value={bindDN} onChange={setBindDN} mono placeholder="cn=nocone,ou=services,dc=example,dc=com" hint="Empty searches anonymously." />
        <Secret label="Search account password" stored={view?.has_secret ?? false} value={secret} onChange={setSecret} clear={clear} onClear={setClear} />
        <Text label="User filter" value={filter} onChange={setFilter} mono placeholder="(sAMAccountName={username})" hint="Empty uses a filter that works with Active Directory." />
        <Text label="Tenant for new accounts" value={tenant} onChange={setTenant} />
        <Text label="Administrators' group DN" value={admin} onChange={setAdmin} mono />
        <Text label="Operators' group DN" value={operator} onChange={setOperator} mono />
        <SignInRole value={role} onChange={setRole} directory />
        <Pem label="Directory's CA certificate (optional)" value={ca} onChange={setCa} placeholder="-----BEGIN CERTIFICATE-----" hint="Only needed if your directory's certificate isn't from a public authority." />
      </div>
      <label className="ipam-check"><input type="checkbox" checked={startTLS} onChange={e => setStartTLS(e.target.checked)} /> Use StartTLS</label>
      <FormFoot save={save} test={test} body={body} onClose={onClose} />
    </form>
  )
}

function SamlForm({ view, onClose }: { view?: ServiceView; onClose: () => void }) {
  const { save, test } = useService('saml', onClose)
  const [enabled, setEnabled] = useState(view?.enabled ?? false)
  const [root, setRoot] = useState(view?.root_url || window.location.origin)
  const [metadataUrl, setMetadataUrl] = useState(view?.metadata_url ?? '')
  const [metadataXml, setMetadataXml] = useState(view?.metadata_xml ?? '')
  const [tenant, setTenant] = useState(view?.tenant ?? 'Default')
  const [role, setRole] = useState(view?.role ?? '')
  const [label, setLabel] = useState(view?.label ?? '')
  const body = { enabled, root_url: root, metadata_url: metadataUrl, metadata_xml: metadataXml, tenant, role, label }
  const base = root.replace(/\/+$/, '')
  return (
    <form onSubmit={e => { e.preventDefault(); save.mutate(body) }}>
      <Enable value={enabled} onChange={setEnabled} label="Offer SAML single sign-on on the sign-in page" />
      <div className="config-copy"><strong>Give your identity provider these:</strong><dl><div><dt>Metadata</dt><dd className="mono">{base}/api/v1/auth/saml/metadata</dd></div><div><dt>Reply address (ACS)</dt><dd className="mono">{base}/api/v1/auth/saml/acs</dd></div></dl></div>
      <div className="ipam-fields">
        <Text label="This server's address" value={root} onChange={setRoot} required={enabled} mono />
        <Text label="Provider's metadata address" value={metadataUrl} onChange={setMetadataUrl} mono placeholder="https://idp.example.com/metadata" />
        <Text label="Tenant for new accounts" value={tenant} onChange={setTenant} />
        <SignInRole value={role} onChange={setRole} />
        <Text label="Button text" value={label} onChange={setLabel} placeholder="Sign in with single sign-on" />
        <Pem label="Or paste the provider's metadata" value={metadataXml} onChange={setMetadataXml} placeholder="<EntityDescriptor …" />
      </div>
      <p className="dim config-note">{view?.has_secret ? 'A signing certificate is saved.' : `${brandName()} creates its own signing certificate when you save.`}</p>
      <FormFoot save={save} test={test} body={body} onClose={onClose} />
    </form>
  )
}

function OidcForm({ view, onClose }: { view?: ServiceView; onClose: () => void }) {
  const { save, test } = useService('oidc', onClose)
  const [enabled, setEnabled] = useState(view?.enabled ?? false)
  const [issuer, setIssuer] = useState(view?.issuer ?? '')
  const [clientId, setClientId] = useState(view?.client_id ?? '')
  const [secret, setSecret] = useState('')
  const [clear, setClear] = useState(false)
  const [redirect, setRedirect] = useState(view?.redirect_url || `${window.location.origin}/api/v1/auth/oidc/callback`)
  const [tenant, setTenant] = useState(view?.tenant ?? 'Default')
  const [role, setRole] = useState(view?.role ?? '')
  const [label, setLabel] = useState(view?.label ?? '')
  const body = { enabled, issuer, client_id: clientId, secret, clear_secret: clear, redirect_url: redirect, tenant, role, label }
  return (
    <form onSubmit={e => { e.preventDefault(); save.mutate(body) }}>
      <Enable value={enabled} onChange={setEnabled} label="Offer OpenID Connect on the sign-in page" />
      <div className="ipam-fields">
        <Text label="Issuer" value={issuer} onChange={setIssuer} required={enabled} mono placeholder="https://accounts.google.com" />
        <Text label="Client ID" value={clientId} onChange={setClientId} required={enabled} mono />
        <Secret label="Client secret" stored={view?.has_secret ?? false} value={secret} onChange={setSecret} clear={clear} onClear={setClear} />
        <Text label="Redirect address" value={redirect} onChange={setRedirect} required={enabled} mono hint="Register this exact address with your provider." />
        <Text label="Tenant for new accounts" value={tenant} onChange={setTenant} />
        <SignInRole value={role} onChange={setRole} />
        <Text label="Button text" value={label} onChange={setLabel} placeholder="Sign in with single sign-on" />
      </div>
      <FormFoot save={save} test={test} body={body} onClose={onClose} />
    </form>
  )
}

function OxidizedForm({ view, onClose }: { view?: ServiceView; onClose: () => void }) {
  const { save, test } = useService('oxidized', onClose)
  const [enabled, setEnabled] = useState(view?.enabled ?? false)
  const [url, setUrl] = useState(view?.url ?? '')
  const body = { enabled, url }
  return (
    <form onSubmit={e => { e.preventDefault(); save.mutate(body) }}>
      <Enable value={enabled} onChange={setEnabled} label="Keep device configuration backups from Oxidized" />
      <p className="dim config-note">Needs an Oxidized server of your own with its web interface turned on. {brandName()} reads backups from it, and shows versions and changes on each device. With more than one tenant, each tenant's devices must be in an Oxidized group named exactly like the tenant, so no tenant can read another's.</p>
      <div className="ipam-fields"><Text label="Oxidized address" value={url} onChange={setUrl} required={enabled} mono placeholder="http://127.0.0.1:8888" /></div>
      <FormFoot save={save} test={test} body={body} onClose={onClose} />
    </form>
  )
}

function ListenersForm({ values, view, status, onClose }: { values: ListenerValues; view?: ServiceView; status?: SystemConfig['status']; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [form, setForm] = useState(values)
  const [cert, setCert] = useState('')
  const [key, setKey] = useState('')
  const [removeCert, setRemoveCert] = useState(false)
  const set = <K extends keyof ListenerValues>(name: K, value: ListenerValues[K]) => setForm(previous => ({ ...previous, [name]: value }))
  const save = useMutation({
    mutationFn: async () => {
      if (removeCert) await api.put('/platform/config/syslog_tls', { clear_secret: true, cert_pem: '' })
      else if (cert.trim() || key.trim()) await api.put('/platform/config/syslog_tls', { cert_pem: cert, secret: key })
      await api.put('/platform/config/listeners', form)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['system-config'] }); onClose() },
  })
  const row = (label: string, proto: string, on: keyof ListenerValues, port: keyof ListenerValues, what: string, state?: ListenerState) => (
    <tr key={label}>
      <td><label className="ipam-check config-row-check"><input type="checkbox" disabled={state?.fixed} checked={state?.fixed ? true : form[on] as boolean} onChange={e => set(on, e.target.checked as never)} /> {label}</label></td>
      <td className="dim nw">{proto}</td>
      <td><label><span className="sr-label">{label} port</span><input className="input config-port" type="number" min={1} max={65535} disabled={state?.fixed} value={state?.fixed ? state.port : form[port] as number} onChange={e => set(port, Number(e.target.value) as never)} /></label></td>
      <td className="dim">{state?.fixed ? 'Set in the server\'s config file, so it can\'t be changed here.' : what}</td>
    </tr>
  )
  return (
    <form onSubmit={e => { e.preventDefault(); save.mutate() }}>
      <div className="path-callout serious config-warn"><ShieldAlert size={18} aria-hidden="true" /><span><strong>These ports are open to anyone who can reach this server.</strong> Messages from addresses that aren't your devices are thrown away, but it's still safest to allow only your devices in the firewall. For example: <code>ufw allow from 10.10.10.0/24 to any port 514 proto udp</code></span></div>
      <div className="tbl"><table>
        <thead><tr><th>Listener</th><th>Protocol</th><th>Port</th><th>What it receives</th></tr></thead>
        <tbody>
          {row('Syslog over UDP', 'UDP', 'udp_enabled', 'udp_port', 'Log messages. Simple, but anyone could fake one.', status?.udp)}
          {row('Syslog over TCP', 'TCP', 'tcp_enabled', 'tcp_port', 'Log messages, without losing any.', status?.tcp)}
          {row('Syslog over TLS', 'TCP', 'tls_enabled', 'tls_port', 'Log messages, encrypted. Needs a certificate below.', status?.tls)}
          {row('SNMP traps', 'UDP', 'trap_enabled', 'trap_port', 'Alarms that devices send by themselves.', status?.traps)}
          {row('NetFlow and IPFIX', 'UDP', 'flow_enabled', 'flow_port', 'Who talks to whom, for top talkers. Set the device to export here.', status?.flows)}
        </tbody>
      </table></div>
      <div className="ipam-fields config-gap">
        <Text label="Listen on address" value={form.listen_address} onChange={v => set('listen_address', v)} mono placeholder="All addresses" hint="Use a private address here to keep these off the internet." />
      </div>
      {(form.tls_enabled || view?.cert_pem) && (
        <div className="ipam-fields">
          <Pem label="Certificate for syslog over TLS" value={cert} onChange={setCert} placeholder={view?.cert_pem ? 'Saved. Paste a new one to replace it.' : '-----BEGIN CERTIFICATE-----'} />
          <Pem label="Its private key" value={key} onChange={setKey} placeholder={view?.has_secret ? 'Saved. Paste a new one to replace it.' : '-----BEGIN PRIVATE KEY-----'} hint="Stored encrypted, and never shown again." />
          {view?.cert_pem && <label className="ipam-check"><input type="checkbox" checked={removeCert} onChange={e => setRemoveCert(e.target.checked)} /> <Trash2 size={14} aria-hidden="true" /> Remove the saved certificate</label>}
        </div>
      )}
      {save.isError && <div className="notice config-gap" role="alert">{errorText(save.error)}</div>}
      <div className="ipam-buttons config-gap">
        <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
        <button type="button" className="btn" onClick={onClose}>Cancel</button>
      </div>
      <p className="dim config-note">Changes take effect within about 10 seconds, with no restart.</p>
    </form>
  )
}

function Row({ name, state, error, open, onToggle, disabled }: { name: string; state: { kind: 'good' | 'off' | 'critical' | 'warning'; label: string }; error?: string; open: boolean; onToggle?: () => void; disabled?: boolean }) {
  return (
    <div className="config-row">
      <div className="config-row-head">
        <span className="config-name">{name}</span>
        <Status kind={state.kind}>{state.label}</Status>
        {onToggle && <button type="button" className="btn small" aria-expanded={open} disabled={disabled} onClick={onToggle}>Configure <ChevronDown size={13} aria-hidden="true" /></button>}
      </div>
      {error && <p className="config-error" role="alert">{error}</p>}
    </div>
  )
}

interface CertInfo { subject: string; names: string[] | null; issuer: string; not_before: string; not_after: string; self_signed: boolean; fingerprint: string }
interface HttpsInfo { source: 'installed' | 'letsencrypt' | 'uploaded' | 'self_signed'; domain: string; email: string; certificate: CertInfo | null; issuing: boolean; issuing_domain?: string; error?: string; http?: string; port: string }

const SOURCE_LABEL: Record<HttpsInfo['source'], string> = { installed: 'Set up by the installer', letsencrypt: 'Let\'s Encrypt', uploaded: 'Your own', self_signed: 'Self-signed, made here' }
const DAY = 86_400_000
const longDate = (iso: string) => new Date(iso).toLocaleDateString(undefined, { year: 'numeric', month: 'long', day: 'numeric' })

function certState(info: HttpsInfo): { kind: 'good' | 'warning' | 'critical'; label: string } {
  const c = info.certificate
  if (!c) return { kind: 'critical', label: 'No certificate' }
  const days = Math.floor((new Date(c.not_after).getTime() - Date.now()) / DAY)
  if (days < 0) return { kind: 'critical', label: 'Expired' }
  if (info.source === 'letsencrypt') return days < 10 ? { kind: 'warning', label: `Renewal overdue, ${days} days left` } : { kind: 'good', label: 'Renews by itself' }
  if (days < 14) return { kind: 'critical', label: `Expires in ${days} ${days === 1 ? 'day' : 'days'}` }
  if (c.self_signed) return { kind: 'warning', label: 'Browsers warn about it' }
  if (days < 30) return { kind: 'warning', label: `Expires in ${days} days` }
  return { kind: 'good', label: 'Trusted' }
}

// A file picked from disk fills the box, as if pasted.
function PemFile({ label, onLoad }: { label: string; onLoad: (text: string) => void }) {
  return (
    <label className="btn small https-file">{label}
      <input type="file" accept=".pem,.crt,.cer,.key,.txt,.ca-bundle" onChange={e => { const f = e.target.files?.[0]; if (f) f.text().then(onLoad); e.target.value = '' }} />
    </label>
  )
}

type HttpsChoice = 'letsencrypt' | 'own' | 'self_signed'

function HttpsForm({ info, onDone }: { info: HttpsInfo; onDone: (message: string) => void }) {
  const queryClient = useQueryClient()
  const host = window.location.hostname
  const hostIsName = /[a-z]/i.test(host) && host.includes('.') && host !== 'localhost'
  const [choice, setChoice] = useState<HttpsChoice>(info.source === 'uploaded' ? 'own' : info.source === 'self_signed' ? 'self_signed' : 'letsencrypt')
  const [domain, setDomain] = useState(info.domain || (hostIsName ? host : ''))
  const [email, setEmail] = useState(info.email)
  // Your own certificate is in use, so the domain can change without pasting it again.
  const stored = info.source === 'uploaded'
  const [cert, setCert] = useState('')
  const [key, setKey] = useState('')
  const act = useMutation({
    mutationFn: () => choice === 'letsencrypt' ? api.post<HttpsInfo>('/platform/https/letsencrypt', { domain, email })
      : choice === 'own' ? api.post<HttpsInfo>('/platform/https/own', { cert_pem: cert, key_pem: key, domain })
      : api.post<HttpsInfo>('/platform/https/self-signed', { domain }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['https'] })
      onDone(choice === 'letsencrypt' ? '' : 'The new certificate is in use. Your browser shows it on its next connection, so reload the page to see it.')
    },
  })
  const back = useMutation({
    mutationFn: () => api.post<HttpsInfo>('/platform/https/installed'),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['https'] }); onDone('The installer\'s certificate is in use again.') },
  })
  const reach = info.port === '443'
    ? 'Port 443 must be reachable from the internet.'
    : `This server answers HTTPS on port ${info.port}, and Let's Encrypt only checks on ports 443 and 80, so port 80 must be reachable from the internet and free on this server.`
  const choices: [HttpsChoice, string][] = [['letsencrypt', 'Let\'s Encrypt'], ['own', 'My own certificate'], ['self_signed', 'Self-signed']]
  return (
    <form onSubmit={e => { e.preventDefault(); act.mutate() }}>
      <fieldset className="field monitor-mode">
        <legend>Get the certificate from</legend>
        <div className="segmented" role="radiogroup" aria-label="Get the certificate from">
          {choices.map(([value, label]) => <label key={value} className={choice === value ? 'on' : ''}><input type="radio" name="https-choice" value={value} checked={choice === value} onChange={() => { setChoice(value); act.reset() }} />{label}</label>)}
        </div>
      </fieldset>
      {choice === 'letsencrypt' && (
        <>
          <p className="dim config-note">A free certificate that every browser trusts, renewed by itself before it runs out. The name must already point at this server's public address in DNS. {reach}</p>
          <div className="ipam-fields">
            <Text label="Domain name" value={domain} onChange={setDomain} mono required placeholder="noc.example.com" />
            <Text label="Email (optional)" type="email" value={email} onChange={setEmail} placeholder="you@example.com" hint="Let's Encrypt writes here only about problems with the certificate." />
          </div>
          <p className="dim config-note">By asking, you accept the <a href="https://letsencrypt.org/repository/" target="_blank" rel="noreferrer">Let's Encrypt subscriber agreement</a>.</p>
        </>
      )}
      {choice === 'own' && (
        <>
          <p className="dim config-note">From your company's certificate authority or one you bought. Paste them in PEM form, or pick the files. Include the intermediate certificates after yours so every browser trusts it.</p>
          <div className="ipam-fields">
            <Text label="Domain name" value={domain} onChange={setDomain} mono placeholder="noc.example.com" hint="The name people use to reach this server. The certificate must be made for it, or for a wildcard that covers it." />
            <Pem label="Certificate, with its chain" value={cert} onChange={setCert} placeholder={stored ? 'Saved. Paste a new one to replace it, or leave empty to keep it.' : '-----BEGIN CERTIFICATE-----'} hint={<PemFile label="Load from file…" onLoad={setCert} />} />
            <Pem label="Private key" value={key} onChange={setKey} placeholder={stored ? 'Saved. Leave empty to keep it.' : '-----BEGIN PRIVATE KEY-----'} hint={<><PemFile label="Load from file…" onLoad={setKey} /> Stored encrypted, and never shown again. It can't have a password.</>} />
          </div>
        </>
      )}
      {choice === 'self_signed' && (
        <>
          <p className="dim config-note">For a name only reachable inside your network, where Let's Encrypt can't check it. Browsers warn about it until you trust it on each computer.</p>
          <div className="ipam-fields">
            <Text label="Name or address" value={domain} onChange={setDomain} mono required placeholder="noc.corp.local" />
          </div>
        </>
      )}
      {act.isError && <div className="notice config-gap" role="alert">{errorText(act.error)}</div>}
      {back.isError && <div className="notice config-gap" role="alert">{errorText(back.error)}</div>}
      <div className="ipam-buttons config-gap">
        <button className="btn primary" disabled={act.isPending || info.issuing}>
          {act.isPending ? 'Working…' : choice === 'letsencrypt' ? 'Get certificate' : choice === 'own' ? (stored && !cert.trim() && !key.trim() ? 'Save domain' : 'Use this certificate') : 'Make certificate'}
        </button>
        {info.source !== 'installed' && <button type="button" className="btn" disabled={back.isPending} onClick={() => back.mutate()}>Go back to the installer's certificate</button>}
        <button type="button" className="btn" onClick={() => onDone('')}>Cancel</button>
      </div>
    </form>
  )
}

function HttpsCard() {
  const https = useQuery({
    queryKey: ['https'],
    queryFn: () => api.get<{ managed: boolean; info?: HttpsInfo }>('/platform/https'),
    refetchInterval: q => (q.state.data?.info?.issuing ? 2_000 : 30_000),
  })
  const [open, setOpen] = useState(false)
  const [done, setDone] = useState('')
  const form = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (open) form.current?.scrollIntoView({ block: 'nearest', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
  }, [open])
  if (https.isPending) return null
  if (https.isError) return <Card title="HTTPS certificate"><div className="notice" role="alert">{https.error.message}</div></Card>
  const { managed, info } = https.data
  if (!managed || !info) {
    return (
      <Card title="HTTPS certificate">
        <p className="dim" style={{ margin: 0 }}>Something in front of {brandName()} on this server, such as nginx, serves HTTPS, so its certificate is set there.</p>
      </Card>
    )
  }
  const c = info.certificate
  const state = certState(info)
  const names = c?.names?.length ? c.names.join(', ') : c?.subject
  return (
    <Card title="HTTPS certificate" note={SOURCE_LABEL[info.source]} action={!open && <button type="button" className="btn small" aria-expanded={open} onClick={() => { setOpen(true); setDone('') }}>Change <ChevronDown size={13} aria-hidden="true" /></button>}>
      {c && (
        <dl className="field-list">
          <div><dt>State</dt><dd><Status kind={state.kind}>{state.label}</Status></dd></div>
          {info.domain && <div><dt>Domain</dt><dd className="mono">{info.domain}</dd></div>}
          <div><dt>For</dt><dd className="mono">{names}</dd></div>
          <div><dt>Issued by</dt><dd>{c.self_signed ? 'Itself' : c.issuer}</dd></div>
          <div><dt>Valid until</dt><dd>{longDate(c.not_after)}</dd></div>
          <div><dt>SHA-256</dt><dd className="mono https-print">{c.fingerprint.match(/.{2}/g)?.join(':')}</dd></div>
        </dl>
      )}
      {info.issuing && <div className="path-callout config-gap" role="status"><span>Asking Let's Encrypt for a certificate for <strong>{info.issuing_domain}</strong>. This usually takes under a minute.</span></div>}
      {info.error && !info.issuing && <div className="notice config-gap" role="alert">{info.error}</div>}
      {done && <div className="path-callout good config-gap" role="status"><Status kind="good">Done</Status><span>{done}</span></div>}
      {info.source === 'letsencrypt' && info.http && info.http !== 'open' && <p className="dim config-note">{info.http}</p>}
      {open && <div className="config-gap https-form" ref={form}><HttpsForm info={info} onDone={message => { setOpen(false); setDone(message) }} /></div>}
    </Card>
  )
}

const FORMS: Record<string, string> = { listeners: 'Receiving from devices', ldap: 'LDAP or Active Directory', saml: 'SAML', oidc: 'OpenID Connect', oxidized: 'Configuration backup with Oxidized' }

export function SystemServices() {
  const config = useQuery({ queryKey: ['system-config'], queryFn: () => api.get<SystemConfig>('/platform/config'), refetchInterval: 5_000 })
  const [open, setOpen] = useState('')
  const panel = useRef<HTMLElement>(null)
  // The form opens below the cards, so bring it into view instead of leaving it off screen.
  useEffect(() => {
    if (open) panel.current?.scrollIntoView({ block: 'nearest', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
  }, [open])
  if (config.isPending) return <p role="status" className="loading">Loading…</p>
  if (config.isError) return <div className="notice" role="alert">{config.error.message}</div>
  const c = config.data
  const toggle = (name: string) => setOpen(previous => (previous === name ? '' : name))
  const service = (kind: string) => c.services[kind]
  const svcRow = (name: string, kind: string) => {
    const view = service(kind)
    const fixed = view?.status.state === 'fixed'
    return <Row name={name} state={stateOf(view)} error={view?.status.error} open={open === kind} onToggle={fixed ? undefined : () => toggle(kind)} />
  }
  const close = () => setOpen('')
  return (
    <>
      <div className="grid config-cards">
        <Card className="s4" title="Receiving from devices" action={<button type="button" className="btn small" aria-expanded={open === 'listeners'} onClick={() => toggle('listeners')}>Configure <ChevronDown size={13} aria-hidden="true" /></button>}>
          <div className="config-rows">
            <Row name="Syslog over UDP" state={listenerState(c.listeners.udp_enabled, c.status?.udp)} error={c.status?.udp.error} open={false} />
            <Row name="Syslog over TCP" state={listenerState(c.listeners.tcp_enabled, c.status?.tcp)} error={c.status?.tcp.error} open={false} />
            <Row name="Syslog over TLS" state={listenerState(c.listeners.tls_enabled, c.status?.tls)} error={c.status?.tls.error} open={false} />
            <Row name="SNMP traps" state={listenerState(c.listeners.trap_enabled, c.status?.traps)} error={c.status?.traps.error} open={false} />
            <Row name="NetFlow and IPFIX" state={listenerState(c.listeners.flow_enabled, c.status?.flows)} error={c.status?.flows.error} open={false} />
          </div>
          {!c.receives_here && <p className="dim config-note">This server doesn't run the receiving role, so another one does this.</p>}
        </Card>
        <Card className="s4" title="Sign-in">
          <div className="config-rows">{svcRow('LDAP or Active Directory', 'ldap')}{svcRow('SAML', 'saml')}{svcRow('OpenID Connect', 'oidc')}</div>
        </Card>
        <Card className="s4" title="Integrations">
          <div className="config-rows">{svcRow('Configuration backup with Oxidized', 'oxidized')}</div>
        </Card>
      </div>
      <HttpsCard />
      {!!c.status?.traps_refused?.length && (
        <Card title="Traps turned away" note="Since this server started">
          <p className="dim" style={{ marginTop: 0 }}>These addresses sent SNMP traps that weren't kept. A device's traps must come from the address it was added with, and carry the community or SNMPv3 user set on it.</p>
          <div className="tbl"><table>
            <thead><tr><th>From</th><th>Why</th><th className="num">Traps</th><th>Last</th></tr></thead>
            <tbody>{c.status.traps_refused.map(r => <tr key={r.address}><td className="mono">{r.address}</td><td>{r.reason}</td><td className="num">{count(r.traps)}</td><td className="nw">{ago(r.last_seen)}</td></tr>)}</tbody>
          </table></div>
        </Card>
      )}
      {open && (
        <section className="card config-panel" ref={panel}>
          <h2 className="panel-title">{FORMS[open]}</h2>
          {open === 'listeners' && <ListenersForm values={c.listeners} view={service('syslog_tls')} status={c.status} onClose={close} />}
          {open === 'ldap' && <LdapForm view={service('ldap')} onClose={close} />}
          {open === 'saml' && <SamlForm view={service('saml')} onClose={close} />}
          {open === 'oidc' && <OidcForm view={service('oidc')} onClose={close} />}
          {open === 'oxidized' && <OxidizedForm view={service('oxidized')} onClose={close} />}
        </section>
      )}
    </>
  )
}
