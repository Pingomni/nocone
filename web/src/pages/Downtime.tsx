import { useQuery } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight, Printer } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'

interface Day { availability: number | null; down_minutes: number; outages?: number }
interface Row { id: string; device_id: string; name: string; detail: string; days: Day[]; availability: number | null; down_minutes: number; outages: number }
interface Calendar { month: string; time_zone: string; days: string[]; devices: Row[]; links: Row[]; links_watched: number }

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

function thisMonth() {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
}

function shift(month: string, by: number) {
  const [y, m] = month.split('-').map(Number)
  const d = new Date(y, m - 1 + by, 1)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

export function downtimeText(minutes: number) {
  if (minutes < 1) return minutes > 0 ? 'under a minute' : 'none'
  if (minutes < 60) return `${Math.round(minutes)} min`
  const h = Math.floor(minutes / 60)
  const m = Math.round(minutes % 60)
  return m ? `${h} h ${m} min` : `${h} h`
}

// How bad a day was, from the minutes lost: a few minutes is a blip, an hour is an outage.
function level(day: Day, hasData: boolean): string {
  if (!hasData) return 'none'
  if (day.down_minutes < 0.5) return 'ok'
  if (day.down_minutes < 5) return 'blip'
  if (day.down_minutes < 60) return 'short'
  return 'long'
}

function Grid({ title, rows, days, kind, today }: { title: string; rows: Row[]; days: string[]; kind: 'device' | 'link'; today: number }) {
  const label = (d: string) => new Date(`${d}T12:00:00`).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })
  return (
    <div className="dt-wrap">
      <table className="dt-grid">
        <caption className="sr-only">{title}</caption>
        <thead>
          <tr>
            <th scope="col" className="dt-name">{title}</th>
            {days.map((d, i) => {
              const weekend = [0, 6].includes(new Date(`${d}T12:00:00`).getDay())
              return <th key={d} scope="col" className={`dt-day${weekend ? ' weekend' : ''}${i === today ? ' today' : ''}`} title={label(d)}>{Number(d.slice(8))}</th>
            })}
            <th scope="col" className="num">Up</th>
            <th scope="col" className="num">Down</th>
            {kind === 'link' && <th scope="col" className="num">Outages</th>}
          </tr>
        </thead>
        <tbody>
          {rows.map(row => (
            <tr key={row.id}>
              <th scope="row" className="dt-name">
                <Link to={kind === 'device' ? `/devices/${row.device_id}` : `/devices/${row.device_id}/ports/${row.id}`}>{row.name}</Link>
                {row.detail && <small className="dim">{row.detail}</small>}
              </th>
              {row.days.map((day, i) => {
                const future = today >= 0 && i > today
                const hasData = day.availability != null
                const lvl = future ? 'future' : level(day, hasData)
                const text = future ? 'Not yet' : !hasData ? 'No data' : day.down_minutes < 0.5 ? 'Up all day' : `Down ${downtimeText(day.down_minutes)}${day.availability != null ? ` (${day.availability.toFixed(2)}% up)` : ''}${day.outages ? `, ${day.outages} ${day.outages === 1 ? 'outage' : 'outages'}` : ''}`
                return <td key={i} className={`dt-cell ${lvl}`} title={`${label(days[i])}: ${text}`}><span className="sr-only">{text}</span></td>
              })}
              <td className="num nw">{row.availability == null ? '–' : `${row.availability.toFixed(row.availability >= 99.9 ? 3 : 2)}%`}</td>
              <td className="num nw">{downtimeText(row.down_minutes)}</td>
              {kind === 'link' && <td className="num">{count(row.outages)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function Downtime() {
  usePageTitle('Downtime calendar')
  const [params, setParams] = useSearchParams()
  const month = /^\d{4}-\d{2}$/.test(params.get('month') ?? '') ? params.get('month')! : thisMonth()
  const [onlyDown, setOnlyDown] = useState(false)
  const cal = useQuery({ queryKey: ['downtime', month, zone], queryFn: () => api.get<Calendar>(`/reports/downtime?month=${month}&tz=${encodeURIComponent(zone)}`) })
  const current = thisMonth()
  const today = month === current ? new Date().getDate() - 1 : -1
  const go = (m: string) => setParams(m === current ? {} : { month: m })
  const title = new Date(`${month}-15T12:00:00`).toLocaleDateString(undefined, { month: 'long', year: 'numeric' })
  const devices = (cal.data?.devices ?? []).filter(r => !onlyDown || r.down_minutes >= 0.5)
  const links = cal.data?.links ?? []
  const deviceDown = (cal.data?.devices ?? []).filter(r => r.down_minutes >= 0.5).length
  return (
    <>
      <div className="head">
        <h1>Downtime calendar<span className="sub">Each device and customer link, a day at a time. Hover over a day for its minutes.</span></h1>
        <div className="dash-controls">
          <div className="segmented" role="group" aria-label="Month">
            <button type="button" aria-label="Previous month" onClick={() => go(shift(month, -1))}><ChevronLeft size={15} aria-hidden="true" /></button>
            <button type="button" aria-pressed="true" className="dt-month">{title}</button>
            <button type="button" aria-label="Next month" disabled={month >= current} onClick={() => go(shift(month, 1))}><ChevronRight size={15} aria-hidden="true" /></button>
          </div>
          {month !== current && <button type="button" className="btn" onClick={() => go(current)}>This month</button>}
          <button type="button" className="btn" onClick={() => window.print()}><Printer size={15} aria-hidden="true" /> Print or save as PDF</button>
        </div>
      </div>
      {cal.isPending && <p role="status" className="loading">Working out the month…</p>}
      {cal.isError && <div className="notice" role="alert">{cal.error.message}</div>}
      {cal.data && (
        <>
          <div className="dt-summary">
            <span><strong>{count(deviceDown)}</strong> of {count(cal.data.devices.length)} devices had downtime</span>
            <span><strong>{count(links.length)}</strong> of {count(cal.data.links_watched)} described links went down</span>
            <span className="dim">Times in {cal.data.time_zone}</span>
            <span className="dt-legend" aria-hidden="true">
              <i className="dt-cell ok" /> Up all day <i className="dt-cell blip" /> Under 5 min <i className="dt-cell short" /> Under an hour <i className="dt-cell long" /> An hour or more <i className="dt-cell none" /> No data
            </span>
          </div>
          <section className="card dt-card">
            <div className="dt-head">
              <h2>Devices</h2>
              <label className="check"><input type="checkbox" checked={onlyDown} onChange={e => setOnlyDown(e.target.checked)} /> Only those with downtime</label>
            </div>
            {devices.length ? <Grid title="Device" rows={devices} days={cal.data.days} kind="device" today={today} /> : <p className="dim">No device was down this month.</p>}
            <p className="dim dt-note">From every poll: a device counts as down while it doesn't answer ping or SNMP. Days before it was added show no data.</p>
          </section>
          <section className="card dt-card">
            <div className="dt-head"><h2>Customer and described links</h2></div>
            {links.length ? <Grid title="Link" rows={links} days={cal.data.days} kind="link" today={today} /> : <p className="dim">None of the {count(cal.data.links_watched)} ports with a description went down this month.</p>}
            <p className="dim dt-note">From "Described port down" alerts, so only ports with a description count, and a port's downtime while its device was down is under the device.</p>
          </section>
        </>
      )}
    </>
  )
}
