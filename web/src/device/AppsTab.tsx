import { useContext, useState } from 'react'
import { Status, Tile } from '../components/ui'
import { APP_LOGOS } from '../lib/appLogos'
import { appFor, RUNTIMES, type AppInfo } from '../lib/apps'
import { ago, count } from '../lib/format'
import type { DeviceEvent, Entity } from '../lib/types'
import { ThemeContext } from '../theme'
import { EventLog } from './ActivityLog'
import { PeriodRow } from './PeriodGraphs'

/** A figure as people read it: bytes, percentages and rates in their usual sizes. */
export function figure(value: number | null | undefined, unit: string): string {
  if (value == null || !Number.isFinite(value)) return '–'
  const short = (n: number) => (n >= 1e9 ? `${(n / 1e9).toFixed(1)} G` : n >= 1e6 ? `${(n / 1e6).toFixed(1)} M` : n >= 1e4 ? `${(n / 1e3).toFixed(1)} k` : n >= 100 || Number.isInteger(n) ? `${Math.round(n)} ` : `${n.toFixed(n < 1 ? 2 : 1)} `)
  if (unit === '%') return `${value.toFixed(value < 10 ? 1 : 0)}%`
  if (unit === 'B') return `${short(value)}B`.replace(/ B$/, ' B')
  if (unit === 'MB') return value >= 1024 ? `${(value / 1024).toFixed(1)} GB` : `${value.toFixed(value < 10 ? 1 : 0)} MB`
  return `${short(value)}${unit}`.trim()
}

export function AppLogo({ app, name, logoKey, size = 34 }: { app?: AppInfo; name: string; logoKey?: string; size?: number }) {
  const theme = useContext(ThemeContext)
  const key = logoKey ?? app?.logo
  const logo = key ? APP_LOGOS[key] : undefined
  if (!logo) return <span className="app-logo app-logo-initial" style={{ width: size, height: size, fontSize: size * 0.45 }} aria-hidden="true">{(app?.title ?? name).charAt(0).toUpperCase()}</span>
  const color = (theme === 'dark' ? logo.dark : logo.light) ?? 'var(--ink)'
  return (
    <span className="app-logo" style={{ width: size, height: size }}>
      <svg viewBox={logo.viewBox} width={size * 0.7} height={size * 0.7} fill={color} role="img" aria-label={logo.title}><path d={logo.d} /></svg>
    </span>
  )
}

interface AppView {
  service: Entity
  app?: AppInfo
  usage: Record<string, Entity>
  figures: Entity[]
  version?: Entity
}

function appViews(entities: Entity[]): AppView[] {
  const services = entities.filter(e => e.kind === 'service')
  const metrics = entities.filter(e => e.kind === 'app_metric')
  const versions = new Map(entities.filter(e => e.kind === 'app_version').map(e => [e.attrs?.unit, e]))
  return services.map(service => {
    const app = appFor(service.name)
    const usage: Record<string, Entity> = {}
    for (const m of metrics) if (m.attrs?.source === 'systemd' && m.attrs?.app === service.name) usage[m.attrs.metric ?? ''] = m
    const figures = app ? metrics.filter(m => m.attrs?.source !== 'systemd' && m.attrs?.app === app.id) : []
    const order = app?.highlights ?? []
    figures.sort((a, b) => ((order.indexOf(a.attrs.metric) + 1 || 99) - (order.indexOf(b.attrs.metric) + 1 || 99)) || a.name.localeCompare(b.name))
    return { service, app, usage, figures, version: versions.get(service.name) }
  }).sort((a, b) => Number(a.service.state === 'ok') - Number(b.service.state === 'ok') || (a.app ? 0 : 1) - (b.app ? 0 : 1) || (a.app?.title ?? a.service.name).localeCompare(b.app?.title ?? b.service.name))
}

function AppCard({ view, open, onOpen }: { view: AppView; open: boolean; onOpen: () => void }) {
  const { service, app, usage, figures, version } = view
  const since = service.attrs?.since ? new Date(Number(service.attrs.since) * 1000).toISOString() : null
  const kind = service.state === 'ok' ? 'good' : service.state === 'warning' ? 'warning' : 'critical'
  return (
    <button type="button" className={`app-card${open ? ' open' : ''} ${kind}`} aria-expanded={open} onClick={onOpen}>
      <span className="app-card-head">
        <AppLogo app={app} name={service.name} />
        <span className="app-card-name">
          <strong>{app?.title ?? service.name}{version?.attrs?.version && <span className="app-card-version"> {version.attrs.version}</span>}</strong>
          <small>{app && app.title.toLowerCase() !== service.name ? service.name : app?.group ?? 'Installed service'}</small>
        </span>
        <Status kind={kind}>{service.state_text || service.state}</Status>
      </span>
      <span className="app-card-figures">
        <span><small>Processor</small>{figure(usage.cpu?.value, '%')}</span>
        <span><small>Memory</small>{figure(usage.memory?.value, 'MB')}</span>
        {figures.slice(0, 2).map(f => <span key={f.id}><small>{f.name}</small>{figure(f.value, f.unit)}</span>)}
        {figures.length < 2 && <span><small>Threads</small>{figure(usage.tasks?.value, '')}</span>}
      </span>
      <span className="app-card-foot">{service.state === 'ok' && since ? `Up ${ago(since).replace(' ago', '')}` : service.state_text}{service.attrs?.restarted_at ? ` · restarted ${ago(service.attrs.restarted_at)}` : ''}</span>
    </button>
  )
}

