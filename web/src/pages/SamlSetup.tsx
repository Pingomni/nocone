import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, ExternalLink } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { Status } from '../components/ui'
import { SignInRules } from './SignInRules'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'
import { ago } from '../lib/format'
import type { SamlInfo, ServiceView } from '../lib/types'

const errorText = (error: unknown) => (error instanceof Error ? error.message : 'That didn\'t work.')
const day = (at: string) => new Date(at).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' })

type Provider = 'microsoft' | 'other'
const MICROSOFT = /^https:\/\/(login\.microsoftonline\.(com|us)|login\.partner\.microsoftonline\.cn|sts\.windows\.net)\//i

function CopyValue({ label, value, note }: { label: string; value: string; note?: string }) {
  const [copied, setCopied] = useState(false)
  // The clipboard is only there over HTTPS. The value can always be selected by hand.
  const copy = () => navigator.clipboard?.writeText(value).then(() => { setCopied(true); setTimeout(() => setCopied(false), 2000) }, () => {})
  return (
    <div className="saml-value">
      <div><span className="saml-value-label">{label}</span><code>{value}</code>{note && <small className="dim">{note}</small>}</div>
      <button type="button" className="btn small" onClick={copy} aria-label={`Copy ${label}`}>{copied ? <Check size={13} aria-hidden="true" /> : <Copy size={13} aria-hidden="true" />} <span aria-live="polite">{copied ? 'Copied' : 'Copy'}</span></button>
    </div>
  )
}

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return <li className="saml-step"><span className="saml-step-n" aria-hidden="true">{n}</span><div className="saml-step-body"><h3>{title}</h3>{children}</div></li>
}

