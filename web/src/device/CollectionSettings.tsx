import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '../lib/api'
import type { Device } from '../lib/types'
import { GROUPS, KIND_LABEL } from '../pages/Entities'

// Which tables are read from this device. Ports and system details are always read.
export function CollectionSettings({ device }: { device: Device }) {
  const queryClient = useQueryClient()
  const tables = useQuery({ queryKey: ['device-tables', device.id], queryFn: () => api.get<{ id: string; kind: string; rows: number; failure?: string; off: boolean }[]>(`/devices/${device.id}/collection`) })
  const [off, setOff] = useState(() => new Set(device.disabled_kinds))
  const save = useMutation({
    mutationFn: () => api.put(`/devices/${device.id}/collection`, { disabled_kinds: [...off] }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['device', device.id] })
      queryClient.invalidateQueries({ queryKey: ['device-entities', device.id] })
      queryClient.invalidateQueries({ queryKey: ['device-tables', device.id] })
    },
  })
  const changed = off.size !== device.disabled_kinds.length || device.disabled_kinds.some(kind => !off.has(kind))
  const toggle = (kind: string, on: boolean) => {
    const next = new Set(off)
    if (on) next.delete(kind)
    else next.add(kind)
    setOff(next)
  }
  return (
    <section className="panel collection-settings">
      <h2 className="panel-title">What to collect</h2>
      <p className="dim">Turning something off stops reading it from this device and removes what's held of it now. Ports and system details are always read.</p>
      {GROUPS.map(group => (
        <fieldset key={group.label}>
          <legend>{group.label}</legend>
          {group.kinds.map(kind => (
            <label key={kind} className="check"><input type="checkbox" checked={!off.has(kind)} onChange={e => toggle(kind, e.target.checked)} /> {KIND_LABEL[kind] ?? kind}</label>
          ))}
        </fieldset>
      ))}
      {/* One table of a kind, for a device that answers it slowly or wrongly. */}
      {!!tables.data?.filter(t => !off.has(t.kind)).length && (
        <details className="collection-tables" open={tables.data.some(t => t.off)}>
          <summary>Single tables ({tables.data.filter(t => !off.has(t.kind)).length} read from this device)</summary>
          <p className="dim">Each is one table of the device's MIBs. Switch one off if the device answers it slowly, or you don't need it.</p>
          <ul>
            {tables.data.filter(t => !off.has(t.kind)).map(t => (
              <li key={t.id}>
                <label className="check"><input type="checkbox" checked={!off.has(`table:${t.id}`)} onChange={e => toggle(`table:${t.id}`, e.target.checked)} /> <span className="mono">{t.id}</span></label>
                <span className="dim">{KIND_LABEL[t.kind] ?? t.kind}</span>
                <span className={t.failure ? 'collection-failed' : 'dim'}>{t.failure ? `Fails: ${t.failure === 'timeout' ? 'no answer in time' : t.failure}` : t.off && !t.rows ? 'Off' : `${t.rows} ${t.rows === 1 ? 'row' : 'rows'}`}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
      <div className="form-actions">
        <button type="button" className="btn primary" disabled={!changed || save.isPending} onClick={() => save.mutate()}>Save</button>
        {save.isSuccess && !changed && <span role="status" className="dim">Saved.</span>}
        {save.isError && <span role="alert" className="notice">{save.error.message}</span>}
      </div>
    </section>
  )
}
