import { useCallback, useState, type ReactNode } from 'react'
import ReactGridLayout, { useContainerWidth, verticalCompactor, type Layout } from 'react-grid-layout'
import 'react-grid-layout/css/styles.css'
import { EChart } from './charts/EChart'
import { Topology } from './charts/Topology'
import { UPlotChart, type Series } from './charts/UPlotChart'
import { alertHours, alertsCritical, alertsSerious, alertsWarning, cpuFra, cpuLon, cpuNyc, hoursOfDay, siteUse, sites, times, topoEdges, topoNodes, trafficIn, trafficOut } from './data'
import { applyTheme, heatRamp, token, type Theme } from './theme'

const STORE_KEY = 'nocone-layout-v1'
const DEFAULT_LAYOUT: Layout = [
  { i: 'hero', x: 0, y: 0, w: 4, h: 4 },
  { i: 'devices', x: 4, y: 0, w: 2, h: 4 },
  { i: 'alerts', x: 6, y: 0, w: 2, h: 4 },
  { i: 'ports', x: 8, y: 0, w: 2, h: 4 },
  { i: 'polls', x: 10, y: 0, w: 2, h: 4 },
  { i: 'traffic', x: 0, y: 4, w: 7, h: 10, minW: 3, minH: 6 },
  { i: 'topology', x: 7, y: 4, w: 5, h: 10, minW: 3, minH: 6 },
  { i: 'cpu', x: 0, y: 14, w: 4, h: 9, minW: 3, minH: 6 },
  { i: 'raised', x: 4, y: 14, w: 4, h: 9, minW: 3, minH: 6 },
  { i: 'heat', x: 8, y: 14, w: 4, h: 9, minW: 3, minH: 6 },
]

function loadLayout(): Layout {
  try {
    const saved = localStorage.getItem(STORE_KEY)
    if (saved) return JSON.parse(saved) as Layout
  } catch {
    // Storage can be blocked; the default layout still works.
  }
  return DEFAULT_LAYOUT
}

function saveLayout(layout: Layout | null) {
  try {
    if (layout) localStorage.setItem(STORE_KEY, JSON.stringify(layout))
    else localStorage.removeItem(STORE_KEY)
  } catch {
    // Not saved this session.
  }
}

const stacked = (layout: Layout): Layout => {
  let y = 0
  return [...layout]
    .sort((a, b) => a.y - b.y || a.x - b.x)
    .map(item => {
      const h = item.i === 'hero' ? 4 : item.h <= 4 ? 3 : item.i === 'topology' ? 16 : 10
      const out = { ...item, x: 0, y, w: 12, h, minW: undefined }
      y += h
      return out
    })
}

function BrandIcon() {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true">
      <defs>
        <linearGradient id="brand-g" x1="0" y1="0" x2="64" y2="64" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#0d7f78" />
          <stop offset="1" stopColor="#155e75" />
        </linearGradient>
      </defs>
      <rect width="64" height="64" rx="15" fill="url(#brand-g)" />
      <g transform="translate(8.3 8.3) scale(.74)">
        <path d="M9 13L31 32M9 51L31 32M9 32H57" fill="none" stroke="#fff" strokeWidth="7" strokeLinecap="round" strokeLinejoin="round" />
        <circle cx="9" cy="13" r="5" fill="#fff" />
        <circle cx="9" cy="32" r="5" fill="#fff" />
        <circle cx="9" cy="51" r="5" fill="#fff" />
        <circle cx="57" cy="32" r="6" fill="#5eead4" />
      </g>
    </svg>
  )
}

function Card({ title, note, table, children }: { title: string; note?: string; table?: ReactNode; children: ReactNode }) {
  const [showTable, setShowTable] = useState(false)
  return (
    <section className="card">
      <div className="card-head handle">
        <h2>{title}</h2>
        {note && <span className="note">{note}</span>}
        {table && (
          <button className="btn small" aria-pressed={showTable} onClick={() => setShowTable(v => !v)}>
            {showTable ? 'Chart' : 'Table'}
          </button>
        )}
      </div>
      <div className="card-body">{showTable ? <div className="table-view">{table}</div> : children}</div>
    </section>
  )
}

function Tile({ label, value, delta, hero }: { label: string; value: string; delta: ReactNode; hero?: boolean }) {
  return (
    <section className={`card tile handle ${hero ? 'hero' : ''}`}>
      <div className="label">{label}</div>
      <div className="value">{value}</div>
      <div className="delta">{delta}</div>
    </section>
  )
}

