import { useQuery } from '@tanstack/react-query'
import { Search } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api } from '../lib/api'
import type { SearchResult } from '../lib/types'

export interface PaletteEntry { label: string; to: string; group: string; keywords?: string }

const typeLabel = (type: string) => {
  const names: Record<string, string> = { device: 'Devices', port: 'Ports', subnet: 'Subnets', client: 'Clients', vlan: 'VLANs', 'address plan': 'IP addresses', 'ip address': 'Addresses on devices', arp: 'Seen in ARP tables' }
  return names[type] ?? type.charAt(0).toUpperCase() + type.slice(1)
}

// Jump to any page, device, port, IP or client from anywhere.
export function CommandPalette({ pages }: { pages: PaletteEntry[] }) {
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [wanted, setWanted] = useState('')
  const [active, setActive] = useState(0)
  const box = useRef<HTMLDialogElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const navigate = useNavigate()
  useEffect(() => {
    const keys = (event: KeyboardEvent) => {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        setOpen(true)
      }
    }
    const asked = () => setOpen(true)
    window.addEventListener('keydown', keys)
    window.addEventListener('nocone:palette', asked)
    return () => {
      window.removeEventListener('keydown', keys)
      window.removeEventListener('nocone:palette', asked)
    }
  }, [])
  useEffect(() => {
    const dialog = box.current
    if (!dialog) return
    if (open && !dialog.open) {
      dialog.showModal()
      input.current?.focus()
    }
    if (!open && dialog.open) dialog.close()
  }, [open])
  useEffect(() => {
    const timer = setTimeout(() => setWanted(text.trim()), 180)
    return () => clearTimeout(timer)
  }, [text])
  const found = useQuery({
    queryKey: ['palette', wanted],
    queryFn: () => api.get<SearchResult[]>(`/search?q=${encodeURIComponent(wanted)}`),
    enabled: open && wanted.length >= 2,
    staleTime: 10_000,
  })
  const needle = text.trim().toLowerCase()
  const matching = needle
    ? pages.filter(p => `${p.label} ${p.group} ${p.keywords ?? ''}`.toLowerCase().includes(needle)).slice(0, 6)
    : pages.slice(0, 8)
  const groups = new Map<string, { label: string; detail: string; to: string }[]>()
  if (wanted.length >= 2 && wanted === text.trim()) {
    for (const r of found.data ?? []) {
      const name = typeLabel(r.type)
      const list = groups.get(name) ?? []
      if (list.length < 5) list.push({ label: r.title, detail: r.detail, to: r.link || `/devices/${r.device_id}` })
      groups.set(name, list)
    }
  }
  const looksLikeHost = /^(\d{1,3}(\.\d{1,3}){3}|[0-9a-f:]*:[0-9a-f:]+|[0-9a-f]{2}([-:.]?[0-9a-f]{2}){5}|[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4})$/i.test(text.trim())
  const sections = [...(looksLikeHost ? [{ name: 'Find a host', rows: [{ label: `Where is ${text.trim()} plugged in?`, detail: 'Switch port', to: `/locate?q=${encodeURIComponent(text.trim())}` }] }] : []), ...(matching.length ? [{ name: 'Pages', rows: matching.map(p => ({ label: p.label, detail: p.group, to: p.to })) }] : []), ...[...groups].map(([name, rows]) => ({ name, rows }))]
  const flat = sections.flatMap(s => s.rows)
  const close = () => { setOpen(false); setText(''); setWanted(''); setActive(0) }
  const go = (to: string) => { close(); navigate(to) }
  const onKey = (event: React.KeyboardEvent) => {
    if (event.key === 'ArrowDown') { event.preventDefault(); setActive(i => Math.min(i + 1, flat.length - 1)) }
    if (event.key === 'ArrowUp') { event.preventDefault(); setActive(i => Math.max(i - 1, 0)) }
    if (event.key === 'Enter') {
      event.preventDefault()
      const row = flat[active]
      if (row) go(row.to)
      else if (text.trim()) go(`/search?q=${encodeURIComponent(text.trim())}`)
    }
  }
  let index = -1
  return (
    <dialog ref={box} className="palette" aria-label="Jump to" onClose={close} onClick={e => { if (e.target === box.current) close() }}>
      <div className="palette-search">
        <Search size={17} aria-hidden="true" />
        <input ref={input} type="text" role="combobox" aria-expanded="true" aria-controls="palette-list" aria-activedescendant={flat.length ? `palette-${active}` : undefined} aria-label="Jump to a page, device, port, IP or client" placeholder="Jump to a page, device, port, IP or client" autoComplete="off" spellCheck={false} value={text} onChange={e => { setText(e.target.value); setActive(0) }} onKeyDown={onKey} />
        <kbd>Esc</kbd>
      </div>
      <div id="palette-list" className="palette-list" role="listbox" aria-label="Results">
        {sections.map(section => (
          <div key={section.name} role="group" aria-label={section.name}>
            <div className="palette-group">{section.name}</div>
            {section.rows.map(row => {
              index++
              const mine = index
              return (
                <button type="button" key={`${section.name}-${row.to}-${mine}`} id={`palette-${mine}`} role="option" aria-selected={active === mine} className={active === mine ? 'on' : undefined} onMouseEnter={() => setActive(mine)} onClick={() => go(row.to)}>
                  <span className="palette-label">{row.label}</span>
                  {row.detail && <span className="palette-detail">{row.detail}</span>}
                </button>
              )
            })}
          </div>
        ))}
        {flat.length === 0 && <p className="dim palette-empty">{found.isFetching ? 'Searching…' : 'Nothing matches.'}</p>}
      </div>
    </dialog>
  )
}
