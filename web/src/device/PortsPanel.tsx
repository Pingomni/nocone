import { UPlotChart } from '../charts/UPlotChart'
import { bits, count } from '../lib/format'
import { isPhysical } from '../lib/ports'
import type { Port, RangeResult } from '../lib/types'

const MAX_CHIPS = 48
const use = (p: Port) => (p.speed_bps > 0 ? Math.max(p.in_bps, p.out_bps) / p.speed_bps : 0)

function stateOf(p: Port) {
  if (!p.admin_up) return 'off'
  return p.oper_up ? 'up' : 'down'
}

// The counts come with words as well as color, so that they read the same for everyone.
export function PortsPanel({ deviceId, ports, traffic, onOpenPorts, onSelect }: { deviceId: string; ports: Port[]; traffic: RangeResult | undefined; onOpenPorts: () => void; onSelect: (id: string) => void }) {
  const up = ports.filter(p => p.admin_up && p.oper_up).length
  const down = ports.filter(p => p.admin_up && !p.oper_up).length
  const off = ports.filter(p => !p.admin_up).length
  // Hardware first, then down ports, because they're what someone opens this page to find, then the busiest.
  const rank = (p: Port) => (stateOf(p) === 'down' ? 0 : stateOf(p) === 'up' ? 1 : 2)
  const hardware = (p: Port) => (isPhysical(p) ? 0 : 1)
  const chips = [...ports].sort((a, b) => hardware(a) - hardware(b) || rank(a) - rank(b) || use(b) - use(a) || a.if_index - b.if_index)
  return (
    <section className="panel">
      <h2 className="panel-title">Ports<button type="button" className="btn small" onClick={onOpenPorts}>All {count(ports.length)} ports</button></h2>
      <div className="chart small"><UPlotChart data={traffic} colors={['--series-1', '--series-2']} fmt={bits} area label="Device traffic" compact history={{ src: `/devices/${deviceId}/metrics?kind=traffic`, area: true }} /></div>
      <dl className="port-counts">
        <div><dt>Total</dt><dd>{count(ports.length)}</dd></div>
        <div className="up"><dt>Up</dt><dd>{count(up)}</dd></div>
        <div className="down"><dt>Down</dt><dd>{count(down)}</dd></div>
        <div className="off"><dt>Disabled</dt><dd>{count(off)}</dd></div>
      </dl>
      <div className="port-chips">
        {chips.slice(0, MAX_CHIPS).map(p => <button type="button" key={p.id} className={`port-chip ${stateOf(p)}`} title={p.alias || undefined} onClick={() => onSelect(p.id)}>{p.name || `#${p.if_index}`}</button>)}
        {chips.length > MAX_CHIPS && <button type="button" className="port-chip more" onClick={onOpenPorts}>{count(chips.length - MAX_CHIPS)} more</button>}
      </div>
    </section>
  )
}
