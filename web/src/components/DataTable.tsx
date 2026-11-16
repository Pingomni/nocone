import { ChevronDown, ChevronUp, Columns3, Download, Search } from 'lucide-react'
import { Fragment, useMemo, useRef, useState, type ReactNode } from 'react'
import { count } from '../lib/format'
import { TableViews } from './TableViews'

export interface Column<T> {
  key: string
  label: string
  /** What it sorts, searches and exports by. Without one, the column does none of these. */
  value?: (row: T) => string | number | null | undefined
  /** Sorts by this instead, when the order isn't the order of what's shown. */
  sortBy?: (row: T) => string | number | null | undefined
  render?: (row: T) => ReactNode
  num?: boolean
  nowrap?: boolean
  /** Starts hidden, for details most people don't need every day. */
  hidden?: boolean
  /** Always shown, such as the name that identifies a row. */
  fixed?: boolean
  className?: string
}

interface Saved { sort?: string; desc?: boolean; size?: number; hide?: string[]; show?: string[]; query?: string }

const SIZES = [25, 50, 100, 250, 500]

const load = (id: string): Saved => {
  try {
    return JSON.parse(localStorage.getItem(`nocone-table-${id}`) ?? '{}') as Saved
  } catch {
    return {}
  }
}

const save = (id: string, saved: Saved) => {
  try {
    localStorage.setItem(`nocone-table-${id}`, JSON.stringify(saved))
  } catch {
    // It just won't be remembered.
  }
}

// Stops a spreadsheet running a cell as a formula.
const safeCell = (value: string) => (/^[=+\-@\t\r]/.test(value) ? `'${value}` : value)

function compare(a: string | number | null | undefined, b: string | number | null | undefined) {
  if (a == null || a === '') return b == null || b === '' ? 0 : 1
  if (b == null || b === '') return -1
  if (typeof a === 'number' && typeof b === 'number') return a - b
  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: 'base' })
}

