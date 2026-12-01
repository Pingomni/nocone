import { useQuery } from '@tanstack/react-query'
import { BatteryCharging, Plug, Zap } from 'lucide-react'
import { Link } from 'react-router-dom'
import type { Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { Status } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import type { Entity, RangeResult } from '../lib/types'
import { valueText } from './health'
import { readingHistoryPath } from './readingHistory'
import { inkColor, isWaste, printerReadings, supplyLevel, upsReadings, type PrinterReadings, type UpsReadings } from './role'

const sev = (state: Entity['state']) => (state === 'critical' ? 'critical' : state === 'warning' ? 'warning' : 'good')

/** One reading as a figure that opens its own history. */
function Figure({ deviceId, reading, label }: { deviceId: string; reading: Entity; label?: string }) {
  if (reading.value == null) return null
  return <Link className="role-figure" to={readingHistoryPath(deviceId, reading)} title={`${reading.name}: open its history`}>{label && <span>{label}</span>}{valueText(reading.value, reading.unit)}</Link>
}

function loadLevel(v: number) {
  return v >= 95 ? 'critical' : v >= 80 ? 'warning' : ''
}

function chargeLevel(e: Entity) {
  if (e.state === 'critical' || (e.value ?? 100) <= 20) return 'critical'
  if (e.state === 'warning' || (e.value ?? 100) <= 50) return 'warning'
  return ''
}

/** Energy in watt-hours, or kilowatt-hours once it's large. */
export function energyText(wh: number) {
  return wh >= 1000 ? `${(wh / 1000).toLocaleString('en-US', { maximumFractionDigits: wh >= 10000 ? 0 : 1 })} kWh` : `${Math.round(wh).toLocaleString('en-US')} Wh`
}

const power = (v: number, unit: string) => (v >= 1000 ? `${(v / 1000).toLocaleString('en-US', { maximumFractionDigits: 2 })} k${unit}` : `${Math.round(v).toLocaleString('en-US')} ${unit}`)

/** Runtime in the units a person plans by. */
export function runtimeText(minutes: number) {
  if (minutes >= 120) return `${Math.floor(minutes / 60)} h ${Math.round(minutes % 60)} min`
  return `${Math.round(minutes)} min`
}

/** The headline figures for the strip under a device's name. */
export function upsSummary(ups: UpsReadings): [string, string, boolean?][] {
  const load = ups.loads.length ? Math.max(...ups.loads.map(e => e.value ?? 0)) : null
  const stored = ups.energy.storedWh ?? ups.energy.deliverableWh
  return [
    ['Battery', ups.charge?.value != null ? `${Math.round(ups.charge.value)}%${stored ? ` · ${energyText(stored)}` : ''}` : '–', ups.charge ? chargeLevel(ups.charge) === 'critical' : false],
    ['Runtime left', ups.runtime?.value != null ? runtimeText(ups.runtime.value) : '–'],
    ['Load', load == null ? '–' : `${Math.round(load)}%`, load != null && load >= 95],
    ['Running on', ups.source ? ups.source.state_text : '–', ups.onBattery || ups.source?.state === 'critical'],
  ]
}

export function printerSummary(p: PrinterReadings): [string, string, boolean?][] {
  return [
    ['Printer', p.status?.state_text || '–', p.status?.state === 'critical'],
    ['Lowest supply', p.lowest?.value != null ? `${Math.round(p.lowest.value)}% ${shortSupply(p.lowest)}` : '–', p.lowest ? supplyLevel(p.lowest) === 'critical' : false],
    ['Pages printed', p.pages?.value != null ? count(Math.round(p.pages.value)) : '–'],
  ]
}

const shortSupply = (e: Entity) => (inkColor(e) === 'other' ? '' : inkColor(e))

function EntityGraph({ deviceId, reading, title, range, fmt, yMax }: { deviceId: string; reading: Entity; title: string; range: Range; fmt: (v: number) => string; yMax?: number }) {
  const src = `/devices/${deviceId}/metrics?kind=entity&entity=${reading.id}`
  const data = useQuery({ queryKey: ['role-graph', deviceId, reading.id, range], queryFn: () => api.get<RangeResult>(`${src}&range=${range}`), refetchInterval: 60_000, placeholderData: prev => prev })
  return (
    <section className="panel">
      <h2 className="panel-title">{title}</h2>
      <div className="chart mini"><UPlotChart data={data.data} colors={['--series-1']} fmt={fmt} yMax={yMax} label={title} compact history={{ src, yMax }} /></div>
    </section>
  )
}

// A UPS is three things in a row: the supply coming in, the battery, and the load going out. The
// page shows them in that order, with the path the power is taking drawn between them.
export function UpsPanel({ deviceId, entities, onOpenHealth }: { deviceId: string; entities: Entity[]; onOpenHealth: () => void }) {
  const ups = upsReadings(entities)
  const load = ups.loads.length ? Math.max(...ups.loads.map(e => e.value ?? 0)) : null
  const inputVolts = ups.input.filter(e => e.unit === 'V')
  const inputLost = inputVolts.length > 0 && inputVolts.every(e => (e.value ?? 0) < 10)
  const path = ups.onBattery ? 'battery' : 'mains'
  const en = ups.energy
  return (
    <section className={`panel ups-panel ${path}`}>
      <h2 className="panel-title">Power<button type="button" className="btn small" onClick={onOpenHealth}>All readings</button></h2>
      {ups.onBattery && <div className="notice ups-alert" role="alert">Running on battery{ups.onBatteryFor?.value ? ` for ${runtimeText(ups.onBatteryFor.value)}` : ''}{ups.runtime?.value != null ? `, with about ${runtimeText(ups.runtime.value)} left` : ''}.</div>}
      <div className="ups-flow">
        <div className={`ups-node${inputLost ? ' lost' : ''}`}>
          <h3><Plug size={15} aria-hidden="true" />Supply in</h3>
          {ups.input.length ? (
            <>
              <p className="ups-head">{inputLost ? 'No supply' : inputVolts[0] ? <Figure deviceId={deviceId} reading={inputVolts[0]} /> : '–'}</p>
              <ul className="ups-lines">{ups.input.filter(e => e !== inputVolts[0]).slice(0, 5).map(e => <li key={e.id}><span>{e.name}</span><Figure deviceId={deviceId} reading={e} /></li>)}</ul>
            </>
          ) : <p className="dim">This UPS doesn't report its input.</p>}
        </div>
        <div className="ups-link in" aria-hidden="true" />
        <div className="ups-node battery">
          <h3><BatteryCharging size={15} aria-hidden="true" />Battery</h3>
          {ups.charge?.value != null ? (
            <>
              <p className="ups-head"><Figure deviceId={deviceId} reading={ups.charge} />{ups.charge.state_text && <span className="ups-state">{ups.charge.state_text}</span>}</p>
              <div className={`meter ups-meter ${chargeLevel(ups.charge)}`} role="meter" aria-label="Battery charge" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(ups.charge.value)}><span style={{ width: `${Math.max(0, Math.min(100, ups.charge.value))}%` }} /></div>
            </>
          ) : <p className="ups-head">–</p>}
          <ul className="ups-lines">
            {ups.runtime?.value != null && <li><span>Runtime left</span><Link className="role-figure" to={readingHistoryPath(deviceId, ups.runtime)}>{runtimeText(ups.runtime.value)}</Link></li>}
            {/* The charge in real units: what the battery holds, and what it can still deliver. */}
            {en.capacityAh && <li><span>Capacity</span><span className="ups-real"><Figure deviceId={deviceId} reading={en.capacityAh} />{en.capacityWh ? ` · ${energyText(en.capacityWh)}` : ''}</span></li>}
            {en.storedWh != null && <li><span>Stored now</span><span className="ups-real">{energyText(en.storedWh)}</span></li>}
            {en.deliverableWh != null && <li title="Runtime left times what the load draws now. It changes with the load."><span>Can deliver at this load</span><span className="ups-real">about {energyText(en.deliverableWh)}</span></li>}
            {en.deliverableVAh != null && <li title="Runtime left times the apparent power drawn now (volt-amps). This UPS doesn't report watts."><span>Can deliver at this load</span><span className="ups-real">about {power(en.deliverableVAh, 'VAh')}</span></li>}
            {ups.battery.slice(0, 4).map(e => <li key={e.id}><span>{e.unit === '°C' ? 'Temperature' : e.unit === 'A' ? 'Current' : 'Voltage'}</span><span className="ups-real"><Figure deviceId={deviceId} reading={e} />{e.unit === 'V' && en.nominalVolts ? <span className="dim"> of {en.nominalVolts} V nominal</span> : null}</span></li>)}
          </ul>
        </div>
        <div className="ups-link out" aria-hidden="true" />
        <div className="ups-node">
          <h3><Zap size={15} aria-hidden="true" />Load</h3>
          {load != null ? (
            <>
              <p className="ups-head"><Figure deviceId={deviceId} reading={ups.loads.reduce((a, b) => ((b.value ?? 0) > (a.value ?? 0) ? b : a))} /><span className="ups-state">{en.ratedW ? `of ${power(en.ratedW, 'W')}` : en.ratedVA ? `of ${power(en.ratedVA, 'VA')}` : 'of capacity'}</span></p>
              <div className={`meter ups-meter ${loadLevel(load)}`} role="meter" aria-label="Output load" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(load)}><span style={{ width: `${Math.max(0, Math.min(100, load))}%` }} /></div>
            </>
          ) : <p className="ups-head">{ups.output[0] ? <Figure deviceId={deviceId} reading={ups.output[0]} /> : '–'}</p>}
          <ul className="ups-lines">
            {en.watts != null && en.wattsFrom !== 'measured' && <li title="The load's share of the UPS's rated power."><span>Power drawn</span><span className="ups-real">about {power(en.watts, 'W')}</span></li>}
            {en.voltAmps != null && en.voltAmpsFrom !== 'measured' && <li title="Output volts times output amps."><span>Apparent power</span><span className="ups-real">{power(en.voltAmps, 'VA')}</span></li>}
            {ups.output.filter(e => load != null || e !== ups.output[0]).slice(0, 6).map(e => <li key={e.id}><span>{e.name}</span><Figure deviceId={deviceId} reading={e} /></li>)}
          </ul>
        </div>
      </div>
      {(ups.source || ups.statuses.length > 0) && (
        <dl className="role-states">
          {ups.source && <div><dt>Running on</dt><dd><Status kind={ups.onBattery ? 'warning' : sev(ups.source.state)}>{ups.source.state_text}</Status></dd></div>}
          {ups.statuses.slice(0, 8).map(e => <div key={e.id}><dt>{e.name}</dt><dd><Status kind={sev(e.state)}>{e.state_text || e.state}</Status>{e.attrs?.last_replaced && <span className="dim"> · replaced {e.attrs.last_replaced}</span>}</dd></div>)}
        </dl>
      )}
    </section>
  )
}

