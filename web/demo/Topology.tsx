import { useEffect, useRef } from 'react'
import cytoscape from 'cytoscape'
import { topoEdges, topoNodes } from '../data'
import { token, type Theme } from '../theme'
import { hideTip, showTip } from '../tip'

const PAD = 44
const MARK = { good: '✓', warning: '!', critical: '×', external: '' }

export function Topology({ theme, vertical }: { theme: Theme; vertical: boolean }) {
  const host = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const el = host.current!
    // Tall phone layout: run the map top to bottom so labels stay readable.
    const at = (x: number, y: number) => (vertical ? { x: y, y: x } : { x, y })
    const fills = { good: token('--good'), warning: token('--warning'), critical: token('--critical'), external: token('--neutral') }
    const cy = cytoscape({
      container: el,
      userZoomingEnabled: false,
      userPanningEnabled: false,
      boxSelectionEnabled: false,
      layout: { name: 'preset', fit: true, padding: PAD },
      elements: [
        ...topoNodes.map(n => ({
          data: { id: n.id, label: `${n.id}\n${n.note}`, mark: MARK[n.status], fill: fills[n.status], ink: n.status === 'warning' ? '#0b0b0b' : '#ffffff', note: n.note },
          position: at(n.x, n.y),
        })),
        ...topoEdges.map(e => ({
          data: { id: `${e.a}-${e.b}`, source: e.a, target: e.b, label: e.label, color: token(e.down ? '--critical' : '--base') },
        })),
      ],
      style: [
        { selector: 'node', style: { width: 26, height: 26, shape: 'round-rectangle', 'background-color': 'data(fill)', label: 'data(mark)', color: 'data(ink)', 'font-size': 14, 'font-weight': 700, 'text-valign': 'center', 'text-halign': 'center', 'font-family': 'system-ui, sans-serif' } },
        { selector: 'node.caption', style: { label: 'data(label)', color: token('--ink'), 'font-size': 12, 'font-weight': 400, 'text-valign': 'bottom', 'text-margin-y': 5, 'text-wrap': 'wrap', 'text-max-width': '130px', 'text-background-color': token('--surface'), 'text-background-opacity': 1, 'text-background-padding': '1px' } },
        { selector: 'edge', style: { width: 2, 'line-color': 'data(color)', 'curve-style': 'straight', label: 'data(label)', 'font-size': 10, color: token('--ink2'), 'text-background-color': token('--surface'), 'text-background-opacity': 1, 'text-background-padding': '2px', 'font-family': 'system-ui, sans-serif' } },
      ],
    })
    // Cytoscape allows one label per node, so a small unselectable twin carries the caption.
    cy.batch(() => {
      topoNodes.forEach(n => {
        const twin = cy.add({ group: 'nodes', data: { id: `${n.id}#caption`, label: `${n.id}\n${n.note}`, mark: '', fill: 'transparent', ink: '#000000' }, position: { x: at(n.x, n.y).x, y: at(n.x, n.y).y + 13 }, grabbable: false, selectable: false })
        twin.addClass('caption')
        twin.style({ width: 1, height: 1, 'background-opacity': 0, events: 'no' })
      })
    })
    cy.fit(undefined, PAD)
    cy.on('drag', 'node', e => {
      const n = e.target
      const p = n.position()
      cy.getElementById(`${n.id()}#caption`).position({ x: p.x, y: p.y + 13 })
    })
    cy.on('mousemove', 'node', e => {
      const ev = e.originalEvent as MouseEvent
      const n = topoNodes.find(t => t.id === e.target.id())
      if (n) showTip(n.id, [{ name: 'Status', value: n.note, color: fills[n.status] }], ev.clientX, ev.clientY)
    })
    cy.on('mouseout', 'node', hideTip)
    const observer = new ResizeObserver(() => {
      cy.resize()
      cy.fit(undefined, PAD)
    })
    observer.observe(el)
    return () => {
      observer.disconnect()
      hideTip()
      cy.destroy()
    }
  }, [theme, vertical])

  return <div className="fill" ref={host} role="img" aria-label={`Network map of ${topoNodes.length} devices. Use the Table button to list them.`} />
}
