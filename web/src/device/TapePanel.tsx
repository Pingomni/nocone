import { Disc3, HardDrive, Network, Server } from 'lucide-react'
import { Status } from '../components/ui'
import { count } from '../lib/format'
import type { Entity } from '../lib/types'
import { tapeReadings, type TapeReadings } from './role'

const sev = (state: Entity['state']) => (state === 'critical' ? 'critical' : state === 'warning' ? 'warning' : 'good')
const State = ({ e }: { e: Entity }) => <Status kind={sev(e.state)}>{e.state_text || '–'}</Status>
const short = (name: string) => name.replace(/^Frame \d+ /, '').replace(/^./, c => c.toUpperCase())
const sameIndex = (a: Entity, b: Entity) => a.name.replace(/ cleaning$/, '') === b.name

/** The headline figures for the strip under a device's name. */
export function tapeSummary(t: TapeReadings): [string, string, boolean?][] {
  const good = t.drives.filter(d => d.state === 'ok').length
  const dirty = t.cleaning.filter(c => c.state === 'warning').length
  return [
    ['Library', t.library?.state_text || '–', t.library?.state === 'critical'],
    ['Drives', t.drives.length ? `${good} of ${t.drives.length} OK` : '–', good < t.drives.length],
    ['Cartridges', t.slots.length || t.cartridges.length ? `${count(t.cartridges.length)}${t.slots.length ? ` in ${count(t.slots.length)} slots` : ''}` : '–'],
    ['Cleaning', !t.cleaning.length ? '–' : dirty ? `${dirty} ${dirty === 1 ? 'drive needs' : 'drives need'} it` : 'Not needed', dirty > 0],
  ]
}