export function UpsGraphs({ deviceId, entities, range }: { deviceId: string; entities: Entity[]; range: Range }) {
  const ups = upsReadings(entities)
  const load = ups.loads[0]
  const volts = ups.input.find(e => e.unit === 'V')
  return (
    <>
      {ups.charge && <EntityGraph deviceId={deviceId} reading={ups.charge} title="Battery charge" range={range} fmt={v => `${Math.round(v)}%`} yMax={100} />}
      {load && <EntityGraph deviceId={deviceId} reading={load} title="Load" range={range} fmt={v => `${Math.round(v)}%`} yMax={100} />}
      {ups.runtime && <EntityGraph deviceId={deviceId} reading={ups.runtime} title="Runtime left" range={range} fmt={v => `${Math.round(v)} min`} />}
      {volts && <EntityGraph deviceId={deviceId} reading={volts} title="Supply voltage" range={range} fmt={v => `${Math.round(v)} V`} />}
    </>
  )
}

// A printer is asked two things: can it print now, and what will run out next. Supplies come first,
// each in the colour of its ink, then whatever the printer is complaining about.
export function PrinterPanel({ deviceId, entities, onOpenHealth }: { deviceId: string; entities: Entity[]; onOpenHealth: () => void }) {
  const p = printerReadings(entities)
  const complaints = p.alerts.filter(e => e.state !== 'ok')
  const open = p.covers.filter(e => e.state !== 'ok')
  return (
    <section className="panel printer-panel">
      <h2 className="panel-title">Supplies<button type="button" className="btn small" onClick={onOpenHealth}>All readings</button></h2>
      {p.supplies.length ? (
        <ul className="supply-list">
          {p.supplies.map(e => {
            const level = supplyLevel(e)
            return (
              <li key={e.id} className={`supply ${inkColor(e)} ${level}`}>
                <i className="supply-ink" aria-hidden="true" />
                <span className="supply-name" title={e.name}>{e.name}</span>
                {e.value == null ? <span className="supply-none dim">Level not reported</span> : (
                  <>
                    <div className="supply-track" role="meter" aria-label={e.name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(e.value)}><span style={{ width: `${Math.max(0, Math.min(100, e.value))}%` }} /></div>
                    <Link className="role-figure supply-value" to={readingHistoryPath(deviceId, e)} title="Open its history">{Math.round(e.value)}%</Link>
                    <span className="supply-flag">{level === 'critical' ? (isWaste(e) ? 'Nearly full' : 'Replace now') : level === 'warning' ? (isWaste(e) ? 'Filling up' : 'Running low') : ''}</span>
                  </>
                )}
              </li>
            )
          })}
        </ul>
      ) : <p className="dim">This printer doesn't report its supplies.</p>}
      <dl className="role-states">
        {p.status && <div><dt>Printer</dt><dd><Status kind={sev(p.status.state)}>{p.status.state_text}</Status></dd></div>}
        {p.pages?.value != null && <div><dt>Pages printed</dt><dd><Link className="role-figure" to={readingHistoryPath(deviceId, p.pages)}>{count(Math.round(p.pages.value))}</Link></dd></div>}
        {p.covers.length > 0 && <div><dt>Covers</dt><dd>{open.length ? <Status kind="warning">{open.map(e => e.name).join(', ')} open</Status> : <Status kind="good">All closed</Status>}</dd></div>}
      </dl>
      {complaints.length > 0 && (
        <>
          <h3 className="role-sub">What the printer reports</h3>
          <ul className="printer-alerts">{complaints.slice(0, 8).map(e => <li key={e.id}><Status kind={sev(e.state)}>{e.name}</Status></li>)}</ul>
        </>
      )}
    </section>
  )
}

export function PrinterGraphs({ deviceId, entities, range }: { deviceId: string; entities: Entity[]; range: Range }) {
  const p = printerReadings(entities)
  return (
    <>
      {p.pages && <EntityGraph deviceId={deviceId} reading={p.pages} title="Pages printed" range={range} fmt={v => count(Math.round(v))} />}
      {p.lowest && <EntityGraph deviceId={deviceId} reading={p.lowest} title={`Lowest supply: ${p.lowest.name}`} range={range} fmt={v => `${Math.round(v)}%`} yMax={100} />}
    </>
  )
}