// The one table: sort, search, choose columns, page and export, remembering how you left it.
export function DataTable<T>({ id, rows, columns, rowKey, rowClass, expanded, empty = 'Nothing to show.', actions, defaultSort, defaultDesc, exportName, defaultSize = 50 }: {
  id: string
  rows: T[]
  columns: Column<T>[]
  rowKey: (row: T) => string
  rowClass?: (row: T) => string | undefined
  /** Something to show beneath a row, such as its details. */
  expanded?: (row: T) => ReactNode
  empty?: string
  actions?: ReactNode
  defaultSort?: string
  defaultDesc?: boolean
  exportName?: string
  /** Rows on a page until someone chooses. A list people scan by eye shouldn't hide most of itself. */
  defaultSize?: number
}) {
  const [saved, setSaved] = useState<Saved>(() => load(id))
  const [page, setPage] = useState(0)
  const [choosing, setChoosing] = useState(false)
  const chooser = useRef<HTMLDivElement>(null)
  const update = (next: Saved) => {
    const merged = { ...saved, ...next }
    setSaved(merged)
    save(id, merged)
  }
  const isHidden = (c: Column<T>) => !c.fixed && (saved.hide?.includes(c.key) || (c.hidden && !saved.show?.includes(c.key)))
  const shownColumns = columns.filter(c => !isHidden(c))
  const sortKey = saved.sort ?? defaultSort
  const desc = saved.sort ? Boolean(saved.desc) : Boolean(defaultDesc)
  const query = (saved.query ?? '').trim().toLowerCase()
  const matching = useMemo(() => {
    const searched = query ? rows.filter(row => columns.some(c => c.value && String(c.value(row) ?? '').toLowerCase().includes(query))) : rows
    const column = columns.find(c => c.key === sortKey)
    if (!column?.value) return searched
    const read = column.sortBy ?? column.value
    return [...searched].sort((a, b) => {
      const av = read(a)
      const bv = read(b)
      // Empty values stay last, whichever way it's sorted.
      if (av == null || av === '' || bv == null || bv === '') return compare(av, bv)
      return desc ? compare(bv, av) : compare(av, bv)
    })
  }, [rows, columns, query, sortKey, desc])
  const size = saved.size ?? defaultSize
  const pages = Math.max(1, Math.ceil(matching.length / size))
  const at = Math.min(page, pages - 1)
  const visible = matching.slice(at * size, at * size + size)
  const toggleSort = (key: string) => {
    if (sortKey !== key) update({ sort: key, desc: false })
    else update({ sort: key, desc: !desc })
    setPage(0)
  }
  const toggleColumn = (c: Column<T>) => {
    if (isHidden(c)) update({ hide: (saved.hide ?? []).filter(k => k !== c.key), show: [...(saved.show ?? []), c.key] })
    else update({ hide: [...(saved.hide ?? []), c.key], show: (saved.show ?? []).filter(k => k !== c.key) })
  }
  const exportCsv = () => {
    const exportable = shownColumns.filter(c => c.value)
    const lines = [exportable.map(c => c.label), ...matching.map(row => exportable.map(c => safeCell(String(c.value?.(row) ?? ''))))]
    const url = URL.createObjectURL(new Blob([lines.map(line => line.map(cell => `"${cell.replaceAll('"', '""')}"`).join(',')).join('\n')], { type: 'text/csv' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `nocone-${exportName ?? id}.csv`
    link.click()
    URL.revokeObjectURL(url)
  }
  return (
    <div className="data-table">
      <div className="data-tools">
        <label className="data-search"><Search size={15} aria-hidden="true" /><span className="sr-label">Search this table</span><input className="input" type="search" placeholder="Search…" value={saved.query ?? ''} onChange={e => { update({ query: e.target.value }); setPage(0) }} /></label>
        <span className="dim data-count">{query ? `${count(matching.length)} of ${count(rows.length)}` : count(rows.length)}</span>
        <span className="data-spacer" />
        {actions}
        <TableViews table={id} state={saved as Record<string, unknown>} onApply={state => { const next = state as Saved; setSaved(next); save(id, next); setPage(0) }} />
        <div className="data-chooser" ref={chooser}>
          <button type="button" className="btn small" aria-expanded={choosing} onClick={() => setChoosing(!choosing)} onBlur={e => { if (!chooser.current?.contains(e.relatedTarget)) setChoosing(false) }}><Columns3 size={13} aria-hidden="true" /> Columns</button>
          {choosing && (
            <div className="data-columns" role="group" aria-label="Choose columns">
              {columns.filter(c => !c.fixed && c.label).map(c => <label key={c.key} className="ipam-check"><input type="checkbox" checked={!isHidden(c)} onChange={() => toggleColumn(c)} /> {c.label}</label>)}
            </div>
          )}
        </div>
        <button type="button" className="btn small" onClick={exportCsv}><Download size={13} aria-hidden="true" /> CSV</button>
      </div>
      {matching.length === 0 ? <p className="dim data-empty">{query ? 'Nothing matches that search.' : empty}</p> : (
        <div className="tbl as-list"><table>
          <thead><tr>{shownColumns.map(c => {
            const sorted = sortKey === c.key
            return (
              <th key={c.key} className={`${c.num ? 'num ' : ''}${c.className ?? ''}`} aria-sort={sorted ? (desc ? 'descending' : 'ascending') : undefined}>
                {c.value ? <button type="button" className="data-sort" onClick={() => toggleSort(c.key)}>{c.label}{sorted && (desc ? <ChevronDown size={13} aria-hidden="true" /> : <ChevronUp size={13} aria-hidden="true" />)}</button> : c.label}
              </th>
            )
          })}</tr></thead>
          <tbody>
            {visible.map(row => {
              const extra = expanded?.(row)
              return (
                <Fragment key={rowKey(row)}>
                  <tr className={rowClass?.(row)}>
                    {shownColumns.map(c => <td key={c.key} data-label={c.label || undefined} className={`${c.num ? 'num ' : ''}${c.nowrap ? 'nw ' : ''}${c.className ?? ''}`}>{c.render ? c.render(row) : (c.value?.(row) ?? <span className="dim">–</span>)}</td>)}
                  </tr>
                  {extra && <tr className="ipam-lookup-row"><td colSpan={shownColumns.length}>{extra}</td></tr>}
                </Fragment>
              )
            })}
          </tbody>
        </table></div>
      )}
      {matching.length > 25 && (
        <div className="data-pages">
          <label>Rows <select className="input" value={size} onChange={e => { update({ size: Number(e.target.value) }); setPage(0) }}>{SIZES.map(s => <option key={s} value={s}>{s}</option>)}</select></label>
          <span className="data-spacer" />
          <span className="dim">Page {at + 1} of {pages}</span>
          <button type="button" className="btn small" disabled={at === 0} onClick={() => setPage(at - 1)}>Previous</button>
          <button type="button" className="btn small" disabled={at >= pages - 1} onClick={() => setPage(at + 1)}>Next</button>
        </div>
      )}
    </div>
  )
}