function AppDetail({ deviceId, view }: { deviceId: string; view: AppView }) {
  const { service, app, usage, figures, version } = view
  const graph = (e: Entity, title: string, unit: string) => (
    <PeriodRow key={e.id} title={`${app?.title ?? service.name}: ${title}`} path={`/devices/${deviceId}/metrics?kind=entities&ids=${e.id}`} fmt={v => figure(v, unit)} unit="value" suffix={unit} yMax={unit === '%' && title === 'processor' ? undefined : undefined} fit />
  )
  return (
    <section className="card app-detail">
      <div className="app-detail-head">
        <AppLogo app={app} name={service.name} size={44} />
        <div>
          <h2>{app?.title ?? service.name}</h2>
          {version?.attrs?.version && <p className="app-version">Version {version.attrs.version}<span className="dim">, from package {version.attrs.package} {version.attrs.package_version}</span></p>}
          <p className="dim">Service {service.name} · PID {service.attrs?.pid ?? '–'} · {service.attrs?.restarts ?? 0} automatic restarts{service.attrs?.restarted_at ? ` · last restarted ${new Date(service.attrs.restarted_at).toLocaleString()}` : ''}</p>
        </div>
      </div>
      {app && figures.length === 0 && app.setup && (
        <p className="app-setup"><strong>Only processor and memory so far.</strong> To see {app.title}’s own figures: {app.setup} Settings go in /etc/snmp/nocone-apps.conf on the server.</p>
      )}
      {figures.map(f => graph(f, f.name, f.unit))}
      {usage.cpu && graph(usage.cpu, 'processor', '%')}
      {usage.memory && graph(usage.memory, 'memory', 'MB')}
      {usage.tasks && graph(usage.tasks, 'threads', '')}
      {!usage.cpu && !figures.length && <p className="dim">Collecting data. The first figures appear after two polls.</p>}
    </section>
  )
}

// The language runtimes installed, newest of each first, with how many of their processes are running.
function Runtimes({ entities }: { entities: Entity[] }) {
  const list = entities.filter(e => e.kind === 'runtime').sort((a, b) =>
    (RUNTIMES[a.attrs?.runtime]?.title ?? '').localeCompare(RUNTIMES[b.attrs?.runtime]?.title ?? '') ||
    (b.attrs?.version ?? '').localeCompare(a.attrs?.version ?? '', undefined, { numeric: true }))
  if (!list.length) return null
  return (
    <section className="card runtimes">
      <h2 className="panel-title">Languages and runtimes <small className="dim">installed on this server</small></h2>
      <ul className="runtime-grid">
        {list.map(r => {
          const info = RUNTIMES[r.attrs?.runtime]
          const running = r.value ?? 0
          return (
            <li key={r.id} className="runtime">
              <AppLogo name={info?.title ?? r.name} logoKey={info?.logo} size={38} />
              <span className="runtime-text">
                <strong>{info?.title ?? r.name} <span className="runtime-version">{r.attrs?.version}</span></strong>
                <small>{running > 0 ? `${count(running)} ${running === 1 ? 'process' : 'processes'} running` : 'Installed, not running'}</small>
                <small className="dim mono" title={info?.about}>{r.attrs?.path}</small>
              </span>
            </li>
          )
        })}
      </ul>
    </section>
  )
}

// The applications a server runs, how busy each one is, and what's happened to them.
export function AppsTab({ deviceId, entities, events }: { deviceId: string; entities: Entity[]; events: DeviceEvent[] }) {
  const views = appViews(entities)
  const [chosen, setChosen] = useState<string | null>(null)
  const services = views.map(v => v.service)
  const down = services.filter(s => s.state !== 'ok')
  const day = Date.now() - 86_400_000
  const restartedToday = services.filter(s => s.attrs?.restarted_at && new Date(s.attrs.restarted_at).getTime() > day)
  const names = services.map(s => s.name)
  const history = events.filter(e => /^Service .+ restarted$/.test(e.message) || names.some(n => e.message.startsWith(`${n} is now `)))
  const cpu = views.reduce((sum, v) => sum + (v.usage.cpu?.value ?? 0), 0)
  const memory = views.reduce((sum, v) => sum + (v.usage.memory?.value ?? 0), 0)
  const open = views.find(v => v.service.id === chosen)
  return (
    <>
      <div className="apps-tiles">
        <Tile className="" label="Apps running" value={`${count(services.length - down.length)} of ${count(services.length)}`} detail={down.length ? `${count(down.length)} not running` : 'All running'} />
        <Tile className="" label="Processor, all apps" value={figure(cpu, '%')} detail="Of one core" />
        <Tile className="" label="Memory, all apps" value={figure(memory, 'MB')} detail="As systemd counts it" />
        <Tile className="" label="Restarted in 24 hours" value={count(restartedToday.length)} detail={restartedToday.length ? restartedToday.map(s => s.name).join(', ') : 'None'} />
      </div>
      <div className="app-grid">
        {views.map(v => <AppCard key={v.service.id} view={v} open={v.service.id === chosen} onOpen={() => setChosen(v.service.id === chosen ? null : v.service.id)} />)}
      </div>
      {open ? <AppDetail deviceId={deviceId} view={open} /> : views.length > 0 && <p className="dim apps-note">Choose an app for its graphs. Processor and memory come from systemd for every app; an app’s own figures appear once it’s set up for them.</p>}
      <Runtimes entities={entities} />
      <section className="card apps-history">
        <h2 className="panel-title">What happened <small className="dim">restarts, stops and starts</small></h2>
        <EventLog events={history} limit={30} />
      </section>
    </>
  )
}
