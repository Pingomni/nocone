import { useMemo, useState, type ReactNode } from 'react'
import { count } from '../lib/format'
import type { Entity } from '../lib/types'

export interface Column {
  label: string
  /** The attributes to try, in order, because profiles for different vendors name them differently. */
  keys?: string[]
  render?: (e: Entity) => ReactNode
  mono?: boolean
  /** Plain text for searching and filtering, when the column isn't just its attribute. */
  text?: (e: Entity) => string
}

export function attr(e: Entity, keys: string[] = []): string {
  for (const key of keys) {
    const value = e.attrs?.[key]
    if (value) return value
  }
  return ''
}

export interface Filter {
  label: string
  value: (e: Entity) => string
}

const PAGE = 200

// Searches everything shown. A large table on a busy router is drawn a page at a time.
export function AttrTable({ items, columns, filters = [], empty, searchLabel }: { items: Entity[]; columns: Column[]; filters?: Filter[]; empty: string; searchLabel: string }) {
  const [query, setQuery] = useState('')
  const [chosen, setChosen] = useState<Record<string, string>>({})
  const [limit, setLimit] = useState(PAGE)
  const textOf = (e: Entity, c: Column) => c.text?.(e) ?? attr(e, c.keys)
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    return items.filter(e =>
      filters.every(f => !chosen[f.label] || f.value(e) === chosen[f.label]) &&
      (!q || columns.some(c => textOf(e, c).toLowerCase().includes(q))))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [items, query, chosen, columns, filters])
  if (items.length === 0) return <p className="dim">{empty}</p>
  // A column nothing has a value for only takes up room, as vendors fill in different things.
  const used = columns.filter(c => c.render || items.some(e => textOf(e, c)))
  return (
    <>
      <div className="filter-bar">
        {filters.map(f => {
          const options = [...new Set(items.map(f.value).filter(Boolean))].sort()
          return (
            <select key={f.label} className="input compact" aria-label={f.label} value={chosen[f.label] ?? ''} onChange={e => setChosen({ ...chosen, [f.label]: e.target.value })}>
              <option value="">{f.label}: all</option>
              {options.map(o => <option key={o} value={o}>{o}</option>)}
            </select>
          )
        })}
        <input className="input compact filter-search" type="search" aria-label={searchLabel} placeholder={searchLabel} value={query} onChange={e => setQuery(e.target.value)} />
        <span className="dim filter-count" role="status">{shown.length === items.length ? count(items.length) : `${count(shown.length)} of ${count(items.length)}`}</span>
      </div>
      {shown.length === 0 ? <p className="dim">Nothing matches that.</p> : (
        <div className="tbl">
          <table>
            <thead><tr>{used.map(c => <th key={c.label}>{c.label}</th>)}</tr></thead>
            <tbody>
              {shown.slice(0, limit).map(e => (
                <tr key={e.id}>{used.map(c => <td key={c.label} className={c.mono ? 'mono nw' : undefined}>{c.render ? c.render(e) : textOf(e, c) || '–'}</td>)}</tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {shown.length > limit && <button type="button" className="btn small" style={{ marginTop: 10 }} onClick={() => setLimit(limit + PAGE)}>Show more</button>}
    </>
  )
}
