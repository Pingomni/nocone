import { Download } from 'lucide-react'
import { count } from '../lib/format'
import type { Device, Entity, Port } from '../lib/types'
import { FieldTable } from './FieldTable'

// What NOCOne holds for a device. Credentials are never part of a device, so none can appear here.
export function DataTab({ device, ports, entities }: { device: Device; ports: Port[]; entities: Entity[] }) {
  const kinds = new Map<string, number>()
  for (const e of entities) kinds.set(e.kind, (kinds.get(e.kind) ?? 0) + 1)
  function download() {
    const url = URL.createObjectURL(new Blob([JSON.stringify({ device, ports, entities }, null, 2)], { type: 'application/json' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `${(device.display_name || device.sys_name || device.host).replaceAll(/[^A-Za-z0-9.-]+/g, '-')}.json`
    link.click()
    URL.revokeObjectURL(url)
  }
  return (
    <div className="data-tab">
      <section className="panel">
        <h2 className="panel-title">Device<button type="button" className="btn small" onClick={download}><Download size={14} aria-hidden="true" /> Download everything</button></h2>
        <FieldTable fields={device as unknown as Record<string, unknown>} />
      </section>
      <section className="panel">
        <h2 className="panel-title">What was collected</h2>
        <FieldTable fields={{ port: count(ports.length), ...Object.fromEntries([...kinds].sort(([a], [b]) => a.localeCompare(b)).map(([kind, n]) => [kind, count(n)])) }} />
      </section>
    </div>
  )
}
