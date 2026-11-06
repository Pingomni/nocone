import { Plus, X } from 'lucide-react'
import { DAYS, DAY_NAMES, ZONES, localZone } from '../lib/duty'
import type { Duty } from '../lib/types'

/** When a channel is on call: always, or at some times of the week. */
export function DutyEditor({ value, onChange }: { value: Duty | null; onChange: (d: Duty | null) => void }) {
  const set = (i: number, patch: Partial<Duty['windows'][number]>) => value && onChange({ ...value, windows: value.windows.map((w, j) => (j === i ? { ...w, ...patch } : w)) })
  return (
    <fieldset className="duty">
      <legend>On call</legend>
      <div className="segmented" role="group" aria-label="When the channel is on call">
        <button type="button" aria-pressed={!value} onClick={() => onChange(null)}>Always</button>
        <button type="button" aria-pressed={!!value} onClick={() => onChange(value ?? { tz: localZone(), windows: [{ days: [1, 2, 3, 4, 5], from: '08:00', to: '18:00' }] })}>At these times</button>
      </div>
      {value && (
        <>
          <p className="hint">New alerts go to this channel only at these times. It still hears when an alert it was told about clears. An end before the start runs overnight; the same start and end is the whole day.</p>
          {value.windows.map((w, i) => (
            <div className="duty-window" key={i}>
              <div className="duty-days" role="group" aria-label={`Days for time ${i + 1}`}>
                {DAYS.map((d, n) => (
                  <button key={d} type="button" aria-pressed={w.days.includes(n + 1)} title={DAY_NAMES[n]}
                    onClick={() => set(i, { days: w.days.includes(n + 1) ? w.days.filter(x => x !== n + 1) : [...w.days, n + 1] })}>{d}</button>
                ))}
              </div>
              <label className="duty-time">From<input className="input compact" type="time" required value={w.from} onChange={e => set(i, { from: e.target.value })} /></label>
              <label className="duty-time">To<input className="input compact" type="time" required value={w.to} onChange={e => set(i, { to: e.target.value })} /></label>
              <button type="button" className="btn small" aria-label={`Remove time ${i + 1}`} disabled={value.windows.length === 1} onClick={() => onChange({ ...value, windows: value.windows.filter((_, j) => j !== i) })}><X size={14} aria-hidden="true" /></button>
            </div>
          ))}
          <div className="duty-foot">
            <button type="button" className="btn small" disabled={value.windows.length >= 14} onClick={() => onChange({ ...value, windows: [...value.windows, { days: [6, 7], from: '00:00', to: '00:00' }] })}><Plus size={14} aria-hidden="true" /> Add time</button>
            <label className="duty-zone">Timezone<select className="input compact" value={value.tz} onChange={e => onChange({ ...value, tz: e.target.value })}>
              {(ZONES.includes(value.tz) ? ZONES : [value.tz, ...ZONES]).map(z => <option key={z}>{z}</option>)}
            </select></label>
          </div>
        </>
      )}
    </fieldset>
  )
}
