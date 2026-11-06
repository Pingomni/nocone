import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Bookmark, X } from 'lucide-react'
import { useRef, useState, type FormEvent } from 'react'
import { api } from '../lib/api'
import type { Preferences } from '../lib/prefs'

/** Saved searches, sorts and columns for one table, kept with the person's preferences. */
export function TableViews({ table, state, onApply }: { table: string; state: Record<string, unknown>; onApply: (state: Record<string, unknown>) => void }) {
  const queryClient = useQueryClient()
  const prefs = useQuery({ queryKey: ['preferences'], queryFn: () => api.get<Preferences>('/account/preferences'), staleTime: Infinity })
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const box = useRef<HTMLDivElement>(null)
  const views = prefs.data?.views?.[table] ?? []
  const save = useMutation({
    mutationFn: (next: Preferences['views'][string]) => {
      const all = { ...(prefs.data?.views ?? {}), [table]: next }
      return api.put<Preferences>('/account/preferences', { ...prefs.data, views: all })
    },
    onSuccess: saved => { queryClient.setQueryData(['preferences'], saved); setName('') },
  })
  function add(event: FormEvent) {
    event.preventDefault()
    const n = name.trim()
    if (!n) return
    save.mutate([...views.filter(v => v.name.toLowerCase() !== n.toLowerCase()), { name: n, state }])
  }
  if (!prefs.data) return null
  return (
    <div className="data-chooser" ref={box}>
      <button type="button" className="btn small" aria-expanded={open} onClick={() => setOpen(!open)} onBlur={e => { if (!box.current?.contains(e.relatedTarget)) setOpen(false) }}><Bookmark size={13} aria-hidden="true" /> Views{views.length ? ` (${views.length})` : ''}</button>
      {open && (
        <div className="data-columns table-views" role="group" aria-label="Saved views">
          {views.length === 0 && <p className="dim">No saved views yet. Search, sort and choose columns, then save it here.</p>}
          {views.map(v => (
            <div key={v.name} className="table-view">
              <button type="button" className="table-view-name" onClick={() => { onApply(v.state); setOpen(false) }}>{v.name}</button>
              <button type="button" className="btn small" aria-label={`Delete view ${v.name}`} onClick={() => save.mutate(views.filter(x => x.name !== v.name))}><X size={12} aria-hidden="true" /></button>
            </div>
          ))}
          <form className="table-view-add" onSubmit={add}>
            <input className="input compact" aria-label="Name for this view" placeholder="Name this view" maxLength={60} value={name} onChange={e => setName(e.target.value)} />
            <button className="btn small primary" disabled={!name.trim() || save.isPending}>Save</button>
          </form>
          {save.isError && <p className="text-critical" role="alert">{save.error.message}</p>}
        </div>
      )}
    </div>
  )
}