function SamlNow({ view, info }: { view?: ServiceView; info?: SamlInfo }) {
  if (view?.status.state === 'error') return <div className="notice saml-now" role="alert"><strong>SAML isn't working.</strong> {view.status.error}</div>
  if (!info) return null
  const left = info.cert_expires ? (Date.parse(info.cert_expires) - Date.now()) / 86_400_000 : null
  const ok = info.last_success, bad = info.last_failure
  const badLast = bad && (!ok || Date.parse(bad.at) > Date.parse(ok.at))
  return (
    <div className="saml-now">
      <dl className="saml-facts">
        <div><dt>Provider</dt><dd className="mono">{info.entity_id}</dd></div>
        <div><dt>Its certificate</dt><dd>{left === null ? 'None' : left < 0 ? <Status kind="critical">Expired {day(info.cert_expires!)}</Status> : left < 30 ? <Status kind="warning">Until {day(info.cert_expires!)}</Status> : `Until ${day(info.cert_expires!)}`}</dd></div>
        <div><dt>Metadata read</dt><dd>{ago(info.read_at)}{info.from_address ? '' : ', from pasted text'}</dd></div>
        <div><dt>Last sign-in</dt><dd>{ok ? `${ok.user}, ${ago(ok.at)}` : 'None since the server started'}</dd></div>
      </dl>
      {!info.from_address && left !== null && left < 60 && <p className="config-note">Pasted metadata isn't updated by itself. Use the metadata address instead, or paste it again when the provider replaces its certificate.</p>}
      {info.refresh_error && <div className="notice config-gap"><strong>The metadata couldn't be read again:</strong> {info.refresh_error}. The copy from {ago(info.read_at)} is still used.</div>}
      {bad && badLast && (
        <div className="notice config-gap" role="status"><strong>Last failed sign-in, {ago(bad.at)}:</strong> {bad.reason}{bad.detail && <details className="saml-detail"><summary>Technical detail</summary><code>{bad.detail}</code></details>}</div>
      )}
    </div>
  )
}

function MicrosoftGuide({ metadataHint }: { metadataHint: string }) {
  return (
    <details className="saml-guide">
      <summary>Step-by-step guide for Microsoft Entra ID (Azure AD)</summary>
      <p className="dim">You need to be at least a Cloud Application Administrator in Microsoft Entra.</p>
      <h4>Create the application</h4>
      <ol>
        <li>Open the <a href="https://entra.microsoft.com" target="_blank" rel="noreferrer">Microsoft Entra admin center <ExternalLink size={12} aria-hidden="true" /></a> and go to <b>Entra ID</b>, <b>Enterprise apps</b>, <b>All applications</b>.</li>
        <li>Choose <b>New application</b>, then <b>Create your own application</b>. Name it {brandName()}, choose <b>Integrate any other application you don't find in the gallery (Non-gallery)</b>, and create it.</li>
        <li>In the application, open <b>Single sign-on</b> and choose <b>SAML</b>.</li>
      </ol>
      <h4>Basic SAML Configuration</h4>
      <ol start={4}>
        <li>Choose <b>Edit</b>. Copy the three values from step 1 on this page into <b>Identifier (Entity ID)</b>, <b>Reply URL</b> and <b>Sign on URL</b>. Leave <b>Relay State</b> and <b>Logout URL</b> empty, and save.</li>
        <li>Under <b>Attributes &amp; Claims</b>, the defaults work. {brandName()} uses the <b>name</b> claim (the user principal name) as the username, and shows the display name.</li>
        <li>Under <b>SAML Certificates</b>, copy <b>App Federation Metadata Url</b> and paste it {metadataHint}.</li>
      </ol>
      <h4>Choose who can sign in</h4>
      <ol start={7}>
        <li>Open <b>Users and groups</b> in the application and add the people or groups. With <b>Assignment required</b> on (under <b>Properties</b>), nobody else can sign in. Adding groups needs a paid Entra plan.</li>
      </ol>
      <h4>Give access by group (optional)</h4>
      <ol start={8}>
        <li>Under <b>Attributes &amp; Claims</b>, choose <b>Add a group claim</b>, then <b>Groups assigned to the application</b> with <b>Group ID</b> as the source attribute, and save.</li>
        <li>Copy each group's <b>Object ID</b> from <b>Groups</b> in Entra, and add a rule for it in step 3 on this page: the tenant, role and devices its members get.</li>
      </ol>
      <h4>Turn it on</h4>
      <ol start={10}>
        <li>Here, press <b>Test without saving</b>, then turn it on and <b>Save</b>.</li>
        <li>Open a private browser window, go to the sign-in page, and use the Microsoft button. Keep this window signed in until it works.</li>
      </ol>
      <h4>If Microsoft or {brandName()} shows an error</h4>
      <dl className="saml-errors">
        <div><dt>AADSTS700016</dt><dd>The Identifier (Entity ID) in Entra isn't exactly the one above.</dd></div>
        <div><dt>AADSTS50011</dt><dd>The Reply URL in Entra isn't exactly the one above.</dd></div>
        <div><dt>AADSTS50105</dt><dd>The person isn't assigned to the application. Add them under Users and groups.</dd></div>
        <div><dt>"Sign-in timed out"</dt><dd>The sign-in didn't start here. Check the Sign on URL, and that the browser allows cookies for this site.</dd></div>
        <div><dt>"A local account already uses this username"</dt><dd>A local account has the same name as the person's Microsoft account. Rename or delete it.</dd></div>
        <div><dt>"Sign-in failed"</dt><dd>The reason is shown at the top of this page once SAML is on.</dd></div>
      </dl>
    </details>
  )
}

export function SamlSetup({ view, info, onClose }: { view?: ServiceView; info?: SamlInfo; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [provider, setProvider] = useState<Provider>(() => (view?.metadata_url ? MICROSOFT.test(view.metadata_url) : view?.metadata_xml ? /sts\.windows\.net|microsoftonline/.test(view.metadata_xml) : true) ? 'microsoft' : 'other')
  const [enabled, setEnabled] = useState(view?.enabled ?? false)
  const [root, setRoot] = useState(view?.root_url || window.location.origin)
  const [source, setSource] = useState<'url' | 'xml'>(view?.metadata_xml ? 'xml' : 'url')
  const [url, setUrl] = useState(view?.metadata_url ?? '')
  const [xml, setXml] = useState(view?.metadata_xml ?? '')
  const [tenant, setTenant] = useState(view?.tenant ?? 'Default')
  const [role, setRole] = useState(view?.role ?? '')
  const [label, setLabel] = useState(view?.label ?? '')
  const [fileError, setFileError] = useState('')
  const ms = provider === 'microsoft'
  const base = root.trim().replace(/\/+$/, '')
  // Only the chosen one is sent: the server would otherwise use old pasted text over a new address.
  const body = { enabled, root_url: base, metadata_url: source === 'url' ? url.trim() : '', metadata_xml: source === 'xml' ? xml : '', tenant, role, label: label.trim() || (ms ? 'Sign in with Microsoft' : '') }
  const save = useMutation({
    mutationFn: () => api.put('/platform/config/saml', body),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['system-config'] }); onClose() },
  })
  const test = useMutation({ mutationFn: () => api.post<{ message: string }>('/platform/config/saml/test', { ...body, enabled: true }) })
  const readFile = async (file?: File) => {
    if (!file) return
    if (file.size > 2 << 20) return setFileError('That file is too big to be metadata.')
    setFileError('')
    setXml(await file.text())
  }
  const commonMetadata = ms && source === 'url' && MICROSOFT.test(url) && !/[?&]appid=/i.test(url)
  return (
    <form className="saml" onSubmit={e => { e.preventDefault(); if (e.target === e.currentTarget) save.mutate() /* React also passes on the rule drawer's submit */ }}>
      <SamlNow view={view} info={view?.enabled ? info : undefined} />
      <fieldset className="field monitor-mode">
        <legend>Identity provider</legend>
        <div className="segmented" role="radiogroup" aria-label="Identity provider">
          {([['microsoft', 'Microsoft Entra ID'], ['other', 'Another provider']] as [Provider, string][]).map(([value, text]) => <label key={value} className={provider === value ? 'on' : ''}><input type="radio" name="saml-provider" value={value} checked={provider === value} onChange={() => setProvider(value)} />{text}</label>)}
        </div>
      </fieldset>
      {ms && <MicrosoftGuide metadataHint="in step 2 on this page" />}
      <ol className="saml-steps">
        <Step n={1} title={ms ? 'Copy these into Basic SAML Configuration' : 'Give these to the provider'}>
          <label className="ipam-field saml-narrow"><span>This server's address</span><input className="input mono" required={enabled} autoComplete="off" spellCheck={false} value={root} onChange={e => setRoot(e.target.value)} /><small className="dim">The address people open in their browser. SAML needs https://.</small></label>
          <div className="saml-values">
            <CopyValue label={ms ? 'Identifier (Entity ID)' : 'Entity ID'} value={`${base}/api/v1/auth/saml/metadata`} note={ms ? undefined : 'Also the metadata address, once SAML is on.'} />
            <CopyValue label={ms ? 'Reply URL (Assertion Consumer Service URL)' : 'Reply address (ACS)'} value={`${base}/api/v1/auth/saml/acs`} />
            <CopyValue label={ms ? 'Sign on URL' : 'Start address'} value={`${base}/api/v1/auth/saml/start`} note={ms ? 'Makes the My Apps tile and Entra\'s Test button work.' : 'Where a tile in the provider\'s portal should point.'} />
          </div>
          {!ms && <p className="dim config-note">The provider must send a persistent name ID, the same at every sign-in.</p>}
        </Step>
        <Step n={2} title={ms ? 'Paste the App Federation Metadata Url' : 'Add the provider\'s metadata'}>
          <div className="seg" role="group" aria-label="Metadata from">
            <button type="button" aria-pressed={source === 'url'} onClick={() => setSource('url')}>Address</button>
            <button type="button" aria-pressed={source === 'xml'} onClick={() => setSource('xml')}>XML file or text</button>
          </div>
          {source === 'url' ? (
            <label className="ipam-field config-gap"><span>{ms ? 'App Federation Metadata Url' : 'Metadata address'}</span><input className="input mono" required={enabled} autoComplete="off" spellCheck={false} placeholder={ms ? 'https://login.microsoftonline.com/…/federationmetadata.xml?appid=…' : 'https://idp.example.com/metadata'} value={url} onChange={e => setUrl(e.target.value)} /><small className="dim">Best choice: it's read again every few hours, so a replaced certificate is picked up by itself.</small></label>
          ) : (
            <div className="config-gap">
              <label className="btn small https-file">Choose a file<input type="file" accept=".xml,application/xml,text/xml" onChange={e => { void readFile(e.target.files?.[0]); e.target.value = '' }} /></label>
              {fileError && <div className="notice config-gap" role="alert">{fileError}</div>}
              <label className="ipam-field config-gap"><span>Metadata</span><textarea className="input mono" rows={5} required={enabled} spellCheck={false} placeholder="<EntityDescriptor …" value={xml} onChange={e => setXml(e.target.value)} /><small className="dim">{ms ? 'In Entra this is Federation Metadata XML, under SAML Certificates. ' : ''}Paste it again whenever the provider replaces its certificate.</small></label>
            </div>
          )}
          {commonMetadata && <div className="notice config-gap" role="status">This address has no <code>appid</code>, so it may list other certificates than your application's. Copy App Federation Metadata Url from the application itself.</div>}
        </Step>
        <Step n={3} title="Choose who gets access to what">
          <SignInRules microsoft={ms} />
          <h4 className="saml-sub">People no rule matches</h4>
          <div className="ipam-fields">
            <label className="ipam-field"><span>They get</span><select className="input" value={role} onChange={e => setRole(e.target.value)}><option value="">Viewer (read only)</option><option value="operator">Operator</option><option value="none">No access: refuse them</option></select><small className="dim">Refusing is safest once your rules cover everyone.</small></label>
            <label className="ipam-field"><span>In tenant</span><input className="input" disabled={role === 'none'} value={tenant} onChange={e => setTenant(e.target.value)} /></label>
            <label className="ipam-field"><span>Button text</span><input className="input" placeholder={ms ? 'Sign in with Microsoft' : 'Sign in with single sign-on'} value={label} onChange={e => setLabel(e.target.value)} /></label>
          </div>
        </Step>
        <Step n={4} title="Test and turn on">
          <label className="ipam-check"><input type="checkbox" checked={enabled} onChange={e => setEnabled(e.target.checked)} /> Offer this on the sign-in page</label>
          <p className="dim config-note">Local accounts keep their own password, so you can still get in if the provider is down. {view?.has_secret ? 'A signing certificate is saved.' : `${brandName()} makes its own signing certificate when you save it turned on.`}</p>
          {test.isError && <div className="notice config-gap" role="alert">{errorText(test.error)}</div>}
          {test.data && <div className="path-callout good config-gap" role="status"><Status kind="good">Works</Status><span>{test.data.message}</span></div>}
          {save.isError && <div className="notice config-gap" role="alert">{errorText(save.error)}</div>}
          <div className="ipam-buttons config-gap">
            <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
            <button type="button" className="btn" disabled={test.isPending} onClick={() => test.mutate()}>{test.isPending ? 'Testing…' : 'Test without saving'}</button>
            <button type="button" className="btn" onClick={onClose}>Cancel</button>
          </div>
        </Step>
      </ol>
    </form>
  )
}
