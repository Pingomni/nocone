import cytoscape from 'cytoscape'
import { useContext, useEffect, useRef } from 'react'
import type { Device, Entity } from '../lib/types'
import { ThemeContext, token } from '../theme'
import { attr } from './AttrTable'

// This device in the middle, and what each of its ports says it's connected to.
export default function PortMap({ device, neighbours }: { device: Device; neighbours: Entity[] }) {
  const host = useRef<HTMLDivElement>(null)
  const theme = useContext(ThemeContext)
  useEffect(() => {
    if (!host.current) return
    const self = device.display_name || device.sys_name || device.host
    const seen = new Set<string>()
    const elements: cytoscape.ElementDefinition[] = [{ data: { id: 'self', label: self, self: 1 } }]
    neighbours.forEach((e, i) => {
      const remote = attr(e, ['remote_name', 'device_id']) || e.name
      const id = `n:${remote}`
      if (!seen.has(id)) {
        seen.add(id)
        elements.push({ data: { id, label: remote } })
      }
      const local = attr(e, ['local_port', 'port'])
      const theirs = attr(e, ['remote_port'])
      elements.push({ data: { id: `e${i}`, source: 'self', target: id, label: [local, theirs].filter(Boolean).join(' – ') } })
    })
    const instance = cytoscape({
      container: host.current,
      elements,
      layout: { name: 'concentric', concentric: node => (node.data('self') ? 2 : 1), levelWidth: () => 1, minNodeSpacing: 34, padding: 24 },
      style: [
        { selector: 'node', style: { label: 'data(label)', color: token('--ink'), 'font-size': 11, 'text-valign': 'bottom', 'text-margin-y': 4, 'background-color': token('--series-1'), width: 14, height: 14 } },
        { selector: 'node[self]', style: { width: 24, height: 24, 'font-weight': 'bold' } },
        { selector: 'edge', style: { width: 1.5, 'line-color': token('--axis'), 'curve-style': 'bezier', label: 'data(label)', 'font-size': 9, color: token('--ink2'), 'text-rotation': 'autorotate', 'text-background-color': token('--surface'), 'text-background-opacity': 1, 'text-background-padding': '2px' } },
      ],
      wheelSensitivity: 0.3,
      // A few neighbours would otherwise fill the page at a huge size.
      maxZoom: 1.4,
    })
    instance.ready(() => instance.center())
    return () => instance.destroy()
  }, [device, neighbours, theme])
  return <div className="port-map" ref={host} role="img" aria-label={`Map of what ${device.display_name || device.host} is connected to. The Neighbours section lists the same links.`} />
}