function SeriesTable({ series, fmt }: { series: Series[]; fmt: (v: number) => string }) {
  const rows: number[] = []
  for (let i = times.length - 1; i >= 0; i -= 60) rows.push(i)
  return (
    <table>
      <thead><tr><th>Hour (UTC)</th>{series.map(s => <th key={s.name} className="num">{s.name}</th>)}</tr></thead>
      <tbody>
        {rows.map(i => (
          <tr key={i}>
            <td>{new Date(times[i] * 1000).toISOString().slice(5, 16).replace('T', ' ')}</td>
            {series.map(s => <td key={s.name} className="num">{fmt(s.values[i])}</td>)}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function tooltipBase() {
  return {
    backgroundColor: token('--surface'),
    borderColor: token('--grid'),
    textStyle: { color: token('--ink'), fontSize: 12 },
  }
}

const trafficSeries: Series[] = [
  { name: 'Inbound', colorVar: '--series-1', values: trafficIn },
  { name: 'Outbound', colorVar: '--series-2', values: trafficOut },
]
const cpuSeries: Series[] = [
  { name: 'lon-core-rtr-01', colorVar: '--series-1', values: cpuLon },
  { name: 'fra-core-rtr-01', colorVar: '--series-2', values: cpuFra },
  { name: 'nyc-core-rtr-01', colorVar: '--series-3', values: cpuNyc },
]
const gbps = (v: number) => `${v.toFixed(1)} Gbps`
const pct = (v: number) => `${Math.round(v)}%`

const raisedSeries = [
  { name: 'Warning', colorVar: '--warning', values: alertsWarning },
  { name: 'Serious', colorVar: '--serious', values: alertsSerious },
  { name: 'Critical', colorVar: '--critical', values: alertsCritical },
]

export default function App() {
  const [theme, setTheme] = useState<Theme>(() => {
    applyTheme('dark')
    return 'dark'
  })
  const [range, setRange] = useState(7 * 86400)
  const [layout, setLayout] = useState<Layout>(loadLayout)
  const [drawn, setDrawn] = useState<{ ms: number; points: number } | null>(null)
  const { width, containerRef, mounted } = useContainerWidth()
  const narrow = width > 0 && width < 900

  const toggleTheme = () => {
    const next = theme === 'dark' ? 'light' : 'dark'
    applyTheme(next)
    setTheme(next)
  }

  const raisedOption = useCallback(() => {
    const surface = token('--surface')
    const axis = token('--axis')
    return {
      aria: { enabled: true },
      animation: false,
      grid: { left: 30, right: 8, top: 10, bottom: 24 },
      tooltip: { trigger: 'axis', axisPointer: { type: 'shadow', shadowStyle: { color: token('--accent-wash') } }, ...tooltipBase() },
      xAxis: { type: 'category', data: alertHours, axisLine: { lineStyle: { color: token('--base') } }, axisTick: { show: false }, axisLabel: { color: axis, fontSize: 11 } },
      yAxis: { type: 'value', max: 20, interval: 5, splitLine: { lineStyle: { color: token('--grid') } }, axisLabel: { color: axis, fontSize: 11 } },
      series: raisedSeries.map((s, k) => ({
        name: s.name,
        type: 'bar',
        stack: 'alerts',
        barMaxWidth: 24,
        itemStyle: { color: token(s.colorVar), borderColor: surface, borderWidth: 1 },
        data: s.values.map((v, i) => {
          const isTop = raisedSeries.slice(k + 1).every(u => u.values[i] === 0)
          return { value: v, itemStyle: { borderRadius: isTop ? [4, 4, 0, 0] : 0 } }
        }),
      })),
    }
  }, [])

  const heatOption = useCallback(() => {
    const axis = token('--axis')
    return {
      aria: { enabled: true },
      animation: false,
      grid: { left: 70, right: 8, top: 6, bottom: 62 },
      tooltip: {
        ...tooltipBase(),
        formatter: (p: { value: [number, number, number] }) => `${sites[p.value[1]]}, ${hoursOfDay[p.value[0]]}:00 UTC<br/><b>${p.value[2]}% peak use</b>`,
      },
      xAxis: { type: 'category', data: hoursOfDay, axisLine: { show: false }, axisTick: { show: false }, splitArea: { show: false }, axisLabel: { color: axis, fontSize: 11, interval: 3 } },
      yAxis: { type: 'category', data: sites, inverse: true, axisLine: { show: false }, axisTick: { show: false }, splitArea: { show: false }, axisLabel: { color: token('--ink2'), fontSize: 12 } },
      visualMap: { min: 0, max: 100, orient: 'horizontal', left: 70, bottom: 4, itemHeight: 140, itemWidth: 10, calculable: false, text: ['100%', '0%'], textStyle: { color: axis, fontSize: 11 }, inRange: { color: heatRamp(document.documentElement.dataset.theme as Theme) } },
      series: [{ type: 'heatmap', data: siteUse, itemStyle: { borderColor: token('--surface'), borderWidth: 2, borderRadius: 3 }, emphasis: { itemStyle: { borderColor: token('--ink') } } }],
    }
  }, [])

  const handleDrawn = useCallback((ms: number, points: number) => setDrawn({ ms, points }), [])

  const cards: Record<string, ReactNode> = {
    hero: <Tile hero label="Network availability, last 24 hours" value="99.98%" delta={<><span className="up">+0.02 pts</span> vs previous 24 hours · target 99.95%</>} />,
    devices: <Tile label="Devices up" value="4,812" delta="of 4,826 · 14 down" />,
    alerts: <Tile label="Active alerts" value="23" delta="3 critical · 6 serious · 14 warning" />,
    ports: <Tile label="Ports up" value="97.2%" delta="186,204 of 191,550" />,
    polls: <Tile label="Poll success" value="99.8%" delta="12 of 12 collectors online" />,
    traffic: (
      <Card title="WAN traffic" note="uPlot · drag to zoom, double-click to reset" table={<SeriesTable series={trafficSeries} fmt={gbps} />}>
        <UPlotChart times={times} series={trafficSeries} fmt={gbps} tick={v => `${v}`} yMax={400} rangeSeconds={range} area theme={theme} onDrawn={handleDrawn} />
      </Card>
    ),
    topology: (
      <Card title="Network map" note="Cytoscape.js · drag a device to move it" table={
        <table>
          <thead><tr><th>Device</th><th>Status</th><th>Links</th></tr></thead>
          <tbody>{topoNodes.map(n => <tr key={n.id}><td>{n.id}</td><td>{n.note}</td><td className="num">{topoEdges.filter(e => e.a === n.id || e.b === n.id).length}</td></tr>)}</tbody>
        </table>
      }>
        <Topology theme={theme} vertical={narrow} />
      </Card>
    ),
    cpu: (
      <Card title="Core router CPU" note="uPlot" table={<SeriesTable series={cpuSeries} fmt={pct} />}>
        <UPlotChart times={times} series={cpuSeries} fmt={pct} tick={v => `${v}%`} yMax={100} rangeSeconds={range} theme={theme} />
      </Card>
    ),
    raised: (
      <Card title="Alerts raised, last 24 hours" note="ECharts" table={
        <table>
          <thead><tr><th>Period ending</th>{raisedSeries.map(s => <th key={s.name} className="num">{s.name}</th>)}</tr></thead>
          <tbody>{alertHours.map((h, i) => <tr key={h}><td>{h}</td>{raisedSeries.map(s => <td key={s.name} className="num">{s.values[i]}</td>)}</tr>)}</tbody>
        </table>
      }>
        <div className="legend">{raisedSeries.map(s => <span key={s.name}><i className="sq" style={{ background: `var(${s.colorVar})` }} />{s.name}</span>)}</div>
        <EChart option={raisedOption} theme={theme} label="Alerts raised per two hours, stacked by severity. Use the Table button for values." />
      </Card>
    ),
    heat: (
      <Card title="WAN use by site and hour" note="ECharts · peak %, UTC" table={
        <table>
          <thead><tr><th>Site</th><th className="num">Busiest hour</th><th className="num">Peak use</th></tr></thead>
          <tbody>{sites.map((s, i) => {
            const best = siteUse.filter(c => c[1] === i).reduce((a, b) => (b[2] > a[2] ? b : a))
            return <tr key={s}><td>{s}</td><td className="num">{hoursOfDay[best[0]]}:00</td><td className="num">{best[2]}%</td></tr>
          })}</tbody>
        </table>
      }>
        <EChart option={heatOption} theme={theme} label="Heatmap of peak WAN use by site and hour. Use the Table button for each site's busiest hour." />
      </Card>
    ),
  }

  const shown = narrow ? stacked(layout) : layout

  return (
    <>
      <header className="top">
        <a className="brand" href="#" aria-label="NOCOne home"><BrandIcon /><span>NOC<em>One</em></span></a>
        <nav className="nav" aria-label="Main">
          {['Overview', 'Devices', 'Alerts', 'Topology', 'Reports', 'Settings'].map(n => <a key={n} href="#" className={n === 'Overview' ? 'on' : ''}>{n}</a>)}
        </nav>
        <span className="chip">Demo · sample data</span>
        <button className="btn" onClick={toggleTheme}>{theme === 'dark' ? 'Light mode' : 'Dark mode'}</button>
      </header>
      <main ref={containerRef as React.Ref<HTMLElement>}>
        <div className="head">
          <h1>
            Network operations
            <span className="sub">
              Drag a card by its title to move it, or its corner to resize
              {drawn && ` · traffic chart drew ${drawn.points.toLocaleString('en-US')} points in ${drawn.ms.toFixed(1)} ms`}
            </span>
          </h1>
          <select className="btn" aria-label="Time series range" value={range} onChange={e => setRange(+e.target.value)}>
            <option value={86400}>Last 24 hours</option>
            <option value={3 * 86400}>Last 3 days</option>
            <option value={7 * 86400}>Last 7 days</option>
          </select>
          <button className="btn" onClick={() => { saveLayout(null); setLayout(DEFAULT_LAYOUT) }}>Reset layout</button>
        </div>
        {mounted && width > 0 && (
          <ReactGridLayout
            width={width}
            layout={shown}
            gridConfig={{ cols: 12, rowHeight: 30, margin: [14, 14], containerPadding: [0, 8] }}
            dragConfig={{ enabled: !narrow, handle: '.handle', cancel: 'button' }}
            resizeConfig={{ enabled: !narrow, handles: ['se'] }}
            compactor={verticalCompactor}
            onLayoutChange={next => {
              if (narrow) return
              setLayout(next)
              saveLayout(next)
            }}
          >
            {shown.map(item => <div key={item.i}>{cards[item.i]}</div>)}
          </ReactGridLayout>
        )}
      </main>
    </>
  )
}
