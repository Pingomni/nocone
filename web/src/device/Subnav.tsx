import type { LucideIcon } from 'lucide-react'
import { useSearchParams } from 'react-router-dom'

export interface SubnavItem {
  key: string
  label: string
  icon?: LucideIcon
}

// The current section is kept in the address, so that a link or reload lands back on it.
export function useSubsection(items: SubnavItem[]) {
  const [params, setParams] = useSearchParams()
  const chosen = params.get('sub')
  const active = items.some(i => i.key === chosen) ? (chosen as string) : items[0]?.key
  const open = (key: string) => {
    const next = new URLSearchParams(params)
    next.set('sub', key)
    setParams(next, { replace: true })
  }
  return [active, open] as const
}

export function Subnav({ label, items, active, onOpen, extra }: { label: string; items: SubnavItem[]; active: string; onOpen: (key: string) => void; extra?: React.ReactNode }) {
  return (
    <div className="device-subnav">
      <nav aria-label={label}>
        {items.map(item => <button type="button" key={item.key} aria-current={item.key === active ? 'page' : undefined} onClick={() => onOpen(item.key)}>{item.icon && <item.icon size={14} aria-hidden="true" />}{item.label}</button>)}
      </nav>
      {extra}
    </div>
  )
}
