import { useQuery } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight, Link2, RefreshCw } from 'lucide-react'
import { useMemo, useState, type FormEvent } from 'react'
import { useSearchParams } from 'react-router-dom'
import { unitFormat, validSource, type ChartUnit } from '../charts/history'
import { UPlotChart } from '../charts/UPlotChart'
import { TrafficSpark } from '../components/Live'
import { usePageTitle } from '../components/ui'
import { summary } from '../device/PeriodGraphs'
import { api } from '../lib/api'
import type { RangeResult } from '../lib/types'

const DAY = 86400
const PRESETS = [
  { range: '6h', label: '6 Hours', seconds: 6 * 3600 },
  { range: '24h', label: '1 Day', seconds: DAY },
  { range: '2d', label: '2 Days', seconds: 2 * DAY },
  { range: '7d', label: 'One Week', seconds: 7 * DAY },
  { range: '30d', label: 'One Month', seconds: 30 * DAY },
  { range: '90d', label: 'Three Months', seconds: 90 * DAY },
  { range: '1y', label: 'One Year', seconds: 365 * DAY },
  { range: '3y', label: 'Three Years', seconds: 3 * 365 * DAY },
]

const nowSeconds = () => Math.floor(Date.now() / 1000)
const seriesColor = (i: number) => (i < 5 ? `--series-${i + 1}` : '--neutral')

