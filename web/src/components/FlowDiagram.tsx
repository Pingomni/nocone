import { useCallback } from 'react'
import { EChart } from '../charts/LazyEChart'
import type { FlowTalker } from '../lib/types'
import type { token } from '../theme'

const MAX_FLOWS = 12

// Who talks to whom, heaviest first. The same address can send and receive, so each side has its
// own node, which also keeps the diagram free of loops that a Sankey can't draw.
export function FlowDiagram({ flows, size }: { flows: FlowTalker[]; size: (bytes: number) => string }) {
  const shown = flows.filter(f => f.src !== 'other').slice(0, MAX_FLOWS)
  const key = shown.map(f => `${f.src}>${f.dst}:${f.protocol}:${f.dst_port}:${f.bytes}`).join()
  const option = useCallback((t: typeof token) => {
    const links = new Map<string, { source: string; target: string; value: number }>()
    for (const f of shown) {
      const id = `${f.src}>${f.dst}`
      const link = links.get(id) ?? { source: `from ${f.src}`, target: `to ${f.dst}`, value: 0 }
      link.value += f.bytes
      links.set(id, link)
    }
    const names = new Set([...links.values()].flatMap(l => [l.source, l.target]))
    return {
      tooltip: {
        trigger: 'item',
        formatter: (item: { value: number; name: string }) => `${item.name.replace(/[&<>"']/g, c => `&#${c.charCodeAt(0)};`)}<br>${size(item.value)}`,
      },
      series: [{
        type: 'sankey',
        left: 0,
        right: 130,
        top: 4,
        bottom: 4,
        nodeWidth: 10,
        nodeGap: 8,
        layoutIterations: 32,
        data: [...names].map(name => ({ name, itemStyle: { color: t(name.startsWith('from ') ? '--series-1' : '--series-2'), borderWidth: 0 } })),
        links: [...links.values()],
        lineStyle: { color: 'source', opacity: 0.25, curveness: 0.5 },
        emphasis: { focus: 'adjacency' },
        label: { color: t('--ink'), fontSize: 11, formatter: (item: { name: string }) => item.name.replace(/^(from|to) /, '') },
      }],
    }
  }, [key]) // eslint-disable-line
  if (shown.length < 2) return null
  const height = Math.max(180, shown.length * 26)
  return (
    <div style={{ marginBottom: 12 }}>
      <p className="dim" style={{ margin: '0 0 6px', fontSize: 12 }}>Senders on the left, receivers on the right. The table below has the same numbers.</p>
      <EChart option={option} height={height} label={`The ${shown.length} largest flows between addresses. The table below has the same numbers.`} />
    </div>
  )
}
