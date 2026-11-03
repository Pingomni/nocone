import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '../lib/api'
import type { Device } from '../lib/types'
import { GROUPS, KIND_LABEL } from '../pages/Entities'

// Which tables are read from this device. Ports and system details are always read.
export function CollectionSettings({ device }: { device: Device }) {
  const queryClient = useQueryClient()
  const [off, setOff] = useState(() => new Set(device.disabled_kinds))
  const save = useMutation({
    mutationFn: () => api.put(`/devices/${device.id}/collection`, { disabled_kinds: [...off] }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['device', device.id] })
      queryClient.invalidateQueries({ queryKey: ['device-entities', device.id] })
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
      <div className="form-actions">
        <button type="button" className="btn primary" disabled={!changed || save.isPending} onClick={() => save.mutate()}>Save</button>
        {save.isSuccess && !changed && <span role="status" className="dim">Saved.</span>}
        {save.isError && <span role="alert" className="notice">{save.error.message}</span>}
      </div>
    </section>
  )
}
