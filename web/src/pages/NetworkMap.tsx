import { useQuery } from '@tanstack/react-query'
import cytoscape from 'cytoscape'
import { useContext, useEffect, useRef, useState } from 'react'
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

// The map alone can sit in a dashboard, where the page's heading and table don't belong.
export function MapView({ embedded }: { embedded?: boolean }) {
  const theme = useContext(ThemeContext)
  const navigate = useNavigate()
  const topology = useQuery({ queryKey: ['topology'], queryFn: () => api.get<Topology>('/topology'), refetchInterval: 30_000 })
  const host = useRef<HTMLDivElement>(null)
  const cy = useRef<cytoscape.Core | null>(null)
  const [showTable, setShowTable] = useState(false)
  const signature = topology.data ? JSON.stringify([topology.data.nodes.map(n => n.id), topology.data.links.map(l => `${l.source}-${l.target}`)]) : ''

  useEffect(() => {
    if (!host.current || !topology.data || showTable) return
    const instance = cytoscape({
      container: host.current,
      wheelSensitivity: 0.3,
      elements: [
        ...topology.data.nodes.map(n => ({ data: { id: n.id, label: n.label, status: n.status, external: n.external } })),
        ...topology.data.links.map(l => ({ data: { id: `${l.source}|${l.target}`, source: l.source, target: l.target } })),
      ],
      style: [
        { selector: 'node', style: { width: 28, height: 28, shape: 'round-rectangle', label: 'data(label)', color: token('--ink'), 'font-size': 12, 'text-valign': 'bottom', 'text-margin-y': 6, 'font-family': 'system-ui, sans-serif', 'text-background-color': token('--surface'), 'text-background-opacity': 1, 'text-background-padding': '2px' } },
        { selector: 'edge', style: { 'curve-style': 'bezier', label: 'data(text)', 'font-size': 11, color: token('--ink2'), 'text-background-color': token('--surface'), 'text-background-opacity': 1, 'text-background-padding': '2px', 'font-family': 'system-ui, sans-serif' } },
      ],
      // Laid out in a space of its own, so a container that is still sizing can't squeeze the network into a knot.
      layout: { name: 'cose', animate: false, padding: 60, randomize: true, boundingBox: { x1: 0, y1: 0, w: 820, h: 440 }, nodeDimensionsIncludeLabels: true, nodeOverlap: 40, componentSpacing: 70, gravity: 1, numIter: 2500, nodeRepulsion: () => 120000, idealEdgeLength: () => 130 } as cytoscape.LayoutOptions,
      maxZoom: 1.1, // a few devices shouldn't fill the screen
    })
    instance.fit(undefined, 60)
    instance.on('tap', 'node', e => {
      if (!e.target.data('external')) navigate(`/devices/${e.target.id()}`)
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
  }, [signature, theme, showTable])

  // Status and load update in place, so nodes a user has arranged stay where they are.
  useEffect(() => {
    const instance = cy.current
    if (!instance || !topology.data) return
    for (const n of topology.data.nodes) {
      instance.getElementById(n.id).style({ 'background-color': nodeColor(n.status, n.external) }).data('label', `${GLYPH[n.status] ?? ''} ${n.label}`.trim())
    }
    for (const l of topology.data.links) {
      instance.getElementById(`${l.source}|${l.target}`)
        .style({ 'line-color': linkColor(l.use_percent), width: 2 + Math.min(6, l.use_percent / 15) })
        .data('text', `${l.use_percent.toFixed(0)}% · ${bits(l.bps)}`)
    }
  }, [topology.data, signature, theme, showTable])

  const data = topology.data
  return (
    <div className={embedded ? 'map-embedded' : undefined}>
      {!embedded && <div className="head">
        <h1>Network map<span className="sub">Built from LLDP and CDP. Link color shows current load. Drag to arrange, and select a device to open it.</span></h1>
        <button className="btn" aria-pressed={showTable} onClick={() => setShowTable(v => !v)}>{showTable ? 'Map' : 'Table'}</button>
      </div>}
      <section className="card">
        <div className="legend">
          <span><i className="sq" style={{ background: 'var(--series-1)' }} />Under 50%</span>
          <span><i className="sq" style={{ background: 'var(--warning)' }} />50–80%</span>
          <span><i className="sq" style={{ background: 'var(--serious)' }} />80–90%</span>
          <span><i className="sq" style={{ background: 'var(--critical)' }} />Over 90%</span>
        </div>
        {topology.isError && <div className="notice" role="alert">{topology.error.message}</div>}
        {data && data.nodes.length === 0 && <p className="dim">No devices yet. Add some and the map fills in as neighbours are discovered.</p>}
        {data && data.nodes.length > 0 && data.links.length === 0 && !showTable && <p className="dim">No links found yet. Links come from LLDP and CDP, which are collected every few minutes.</p>}
        {showTable && data ? (
          <div className="tbl">
            <table>
              <thead><tr><th>From</th><th>Port</th><th>To</th><th>Port</th><th className="num">Load</th><th className="num">Traffic</th></tr></thead>
              <tbody>
                {data.links.map(l => {
                  const label = (id: string) => data.nodes.find(n => n.id === id)?.label ?? id
                  return <tr key={`${l.source}|${l.target}`}><td>{label(l.source)}</td><td className="mono">{l.source_port || '–'}</td><td>{label(l.target)}</td><td className="mono">{l.target_port || '–'}</td><td className="num">{l.use_percent.toFixed(0)}%</td><td className="num">{bits(l.bps)}</td></tr>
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

