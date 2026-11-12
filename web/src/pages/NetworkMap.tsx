import { useQuery } from '@tanstack/react-query'
import cytoscape from 'cytoscape'
import { useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { bits } from '../lib/format'
import type { Topology } from '../lib/types'
import { ThemeContext, token } from '../theme'

function linkColor(percent: number): string {
  if (percent >= 90) return token('--critical')
  if (percent >= 80) return token('--serious')
  if (percent >= 50) return token('--warning')
  return token('--series-1')
}

function nodeColor(status: string, external: boolean): string {
  if (external) return token('--neutral')
  if (status === 'up') return token('--good')
  if (status === 'down') return token('--critical')
  if (status === 'snmp_down') return token('--warning')
  return token('--neutral')
}

const GLYPH: Record<string, string> = { up: '✓', down: '×', snmp_down: '!', unknown: '' }

export default function NetworkMap() {
  usePageTitle('Network map')
  return <MapView />
}

const POSITIONS = 'nocone-map-positions-2'

function savedPositions(): Record<string, { x: number; y: number }> {
  try {
    return JSON.parse(localStorage.getItem(POSITIONS) ?? '{}') ?? {}
  } catch {
    return {}
  }
}

const ROW = 150

// Linked devices are laid out as a tree from the best-connected one, so the same network always
// draws the same way. Devices with no links sit in rows underneath instead of drifting about.
function arrange(cy: cytoscape.Core, width: number) {
  // A narrow screen gets fewer devices to a row, closer together, so their names stay readable
  // instead of the whole map shrinking to fit.
  const narrow = width < 560
  const GAP = narrow ? 128 : 180
  const WIDEST = narrow ? Math.max(2, Math.floor(width / GAP)) : 8
  // The root is the monitored device with the most monitored neighbours: the core, not the access router with the most customers.
  const weight = (n: cytoscape.NodeSingular) => (n.data('external') ? 0 : 1000 + 10 * n.neighborhood('node[!external]').length) + n.degree(false)
  const byName = (x: cytoscape.NodeSingular, y: cytoscape.NodeSingular) => Number(x.data('external')) - Number(y.data('external')) || String(x.data('name')).localeCompare(String(y.data('name')))
  const linked = cy.nodes().filter(n => n.degree(false) > 0)
  const lone = cy.nodes().filter(n => n.degree(false) === 0)
  let across = 0
  let bottom = -ROW
  // Components are found among nodes and their edges together; nodes alone are each their own.
  for (const part of linked.union(linked.connectedEdges()).components()) {
    const members = part.nodes().toArray()
    const root = members.reduce((best, n) => (weight(n) > weight(best) ? n : best), members[0])
    // Breadth first: each row holds what is one more link away from the root.
    const placed = new Set([root.id()])
    const rows: cytoscape.NodeSingular[][] = []
    let level = [root]
    while (level.length > 0) {
      for (let i = 0; i < level.length; i += WIDEST) rows.push(level.slice(i, i + WIDEST))
      const next: cytoscape.NodeSingular[] = []
      for (const n of level) {
        for (const m of (n.neighborhood('node').toArray() as cytoscape.NodeSingular[]).sort(byName)) {
          if (placed.has(m.id())) continue
          placed.add(m.id())
          next.push(m)
        }
      }
      level = next
    }
    const width = Math.max(...rows.map(r => r.length)) * GAP
    // Side by side where there is room; one under another on a narrow screen.
    const top = narrow ? bottom + ROW : 0
    const left = narrow ? 0 : across
    rows.forEach((row, r) => row.forEach((n, i) => n.position({ x: left + width / 2 + (i - (row.length - 1) / 2) * GAP, y: top + r * ROW })))
    across = narrow ? Math.max(across, width) : across + width + GAP / 2
    bottom = Math.max(bottom, top + (rows.length - 1) * ROW)
  }
  const columns = Math.min(WIDEST, Math.max(narrow ? 2 : 4, Math.round(across / GAP)))
  const alone = lone.toArray() as cytoscape.NodeSingular[]
  alone.sort(byName).forEach((n, i) => {
    n.position({ x: GAP / 2 + (i % columns) * GAP, y: bottom + ROW + Math.floor(i / columns) * 100 })
  })
}

// The map alone can sit in a dashboard, where the page's heading and table don't belong.
export function MapView({ embedded }: { embedded?: boolean }) {
  const theme = useContext(ThemeContext)
  const navigate = useNavigate()
  const topology = useQuery({ queryKey: ['topology'], queryFn: () => api.get<Topology>('/topology'), refetchInterval: 30_000 })
  const host = useRef<HTMLDivElement>(null)
  const cy = useRef<cytoscape.Core | null>(null)
  const [showTable, setShowTable] = useState(false)
  const [showOthers, setShowOthers] = useState(true)
  const [arranged, setArranged] = useState(() => Object.keys(savedPositions()).length > 0)
  const [layoutRun, setLayoutRun] = useState(0)
  const all = topology.data
  const others = all?.nodes.filter(n => n.external).length ?? 0
  const shown = useMemo(() => {
    if (!all || showOthers) return all
    const keep = new Set(all.nodes.filter(n => !n.external).map(n => n.id))
    return { nodes: all.nodes.filter(n => keep.has(n.id)), links: all.links.filter(l => keep.has(l.source) && keep.has(l.target)) }
  }, [all, showOthers])
  const signature = shown ? JSON.stringify([shown.nodes.map(n => n.id), shown.links.map(l => `${l.source}-${l.target}`)]) : ''
  const unlinked = shown ? shown.nodes.filter(n => !n.external && !shown.links.some(l => l.source === n.id || l.target === n.id)).length : 0

  useEffect(() => {
    if (!host.current || !shown || showTable) return
    const ink = token('--ink')
    const ink2 = token('--ink2')
    const surface = token('--surface')
    const font = '"Inter Variable", system-ui, sans-serif'
    const instance = cytoscape({
      container: host.current,
      wheelSensitivity: 0.3,
      elements: [
        ...shown.nodes.map(n => ({ data: { id: n.id, name: n.label, label: n.label, status: n.status, external: n.external, group: !!n.count } })),
        ...shown.links.map(l => ({ data: { id: `${l.source}|${l.target}`, source: l.source, target: l.target } })),
      ],
      style: [
        { selector: 'node', style: { width: 30, height: 30, shape: 'round-rectangle', label: 'data(label)', color: ink, 'font-size': 12, 'font-weight': 600, 'text-valign': 'bottom', 'text-margin-y': 7, 'font-family': font, 'text-wrap': 'wrap', 'text-max-width': '150px', 'text-background-color': surface, 'text-background-opacity': 0.9, 'text-background-padding': '2px', 'border-width': 2, 'border-color': surface } },
        // Equipment this installation doesn't monitor is drawn hollow and small: it is context, not the network.
        { selector: 'node[?external]', style: { width: 16, height: 16, shape: 'ellipse', 'background-color': surface, 'border-width': 1.5, 'border-style': 'dashed', 'border-color': ink2, color: ink2, 'font-size': 11, 'font-weight': 400 } },
        { selector: 'node[?group]', style: { width: 34, height: 34, 'border-style': 'solid', 'background-color': token('--raise') } },
        { selector: 'edge', style: { 'curve-style': 'bezier', label: 'data(text)', 'font-size': 10.5, color: ink2, 'text-wrap': 'wrap', 'text-background-color': surface, 'text-background-opacity': 1, 'text-background-padding': '2px', 'font-family': font } },
        { selector: 'node:active', style: { 'overlay-opacity': 0.08 } },
      ],
      layout: { name: 'preset' },
      maxZoom: 1.15, // a few devices shouldn't fill the screen
      minZoom: 0.2,
    })
    arrange(instance, host.current.clientWidth)
    const saved = savedPositions()
    instance.nodes().forEach(n => {
      const at = saved[n.id()]
      if (at) n.position(at)
    })
    const wide = host.current.clientWidth
    const box = instance.elements().boundingBox({})
    if (wide < 560 && box.w > 0 && !Object.keys(saved).length) {
      // On a narrow screen the map is as wide as the screen and runs downwards, to be dragged
      // through, rather than shrunk until its names can't be read.
      const zoom = Math.min(1.1, (wide - 28) / box.w)
      instance.zoom(zoom)
      instance.pan({ x: (wide - box.w * zoom) / 2 - box.x1 * zoom, y: 18 - box.y1 * zoom })
    } else {
      instance.fit(undefined, 50)
    }
    instance.on('tap', 'node', e => {
      if (!e.target.data('external')) navigate(`/devices/${e.target.id()}`)
    })
    // Where someone puts a device is where it stays, on this browser.
    instance.on('dragfree', 'node', () => {
      const next = savedPositions()
      instance.nodes().forEach(n => { next[n.id()] = n.position() })
      try { localStorage.setItem(POSITIONS, JSON.stringify(next)) } catch { /* it is arranged again next time */ }
      setArranged(true)
    })
    cy.current = instance
    const observer = new ResizeObserver(() => instance.resize())
    observer.observe(host.current)
    return () => {
      observer.disconnect()
      instance.destroy()
      cy.current = null
    }
    // Rebuilt only when the shape of the network changes; live values are applied below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [signature, theme, showTable, layoutRun])

  // Status and load update in place, so nodes a user has arranged stay where they are.
  useEffect(() => {
    const instance = cy.current
    if (!instance || !shown) return
    for (const n of shown.nodes) {
      const node = instance.getElementById(n.id)
      if (n.count) node.data('label', `${n.count} neighbours\non ${n.label || 'one port'}`)
      else if (n.external) node.data('label', n.label)
      else node.style({ 'background-color': nodeColor(n.status, false) }).data('label', `${GLYPH[n.status] ?? ''} ${n.label}`.trim())
    }
    const kinds = new Map(shown.nodes.map(n => [n.id, n]))
    for (const l of shown.links) {
      const outside = kinds.get(l.target)?.external || kinds.get(l.source)?.external
      instance.getElementById(`${l.source}|${l.target}`)
        .style({ 'line-color': l.bps > 0 ? linkColor(l.use_percent) : token('--axis'), 'line-style': outside ? 'dashed' : l.found === 'network' ? 'dotted' : 'solid', width: outside || l.found === 'network' ? 1.5 : 2 + Math.min(6, l.use_percent / 15) })
        .data('text', l.found === 'network' ? (l.via ?? '') : l.bps > 0 ? (l.use_percent > 0 ? `${l.use_percent.toFixed(0)}% · ${bits(l.bps)}` : bits(l.bps)) : '')
    }
  }, [shown, signature, theme, showTable, layoutRun])

  function resetLayout() {
    try { localStorage.removeItem(POSITIONS) } catch { /* nothing was kept */ }
    setArranged(false)
    setLayoutRun(n => n + 1)
  }

  const data = shown
  return (
    <div className={embedded ? 'map-embedded' : undefined}>
      {!embedded && <div className="head">
        <h1>Network map<span className="sub">How your devices connect: from LLDP and CDP where they run, and otherwise from the subnets devices share. Drag a device to place it, and select one to open it.</span></h1>
        {others > 0 && <label className="ipam-check"><input type="checkbox" checked={showOthers} onChange={e => setShowOthers(e.target.checked)} /> Show equipment that isn't monitored ({others})</label>}
        {arranged && !showTable && <button className="btn" onClick={resetLayout}>Arrange again</button>}
        <button className="btn" aria-pressed={showTable} onClick={() => setShowTable(v => !v)}>{showTable ? 'Map' : 'Table'}</button>
      </div>}
      <section className="card">
        <div className="legend">
          <span className="dim">Link load</span>
          <span><i className="sq" style={{ background: 'var(--series-1)' }} />Under 50%</span>
          <span><i className="sq" style={{ background: 'var(--warning)' }} />50–80%</span>
          <span><i className="sq" style={{ background: 'var(--serious)' }} />80–90%</span>
          <span><i className="sq" style={{ background: 'var(--critical)' }} />Over 90%</span>
          {data?.links.some(l => l.found === 'network') && <span><i className="map-key-net" />Same network, no direct link seen</span>}
          {others > 0 && showOthers && <span><i className="map-key-other" />Not monitored</span>}
        </div>
        {topology.isError && <div className="notice" role="alert">{topology.error.message}</div>}
        {data && data.nodes.length === 0 && <p className="dim">No devices yet. Add some and the map fills in as neighbours are discovered.</p>}
        {data && unlinked > 0 && !showTable && <p className="dim map-note">{unlinked === 1 ? '1 device shows' : `${unlinked} devices show`} no links: nothing it reports ties it to another device here.</p>}
        {showTable && data ? (
          <div className="tbl">
            <table>
              <thead><tr><th>From</th><th>Port</th><th>To</th><th>Port</th><th>Known from</th><th className="num">Load</th><th className="num">Traffic</th></tr></thead>
              <tbody>
                {data.links.map(l => {
                  const label = (id: string) => data.nodes.find(n => n.id === id)?.label ?? id
                  return <tr key={`${l.source}|${l.target}`}><td>{label(l.source)}</td><td className="mono">{l.source_port || '–'}</td><td>{label(l.target)}</td><td className="mono">{l.target_port || '–'}</td><td>{l.found === 'link' ? `Point-to-point subnet ${l.via}` : l.found === 'network' ? `Shared network ${l.via}` : 'LLDP or CDP'}</td><td className="num">{l.use_percent.toFixed(0)}%</td><td className="num">{bits(l.bps)}</td></tr>
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="map"><div className="cy" ref={host} role="img" aria-label="Network map. Use the Table button for a list of links." /></div>
        )}
      </section>
    </div>
  )
}

