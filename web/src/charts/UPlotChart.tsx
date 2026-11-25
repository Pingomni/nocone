import { useContext, useEffect, useRef, useState } from 'react'
import { History } from 'lucide-react'
import { Link } from 'react-router-dom'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import type { RangeResult } from '../lib/types'
import { ThemeContext, token } from '../theme'
import { hideTip, showTip } from '../tip'
import { historyPath, type ChartHistory } from './history'
import { zoned } from '../lib/prefs'
import { csvRow } from '../lib/csv'

interface Props {
  /** Replaces the "collecting data" message. */
  emptyText?: string
  data: RangeResult | undefined
  colors: string[]
  fmt: (v: number) => string
  tick?: (v: number) => string
  yMax?: number
  area?: boolean
  label: string
  /** Shows each series' 95th percentile over the visible period, as traffic billing uses. */
  showPercentile?: boolean
  /** For small graphs: the current values only, without the CSV and table buttons. */
  compact?: boolean
  /** No legend at all, because something beside the graph names the series. */
  bare?: boolean
  /** Fit the scale to the values rather than starting at zero, for readings like temperature. */
  fit?: boolean
  /** Draws each "out" series below zero and fills them all, so in and out never cover each other. */
  mirror?: boolean
  /** Where its data comes from, which gives it a link to its own page with its whole history. */
  history?: ChartHistory
  /** Dragging across it chooses a period rather than zooming in place. */
  onZoom?: (from: number, to: number) => void
}

function percentile95(values: (number | null)[]): number {
  const known = values.filter((v): v is number => v != null).sort((a, b) => a - b)
  return known.length ? known[Math.min(known.length - 1, Math.ceil(known.length * 0.95) - 1)] : 0
}

// Whole seconds at the finest, so that a graph of a few seconds doesn't repeat the same label.
const TIME_STEPS = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 21600, 43200, 86400, 172800, 604800, 1209600, 2592000]

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

function timeLabel(ts: number, step: number): string {
  const d = zoned(new Date(ts * 1000))
  if (step >= 86400 || (d.hours === 0 && d.minutes === 0)) return `${MONTHS[d.month]} ${d.day}`
  const clock = `${String(d.hours).padStart(2, '0')}:${String(d.minutes).padStart(2, '0')}`
  return step < 60 ? `${clock}:${String(d.seconds).padStart(2, '0')}` : clock
}

const lastKnown = (values: (number | null)[]) => {
  for (let i = values.length - 1; i >= 0; i--) if (values[i] != null) return values[i]
  return null
}

const isOutbound = (name: string) => /\bout(bound)?$/i.test(name)

const isOverlay = (name: string) => /^(Previous|Trend) /.test(name)

// A fill that is strongest at the line and fades towards the baseline, so the line stays the
// thing that is read and two fills never hide each other.
function fade(color: string, from: string, to: string) {
  return (u: uPlot) => {
    const zero = u.valToPos(0, 'y', true)
    const top = u.bbox.top
    const bottom = u.bbox.top + u.bbox.height
    const base = Number.isFinite(zero) ? Math.min(Math.max(zero, top), bottom) : bottom
    // Mirrored graphs fade towards zero from both sides.
    const gradient = u.ctx.createLinearGradient(0, top, 0, bottom)
    const at = (base - top) / Math.max(bottom - top, 1)
    gradient.addColorStop(0, color + from)
    gradient.addColorStop(Math.min(Math.max(at, 0), 1), color + to)
    gradient.addColorStop(1, color + (at < 0.98 ? from : to))
    return gradient
  }
}

// The axis is as wide as its longest label and no wider, so a small graph keeps its room for data.
function fitAxis(u: uPlot, values: string[] | null, axisIdx: number, cycle: number): number {
  const axis = u.axes[axisIdx] as uPlot.Axis & { _size?: number }
  if (cycle > 1 && axis._size) return axis._size
  const longest = (values ?? []).reduce((a, v) => (v.length > a.length ? v : a), '')
  if (!longest) return 34
  u.ctx.font = AXIS_FONT_PX
  return Math.ceil(u.ctx.measureText(longest).width) + 16
}

// "50.0%" beside "100%" reads as two scales: when every label is a whole number, none shows a decimal.
function wholeTicks(labels: string[]): string[] {
  return labels.every(l => !/\d\.\d/.test(l) || /\d\.0+(?!\d)/.test(l)) ? labels.map(l => l.replace(/(\d)\.0+(?!\d)/, '$1')) : labels
}

const AXIS_FONT_PX = '11px "Inter Variable", system-ui, sans-serif'

