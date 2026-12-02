import { bits, count } from '../lib/format'
import { isPhysical } from '../lib/ports'
import type { Port } from '../lib/types'

const MAX_LOGICAL = 24

type State = 'up' | 'down' | 'empty' | 'off'

// A port that's switched on with nothing plugged in is only a fault when someone described it:
// an unused port on a 48-port switch isn't news. The same rule raises "Described port down".
function stateOf(p: Port): State {
  if (!p.admin_up) return 'off'
  if (p.oper_up) return 'up'
  return p.alias.trim() ? 'down' : 'empty'
}

const WORDS: Record<State, string> = { up: 'Up', down: 'Down', empty: 'Nothing connected', off: 'Disabled' }

const use = (p: Port) => (p.speed_bps > 0 ? Math.min(1, Math.max(p.in_bps, p.out_bps) / p.speed_bps) : 0)

function speed(bps: number) {
  if (!bps) return ''
  return bps >= 1e9 ? `${bps / 1e9} Gb/s` : `${bps / 1e6} Mb/s`
}

function describe(p: Port) {
  const s = stateOf(p)
  const lines = [p.name || `#${p.if_index}`, p.position ? `On ${p.position}` : '', p.alias, [WORDS[s], speed(p.speed_bps)].filter(Boolean).join(', ')]
  if (s === 'up') lines.push(`In ${bits(p.in_bps)}, out ${bits(p.out_bps)}`)
  return lines.filter(Boolean).join('\n')
}

/** The ports of one slot or module, in the order the faceplate prints them. */
interface Group { key: string; ports: { port: Port; number: string }[] }

// Ports are grouped by their name without the last number, so ethernet1/1/1 to ethernet1/1/54 are
// one row of jacks, and numbered by that last number.
function groups(ports: Port[]): Group[] {
  const byKey = new Map<string, Group>()
  for (const port of ports) {
    // A firewall's named interface is drawn where it sits on the panel, when that's known.
    const m = /^(.*?)(\d+)$/.exec(port.position || port.name || '')
    const key = m ? m[1] : ''
    // A port with no number, such as the management port, is labelled by its name.
    const number = m ? m[2] : /^(management|mgmt)/i.test(port.name) ? 'mgmt' : (port.name || `#${port.if_index}`).slice(0, 4)
    const group = byKey.get(key) ?? { key, ports: [] }
    group.ports.push({ port, number })
    byKey.set(key, group)
  }
  const all = [...byKey.values()]
  for (const g of all) g.ports.sort((a, b) => (Number(a.number) || 0) - (Number(b.number) || 0) || a.port.if_index - b.port.if_index)
  return all.sort((a, b) => a.ports[0].port.if_index - b.ports[0].port.if_index)
}

function Jack({ port, number, onSelect }: { port: Port; number: string; onSelect: (id: string) => void }) {
  const s = stateOf(port)
  const level = s === 'up' ? use(port) : 0
  return (
    <button type="button" className={`jack is-${s}`} title={describe(port)} aria-label={describe(port).replace(/\n/g, ', ')} onClick={() => onSelect(port.id)}>
      <b className="led">{s === 'up' && <i style={{ height: `${Math.max(14, level * 100)}%` }} />}</b>
      <span>{number}</span>
    </button>
  )
}

// The device's front panel: every physical port as a jack, odd numbers on top and even below as
// most switches print them, lit by state and filled by how busy it is. Logical ports follow.
export function PortsPanel({ ports, onOpenPorts, onSelect }: { ports: Port[]; onOpenPorts: () => void; onSelect: (id: string) => void }) {
  const physical = ports.filter(isPhysical)
  const logical = ports.filter(p => !isPhysical(p))
  const tally = (s: State) => ports.filter(p => stateOf(p) === s).length
  const counts = (['up', 'down', 'empty', 'off'] as State[]).map(s => ({ s, n: tally(s) })).filter(c => c.n > 0 || c.s === 'down')
  const slots = groups(physical)
  return (
    <section className="panel faceplate-panel">
      <h2 className="panel-title">Ports<button type="button" className="btn small" onClick={onOpenPorts}>All {count(ports.length)} ports</button></h2>
      <ul className="port-tally">
        {counts.map(({ s, n }) => <li key={s} className={`tally-${s}`}><b>{count(n)}</b> {WORDS[s].toLowerCase()}</li>)}
      </ul>
      {slots.length > 0 && (
        <div className="faceplate">
          {slots.map(g => (
            <div className="slot" key={g.key} aria-label={g.key ? `Ports ${g.key}…` : 'Ports'} role="group">
              {g.key && <span className="slot-name">{g.key.replace(/[/.:-]$/, '')}</span>}
              <div className="jacks" style={{ gridTemplateColumns: `repeat(${Math.ceil(g.ports.length / 2)}, var(--jack))` }}>
                {g.ports.map(({ port, number }, i) => (
                  <div key={port.id} className={i % 2 === 0 ? 'jack-top' : 'jack-bottom'}><Jack port={port} number={number} onSelect={onSelect} /></div>
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
      {logical.length > 0 && (
        <div className="logical-ports">
          <h3>{physical.length ? 'Logical ports' : 'Interfaces'} <span className="dim">{count(logical.length)}</span></h3>
          <div className="port-chips">
            {[...logical].sort((a, b) => a.if_index - b.if_index).slice(0, MAX_LOGICAL).map(p => (
              <button type="button" key={p.id} className={`port-chip ${stateOf(p) === 'empty' ? 'idle' : stateOf(p)}`} title={describe(p)} onClick={() => onSelect(p.id)}>{p.name || `#${p.if_index}`}</button>
            ))}
            {logical.length > MAX_LOGICAL && <button type="button" className="port-chip more" onClick={onOpenPorts}>{count(logical.length - MAX_LOGICAL)} more</button>}
          </div>
        </div>
      )}
    </section>
  )
}