// A tape library is asked: can it run tonight's backup? That needs the library and its robot well,
// drives that are clean and working, and cartridges in the slots. The page answers in that order.
export function TapePanel({ entities, onOpenHealth, onOpenEvents }: { entities: Entity[]; onOpenHealth: () => void; onOpenEvents: () => void }) {
  const t = tapeReadings(entities)
  const used = t.slots.filter(e => e.attrs?.media === 'present').length
  const inDrives = t.cartridges.filter(e => e.attrs?.place === 'drive').length
  const inIO = t.ioSlots.filter(e => e.attrs?.media === 'present').length
  const labelled = t.cartridges.filter(e => e.attrs?.label)
  const open = t.ioDoors.filter(e => e.state_text === 'Open').length
  const frame = [...t.robots, ...t.modules, ...t.power, ...t.others]
  const missing = [!t.slots.length && 'its cartridge slots', !t.power.length && 'its power supplies', !t.network.length && 'its network ports'].filter(Boolean) as string[]
  return (
    <section className="panel tape-panel">
      <h2 className="panel-title">Tape library<button type="button" className="btn small" onClick={onOpenHealth}>All readings</button></h2>
      {t.faults.length > 0 && <div className="notice tape-alert" role="alert">{t.faults.slice(0, 4).map(e => `${short(e.name)}: ${e.state_text}`).join('. ')}.</div>}
      <div className="tape-grid">
        <div className="ups-node">
          <h3><HardDrive size={15} aria-hidden="true" />Drives</h3>
          {t.drives.length ? (
            <ul className="tape-drives">
              {t.drives.map(d => {
                const clean = t.cleaning.find(c => sameIndex(c, d))
                return (
                  <li key={d.id}>
                    <div className="tape-drive-head"><strong title={d.name}>{d.name}</strong><State e={d} /></div>
                    <ul className="ups-lines">
                      {clean && <li><span>Cleaning</span>{clean.state === 'warning' ? <Status kind="warning">Needed</Status> : <b>{clean.state_text}</b>}</li>}
                      {d.attrs?.mounts && <li><span>Cartridges loaded</span><b>{count(Number(d.attrs.mounts))} times</b></li>}
                      {Number(d.attrs?.power_on_hours) > 0 && <li><span>Powered on</span><b>{count(Number(d.attrs.power_on_hours))} h</b></li>}
                      {d.attrs?.serial && <li><span>{/^([0-9a-f]{2}:){7}[0-9a-f]{2}$/i.test(d.attrs.serial) ? 'World wide name' : 'Serial'}</span><b className="mono">{d.attrs.serial}</b></li>}
                    </ul>
                  </li>
                )
              })}
            </ul>
          ) : <p className="dim">No drives reported.</p>}
        </div>
        <div className="ups-node">
          <h3><Disc3 size={15} aria-hidden="true" />Cartridges</h3>
          {t.slots.length ? (
            <>
              <p className="ups-head">{count(used)}<span className="ups-state">of {count(t.slots.length)} slots filled</span></p>
              <div className="meter ups-meter" role="meter" aria-label="Slots filled" aria-valuemin={0} aria-valuemax={t.slots.length} aria-valuenow={used}><span style={{ width: `${(used / t.slots.length) * 100}%` }} /></div>
              <ul className="ups-lines">
                <li><span>Free slots</span><b>{count(t.slots.length - used)}</b></li>
                <li><span>In drives now</span><b>{count(inDrives)}</b></li>
                {t.ioSlots.length > 0 && <li><span>In the I/O station</span><b>{count(inIO)} of {count(t.ioSlots.length)}</b></li>}
                <li><span>Cleaning cartridges</span>{t.cleaners.length ? <b>{count(t.cleaners.length)}</b> : <Status kind="warning">None found</Status>}</li>
                {t.settings && <li><span>Automatic cleaning</span><b>{t.settings.state_text}</b></li>}
              </ul>
              {labelled.length > 0 && (
                <details className="tape-labels">
                  <summary>{labelled.length === 1 ? 'Show the labelled cartridge' : `Show the ${count(labelled.length)} labelled cartridges`}</summary>
                  <ul>{labelled.map(e => <li key={e.id} className={e.attrs.place === 'drive' ? 'in-drive' : undefined} title={`${e.attrs.place === 'drive' ? 'In a drive' : e.attrs.place === 'I/O station' ? 'In the I/O station' : 'In a slot'}: ${e.name}`}>{e.attrs.label}</li>)}</ul>
                </details>
              )}
            </>
          ) : <p className="dim">This library doesn't list its slots over SNMP.</p>}
        </div>
        <div className="ups-node">
          <h3><Server size={15} aria-hidden="true" />Library</h3>
          <ul className="ups-lines tape-parts">
            {t.library && <li><span>Whole library</span><State e={t.library} /></li>}
            {frame.map(e => <li key={e.id}><span title={e.name}>{e.attrs?.type === 'scsi controller' ? `Controller ${short(e.name).replace(/^Logical_Library: /, '')}` : short(e.name)}</span><State e={e} /></li>)}
            {t.ioDoors.length > 0 && <li><span>I/O station</span>{open ? <Status kind="warning">{open === t.ioDoors.length ? 'Open' : `${open} of ${t.ioDoors.length} open`}</Status> : <b>Closed, {t.ioDoors.length} {t.ioDoors.length === 1 ? 'slot' : 'slots'}</b>}</li>}
            {t.settings?.attrs?.frames && <li><span>Modules</span><b>{t.settings.attrs.frames}</b></li>}
            {t.logical.map(e => <li key={e.id}><span title={e.name}>Logical library {e.name}</span><b>{e.state_text}</b></li>)}
          </ul>
        </div>
      </div>
      {(t.fcPorts.length > 0 || t.driveLinks.length > 0 || t.network.length > 0) && (
        <>
          <h3 className="role-sub"><Network size={14} aria-hidden="true" /> Connections</h3>
          <dl className="role-states tape-links">
            {t.fcPorts.map(e => <div key={e.id}><dt title={e.attrs?.wwn}>{e.name || 'Fibre Channel port'}</dt><dd><State e={e} /></dd></div>)}
            {t.driveLinks.map(e => <div key={e.id}><dt title={e.attrs?.wwn}>{e.name}</dt><dd>{e.state_text === 'Link' ? <Status kind="good">Link{e.attrs?.speed ? `, ${e.attrs.speed}` : ''}</Status> : <span className="dim">{e.state_text}</span>}</dd></div>)}
            {t.network.map(e => <div key={e.id}><dt>{short(e.name)}</dt><dd>{e.state_text === 'Enabled' ? <span className="mono">{e.attrs?.address || 'Enabled'}</span> : <span className="dim">{e.state_text}</span>}</dd></div>)}
          </dl>
        </>
      )}
      <p className="dim tape-note">
        Drive and robot faults, such as a failed read or a stuck cartridge, arrive as SNMP traps and show under <button type="button" className="ipam-link" onClick={onOpenEvents}>Events</button>. Set the library to send its traps to this server.
        {missing.length > 0 && ` This library doesn't report ${missing.join(' or ')} over SNMP.`} No library reports the light level of its fibre modules or a power strip this way.
      </p>
    </section>
  )
}