// Only the drawing is flipped: the legend, tooltip, table and CSV keep the real values.
function aligned(data: RangeResult, mirror?: boolean): uPlot.AlignedData {
  return [data.times, ...data.series.map(s => (mirror && isOutbound(s.name) ? s.values.map(v => (v == null ? v : -v)) : s.values))] as uPlot.AlignedData
}

export function UPlotChart({ data, colors, fmt, tick, yMax, area, label, showPercentile, compact, bare, fit, emptyText, mirror, history, onZoom }: Props) {
  const theme = useContext(ThemeContext)
  const host = useRef<HTMLDivElement>(null)
  const plot = useRef<uPlot | null>(null)
  const legend = useRef<(HTMLElement | null)[]>([])
  const latest = useRef(data)
  const [showTable, setShowTable] = useState(false)
  latest.current = data
  const zoom = useRef(onZoom)
  zoom.current = onZoom

  const names = data?.series.map(s => s.name).join('|') ?? ''
  // One point can't draw a line, and it makes the time axis meaningless.
  const hasData = !!data && data.times.length >= 2 && data.series.some(s => s.values.some(v => v != null))

  const showLatest = () => latest.current?.series.forEach((s, i) => {
    const node = legend.current[i]
    if (node) {
      const v = lastKnown(s.values)
      node.textContent = v == null ? '–' : fmt(v)
    }
  })

  useEffect(() => {
    const el = host.current
    if (!el || !latest.current || !hasData || showTable) return
    const current = latest.current
    const axisColor = token('--axis')
    const gridColor = token('--grid')
    const resolved = colors.map(token)
    const surface = token('--surface')
    const axis = { stroke: axisColor, font: AXIS_FONT_PX, grid: { stroke: gridColor, width: 1 }, ticks: { show: false } }
    const opts: uPlot.Options = {
      width: Math.max(el.clientWidth, 100),
      height: Math.max(el.clientHeight, 100),
      legend: { show: false },
      cursor: { y: false, drag: { x: true, y: false, setScale: !zoom.current }, points: { size: 9, width: 2, stroke: surface, fill: (_u, i) => resolved[i - 1] ?? axisColor } },
      scales: { x: { time: true }, y: { range: (_u, min, max) => {
        if (fit && max != null && min != null) {
          const pad = max > min ? (max - min) * 0.15 : Math.abs(max) * 0.1 || 1
          return [Math.max(min - pad, min >= 0 ? 0 : -Infinity), max + pad]
        }
        if (mirror) {
          const bottom = min < 0 ? (yMax ? -yMax : min * 1.1) : 0
          return [bottom, yMax ?? (max > 0 ? max * 1.1 : bottom < 0 ? 0 : 1)]
        }
        return [0, yMax ?? (max > 0 ? max * 1.1 : 1)]
      } } },
      axes: [
        // A label that would sit under the value axis's lowest label is left out.
        { ...axis, grid: { show: false }, size: 28, space: bare ? 58 : 72, incrs: TIME_STEPS, values: (u, vals, _i, _s, step) => vals.map(v => (u.valToPos(v, 'x') < 14 ? '' : timeLabel(v, step))) },
        { ...axis, size: fitAxis, gap: 8, values: (_u, vals) => wholeTicks(vals.map(v => (tick ?? fmt)(mirror ? Math.abs(v) : v))) },
      ],
      series: [{}, ...current.series.map((s, i) => ({
        label: s.name,
        stroke: resolved[i],
        width: mirror || bare ? 1.5 : 2,
        spanGaps: false,
        // A comparison line drawn over the real data stays a line.
        fill: isOverlay(s.name) || !/^#[0-9a-f]{6}$/i.test(resolved[i] ?? '') ? undefined : mirror ? fade(resolved[i], '66', '14') : area && i === 0 ? fade(resolved[i], '3d', '05') : undefined,
        fillTo: mirror ? () => 0 : undefined,
        points: { show: false },
      }))],
      hooks: {
        // Each line ends in a dot at its latest reading, which is the value the legend shows.
        draw: [u => {
          const ctx = u.ctx
          const ratio = uPlot.pxRatio
          ctx.save()
          u.series.forEach((series, k) => {
            if (k === 0 || series.show === false || isOverlay(String(series.label ?? ''))) return
            const values = u.data[k]
            let j = values.length - 1
            while (j >= 0 && values[j] == null) j--
            if (j < 0) return
            const x = u.valToPos(u.data[0][j], 'x', true)
            const y = u.valToPos(values[j] as number, 'y', true)
            if (x < u.bbox.left || x > u.bbox.left + u.bbox.width + 1 || y < u.bbox.top - 1 || y > u.bbox.top + u.bbox.height + 1) return
            ctx.beginPath()
            ctx.arc(x, y, 3.5 * ratio, 0, Math.PI * 2)
            ctx.fillStyle = resolved[k - 1] ?? axisColor
            ctx.fill()
            ctx.lineWidth = 1.5 * ratio
            ctx.strokeStyle = surface
            ctx.stroke()
          })
          ctx.restore()
        }],
        setSelect: [u => {
          if (!zoom.current || u.select.width < 4) return
          zoom.current(u.posToVal(u.select.left, 'x'), u.posToVal(u.select.left + u.select.width, 'x'))
          u.setSelect({ left: 0, top: 0, width: 0, height: 0 }, false)
        }],
        setCursor: [u => {
          const i = u.cursor.idx
          const shown = latest.current
          if (i == null || u.cursor.left == null || u.cursor.left < 0 || !shown) {
            hideTip()
            showLatest()
            return
          }
          const box = u.over.getBoundingClientRect()
          const rows = shown.series.map((s, k) => {
            const v = s.values[i]
            const node = legend.current[k]
            if (node) node.textContent = v == null ? '–' : fmt(v)
            return { name: s.name, color: resolved[k], value: v == null ? 'No data' : fmt(v) }
          })
          showTip(new Date(shown.times[i] * 1000).toLocaleString(), rows, box.left + u.cursor.left, box.top + (u.cursor.top ?? 0))
        }],
      },
    }
    const u = new uPlot(opts, aligned(current, mirror), el)
    plot.current = u
    const observer = new ResizeObserver(() => {
      if (el.clientWidth && el.clientHeight) u.setSize({ width: el.clientWidth, height: el.clientHeight })
    })
    observer.observe(el)
    return () => {
      observer.disconnect()
      hideTip()
      u.destroy()
      plot.current = null
    }
    // Rebuilt for a new theme or series layout; new values go through setData below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [theme, names, hasData, showTable, yMax, fit, mirror, bare])

  useEffect(() => {
    if (data && plot.current) plot.current.setData(aligned(data, mirror))
    showLatest()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data])

  function exportCsv() {
    if (!data) return
    const rows = [csvRow(['Time', ...data.series.map(s => s.name)])]
    data.times.forEach((t, i) => rows.push(csvRow([new Date(t * 1000).toISOString(), ...data.series.map(s => s.values[i] ?? null)])))
    const url = URL.createObjectURL(new Blob([rows.join('\n') + '\n'], { type: 'text/csv' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `${label.replaceAll(/[^A-Za-z0-9]+/g, '-').toLowerCase()}.csv`
    link.click()
    URL.revokeObjectURL(url)
  }

  return (
    <div className="chart-wrap">
      {history && bare && <Link className="chart-history" to={historyPath(label, history)} title="Open with its whole history"><History size={13} aria-hidden="true" /></Link>}
      <div className="legend-row" hidden={bare} style={bare ? { display: 'none' } : undefined}>
        <div className="legend">
          {data?.series.map((s, i) => (
            <span key={s.name}>
              <i style={{ background: `var(${colors[i]})` }} />
              {s.name}
              <b ref={node => { legend.current[i] = node }} />
              {showPercentile && <small className="dim"> 95th {fmt(percentile95(s.values))}</small>}
            </span>
          ))}
        </div>
        {history && <Link className="chart-history" to={historyPath(label, history)} title="Open with its whole history"><History size={13} aria-hidden="true" /> History</Link>}
        {hasData && !compact && <button className="btn small" onClick={exportCsv}>CSV</button>}
        {hasData && !compact && <button className="btn small" aria-pressed={showTable} onClick={() => setShowTable(v => !v)}>{showTable ? 'Chart' : 'Table'}</button>}
      </div>
      {showTable && data ? (
        <div className="table-view">
          <table>
            <thead><tr><th>Time</th>{data.series.map(s => <th key={s.name} className="num">{s.name}</th>)}</tr></thead>
            <tbody>
              {[...data.times.keys()].reverse().map(i => (
                <tr key={data.times[i]}>
                  <td className="nw">{new Date(data.times[i] * 1000).toLocaleString()}</td>
                  {data.series.map(s => <td key={s.name} className="num">{s.values[i] == null ? '–' : fmt(s.values[i] as number)}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="fill" ref={host} role="img" aria-label={`${label}. Use the Table button for values.`}>
          {!hasData && <div className="collecting">{data ? (emptyText ?? 'Collecting data. The first points appear after two polls.') : 'Loading…'}</div>}
        </div>
      )}
    </div>
  )
}
