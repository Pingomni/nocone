import { useQuery } from '@tanstack/react-query'
import { Card, usePageTitle } from '../components/ui'
import { api } from '../lib/api'

interface Toggle {
  name: string
  on: boolean
}

interface ServerSettings {
  roles: string[]
  session_idle_hours: number
  session_max_hours: number
  secure_cookies: boolean
  built_in_tls: boolean
  trusted_proxies: number
  metric_spool: boolean
  prometheus_endpoint: boolean
  tracing: boolean
  listeners: Toggle[]
  sign_in: Toggle[]
  integrations: Toggle[]
}

const onOff = (on: boolean) => (on ? 'On' : 'Off')

function Toggles({ title, items }: { title: string; items: Toggle[] }) {
  return (
    <Card className="s4" title={title}>
      <dl className="facts" style={{ gridTemplateColumns: 'minmax(0, 1fr)' }}>
        {items.map(item => <div key={item.name}><dt>{item.name}</dt><dd>{onOff(item.on)}</dd></div>)}
      </dl>
    </Card>
  )
}

export function Settings() {
  usePageTitle('Settings')
  const settings = useQuery({ queryKey: ['settings'], queryFn: () => api.get<ServerSettings>('/platform/settings') })
  const s = settings.data
  return (
    <>
      <div className="head"><h1>Settings<span className="sub">How this installation is set up. To change these, edit the server's configuration file and restart it.</span></h1></div>
      {settings.isPending && <p role="status">Loading…</p>}
      {settings.isError && <div className="notice" role="alert">{settings.error.message}</div>}
      {s && (
        <div className="grid">
          <Card className="s12" title="This server">
            <dl className="facts">
              <div><dt>Runs</dt><dd>{s.roles.join(', ') || 'Nothing'}</dd></div>
              <div><dt>Signed out after idle</dt><dd>{s.session_idle_hours} hours</dd></div>
              <div><dt>Longest session</dt><dd>{s.session_max_hours} hours</dd></div>
              <div><dt>Secure cookies</dt><dd>{onOff(s.secure_cookies)}</dd></div>
              <div><dt>Built-in HTTPS</dt><dd>{onOff(s.built_in_tls)}</dd></div>
              <div><dt>Trusted proxies</dt><dd>{s.trusted_proxies}</dd></div>
              <div><dt>Metrics held on disk during outages</dt><dd>{onOff(s.metric_spool)}</dd></div>
              <div><dt>Prometheus endpoint</dt><dd>{onOff(s.prometheus_endpoint)}</dd></div>
              <div><dt>Tracing</dt><dd>{onOff(s.tracing)}</dd></div>
            </dl>
          </Card>
          <Toggles title="Receiving from devices" items={s.listeners} />
          <Toggles title="Sign-in" items={s.sign_in} />
          <Toggles title="Integrations" items={s.integrations} />
        </div>
      )}
    </>
  )
}