// What datetime-local inputs read and write: the viewer's own time.
function toInput(seconds: number) {
  const d = new Date(seconds * 1000)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function datePreset(key: string, start: number): [number, number] | null {
  const now = new Date()
  const at = (d: Date) => Math.floor(d.getTime() / 1000)
  const midnight = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const monday = new Date(midnight)
  monday.setDate(midnight.getDate() - ((midnight.getDay() + 6) % 7))
  switch (key) {
    case 'today': return [at(midnight), nowSeconds()]
    case 'yesterday': return [at(midnight) - DAY, at(midnight)]
    case 'this-week': return [at(monday), nowSeconds()]
    case 'last-week': return [at(monday) - 7 * DAY, at(monday)]
    case 'this-month': return [at(new Date(now.getFullYear(), now.getMonth(), 1)), nowSeconds()]
    case 'last-month': return [at(new Date(now.getFullYear(), now.getMonth() - 1, 1)), at(new Date(now.getFullYear(), now.getMonth(), 1))]
    case 'this-year': return [at(new Date(now.getFullYear(), 0, 1)), nowSeconds()]
    case 'all': return [start, nowSeconds()]
  }
  return null
}

// A period longer than the history reads only the history, so that its detail isn't spread over years of nothing.
function timeQuery(preset: (typeof PRESETS)[number] | undefined, range: string, start: number, points: number) {
  const now = nowSeconds()
  if (preset && start && now - preset.seconds < start) return `from=${start}&to=${now - (now % 60)}&points=${points}`
  return `range=${range}&points=${points}`
}

function fetchSeries(src: string, time: string, pick: string[]) {
  const separator = src.includes('?') ? '&' : '?'
  return api.get<RangeResult>(`${src}${separator}${time}`).then(data => (pick.length ? { ...data, series: data.series.filter(s => pick.includes(s.name)) } : data))
}

function Preview({ src, pick, preset, start, ready, active, onChoose }: { src: string; pick: string[]; preset: (typeof PRESETS)[number]; start: number; ready: boolean; active: boolean; onChoose: () => void }) {
  const graph = useQuery({ queryKey: ['graph-preview', src, preset.range, start], queryFn: () => fetchSeries(src, timeQuery(preset, preset.range, start, 80), pick), enabled: ready, refetchInterval: 300_000 })
  return (
    <button type="button" className="history-preview" aria-pressed={active} onClick={onChoose}>
      <span>{preset.label}</span>
      <TrafficSpark data={graph.data} />
    </button>
  )
}

function DateForm({ from, to, onApply }: { from: number; to: number; onApply: (from: number, to: number) => void }) {
  const [start, setStart] = useState(toInput(from))
  const [end, setEnd] = useState(toInput(to))
  const [error, setError] = useState('')
  function submit(event: FormEvent) {
    event.preventDefault()
    const a = new Date(start).getTime() / 1000
    const b = new Date(end).getTime() / 1000
    if (!(a < b)) {
      setError('From has to be before To.')
      return
    }
    setError('')
    onApply(a, b)
  }
  return (
    <form className="history-dates" onSubmit={submit}>
      <label>From<input className="input compact" type="datetime-local" required value={start} onChange={e => setStart(e.target.value)} /></label>
      <label>To<input className="input compact" type="datetime-local" required value={end} onChange={e => setEnd(e.target.value)} /></label>
      <button className="btn"><RefreshCw size={14} aria-hidden="true" /> Update</button>
      {error && <span className="history-error" role="alert">{error}</span>}
    </form>
  )
}

// A straight line through each series, showing which way it's heading.
function trendOf(values: (number | null)[]): (number | null)[] | null {
  const known = values.flatMap((v, x) => (v == null ? [] : [[x, v] as const]))
  if (known.length < 2) return null
  const meanX = known.reduce((sum, [x]) => sum + x, 0) / known.length
  const meanY = known.reduce((sum, [, y]) => sum + y, 0) / known.length
  const below = known.reduce((sum, [x]) => sum + (x - meanX) ** 2, 0)
  const slope = below ? known.reduce((sum, [x, y]) => sum + (x - meanX) * (y - meanY), 0) / below : 0
  return values.map((_, x) => meanY + slope * (x - meanX))
}

export function GraphHistory() {
  const [params, setParams] = useSearchParams()
  const src = params.get('src') ?? ''
  const title = params.get('title') || 'Graph'
  usePageTitle(title)
  const pick = useMemo(() => (params.get('pick') ?? '').split('|').filter(Boolean), [params])
  const fmt = unitFormat((params.get('unit') as ChartUnit) || 'number', params.get('suffix') ?? '')
  const flag = (name: string, fallback = false) => (params.has(name) ? params.get(name) === '1' : fallback)
  const from = Number(params.get('from')) || 0
  const to = Number(params.get('to')) || 0
  const range = from && to ? '' : params.get('range') || '24h'
  const preset = PRESETS.find(p => p.range === range)
  const yMax = params.get('ymax') ? Number(params.get('ymax')) : undefined
  const mirror = flag('mirror')
  const autoscale = flag('fit')
  const showLegend = flag('legend', true)
  const showTitle = flag('showtitle', true)
  const showPrevious = flag('previous')
  const showTrend = flag('trend')
  const valid = validSource(src)

  const history = useQuery({ queryKey: ['history-start'], queryFn: () => api.get<{ start: string | null }>('/history/start'), staleTime: 3_600_000 })
  const start = history.data?.start ? Math.floor(new Date(history.data.start).getTime() / 1000) : 0

  // Stays fixed while looking at the past, and follows the clock otherwise.
  const span = from && to ? to - from : preset?.seconds ?? DAY
  const time = from && to ? `from=${from}&to=${to}&points=720` : timeQuery(preset, range, start, 720)
  const ready = !history.isPending
  const graph = useQuery({
    queryKey: from && to ? ['graph-history', src, time, pick] : ['graph-history', src, range, start, pick],
    queryFn: () => fetchSeries(src, from && to ? time : timeQuery(preset, range, start, 720), pick),
    enabled: valid && ready,
    refetchInterval: from && to ? false : 60_000,
    placeholderData: previous => previous,
  })
  const times = graph.data?.times ?? []
  const shownFrom = from || times[0] || nowSeconds() - span
  const shownTo = to || times[times.length - 1] || nowSeconds()
  const before = useQuery({
    queryKey: ['graph-history', 'previous', src, time, pick, shownFrom],
    queryFn: () => fetchSeries(src, `from=${shownFrom - span}&to=${shownFrom}&points=720`, pick),
    enabled: valid && showPrevious,
    refetchInterval: false,
  })

  const shown = useMemo<RangeResult | undefined>(() => {
    if (!graph.data) return undefined
    const series = [...graph.data.series]
    if (showPrevious && before.data) {
      // Lined up by position, so that the same moment of each period sits together.
      for (const s of before.data.series) {
        if (s.values.some(v => v != null)) series.push({ name: `Previous ${s.name}`, values: graph.data.times.map((_, i) => s.values[i] ?? null) })
      }
    }
    if (showTrend) {
      for (const s of graph.data.series) {
        const line = trendOf(s.values)
        if (line) series.push({ name: `Trend ${s.name}`, values: line })
      }
    }
    return { ...graph.data, series }
  }, [graph.data, before.data, showPrevious, showTrend])

  function update(change: Record<string, string | null>) {
    setParams(current => {
      const next = new URLSearchParams(current)
      for (const [key, value] of Object.entries(change)) {
        if (value == null) next.delete(key)
        else next.set(key, value)
      }
      return next
    }, { replace: true })
  }
  const showPeriod = (a: number, b: number) => update({ from: String(Math.floor(a)), to: String(Math.floor(b)), range: null })
  const showPreset = (name: string) => update({ range: name, from: null, to: null })
  const move = (direction: 1 | -1) => {
    const a = shownFrom + direction * span
    const b = shownTo + direction * span
    if (b >= nowSeconds()) showPeriod(nowSeconds() - span, nowSeconds())
    else showPeriod(a, b)
  }
  function copyLink() {
    navigator.clipboard?.writeText(window.location.href).then(
      () => window.dispatchEvent(new CustomEvent('nocone:toast', { detail: 'Link copied' })),
      () => window.dispatchEvent(new CustomEvent('nocone:toast', { detail: "Couldn't copy. Use the address bar." })),
    )
  }
  const toggle = (name: string, label: string, on: boolean) => (
    <button type="button" aria-pressed={on} onClick={() => update({ [name]: on ? '0' : '1' })}>{label}</button>
  )
  const stats = shown?.series.flatMap(s => {
    const values = summary(s.values)
    return values ? [{ name: s.name, ...values }] : []
  }) ?? []

  if (!valid) return <div className="notice" role="alert">This graph link isn't valid.</div>
  return (
    <>
      <div className="head"><h1>{showTitle ? title : 'Graph'}<span className="sub">{new Date(shownFrom * 1000).toLocaleString()} to {new Date(shownTo * 1000).toLocaleString()}</span></h1></div>
      <div className="history-previews">
        {PRESETS.map(p => <Preview key={p.range} src={src} pick={pick} preset={p} start={start} ready={!history.isPending} active={p.range === range} onChoose={() => showPreset(p.range)} />)}
      </div>
      <div className="panel history-bar">
        <select className="btn" aria-label="Date presets" value="" onChange={e => { const period = datePreset(e.target.value, start); if (period) showPeriod(period[0], period[1]) }}>
          <option value="">Date presets</option>
          <option value="today">Today</option>
          <option value="yesterday">Yesterday</option>
          <option value="this-week">This week</option>
          <option value="last-week">Last week</option>
          <option value="this-month">This month</option>
          <option value="last-month">Last month</option>
          <option value="this-year">This year</option>
          {start > 0 && <option value="all">All history</option>}
        </select>
        <DateForm key={`${shownFrom}-${shownTo}-${range}`} from={shownFrom} to={shownTo} onApply={showPeriod} />
        <span className="history-move">
          <button type="button" className="btn" onClick={() => move(-1)}><ChevronLeft size={15} aria-hidden="true" /> Earlier</button>
          <button type="button" className="btn" disabled={!from && !to} onClick={() => move(1)}>Later <ChevronRight size={15} aria-hidden="true" /></button>
        </span>
      </div>
      <div className="panel history-options" role="group" aria-label="Graph options">
        <strong>Options</strong>
        {toggle('legend', 'Show Legend', showLegend)}
        {toggle('showtitle', 'Show Title', showTitle)}
        {toggle('fit', 'Autoscale', autoscale)}
        {toggle('previous', 'Graph Previous', showPrevious)}
        {toggle('trend', 'Graph Trend', showTrend)}
        <button type="button" className="history-link" onClick={copyLink}><Link2 size={14} aria-hidden="true" /> Link to Graph</button>
      </div>
      {graph.isError && <div className="notice" role="alert">{graph.error.message}</div>}
      <section className="card history-chart">
        <div className="chart history-plot">
          <UPlotChart
            key={`${mirror}${autoscale}${showLegend}`}
            data={shown}
            colors={(shown?.series ?? []).map((_, i) => seriesColor(i))}
            fmt={fmt}
            yMax={autoscale ? undefined : yMax}
            fit={autoscale}
            mirror={mirror}
            area={flag('area') && !showPrevious && !showTrend}
            bare={!showLegend}
            label={title}
            emptyText="Nothing was recorded in this period."
            onZoom={showPeriod}
          />
        </div>
        <p className="dim history-hint">Drag across the graph to zoom in.{start > 0 && nowSeconds() - span < start && !from ? ` History starts on ${new Date(start * 1000).toLocaleDateString()}, when monitoring began.` : ''}</p>
      </section>
      {stats.length > 0 && (
        <section className="panel history-stats">
          <div className="tbl"><table>
            <thead><tr><th>Series</th><th className="num">Now</th><th className="num">Average</th><th className="num">Highest</th><th className="num">95th percentile</th></tr></thead>
            <tbody>{stats.map(s => <tr key={s.name}><td>{s.name}</td><td className="num">{fmt(s.now)}</td><td className="num">{fmt(s.avg)}</td><td className="num">{fmt(s.max)}</td><td className="num">{fmt(s.p95)}</td></tr>)}</tbody>
          </table></div>
        </section>
      )}
    </>
  )
}

