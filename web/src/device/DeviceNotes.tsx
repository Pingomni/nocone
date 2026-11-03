import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '../lib/api'

// Plain text only, shown as written, so that a note can't carry a link or a script.
export function DeviceNotes({ deviceId, canWrite }: { deviceId: string; canWrite: boolean }) {
  const queryClient = useQueryClient()
  const key = ['device-notes', deviceId]
  const notes = useQuery({ queryKey: key, queryFn: () => api.get<{ notes: string }>(`/devices/${deviceId}/notes`) })
  const [draft, setDraft] = useState<string | null>(null)
  const save = useMutation({
    mutationFn: (text: string) => api.put(`/devices/${deviceId}/notes`, { notes: text }),
    onSuccess: (_, text) => { queryClient.setQueryData(key, { notes: text }); setDraft(null) },
  })
  const text = notes.data?.notes ?? ''
  if (!canWrite && !text) return null
  return (
    <section className="panel">
      <h2 className="panel-title">Notes{canWrite && draft === null && <button type="button" className="btn small" onClick={() => { save.reset(); setDraft(text) }}>{text ? 'Edit' : 'Add'}</button>}</h2>
      {save.isError && <div className="notice" role="alert">{save.error.message}</div>}
      {draft !== null ? (
        <form onSubmit={e => { e.preventDefault(); save.mutate(draft) }}>
          <textarea className="input notes-input" aria-label="Notes" rows={6} maxLength={20000} value={draft} onChange={e => setDraft(e.target.value)} />
          <div style={{ display: 'flex', gap: 8, marginTop: 8 }}>
            <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
            <button className="btn" type="button" onClick={() => setDraft(null)}>Cancel</button>
          </div>
        </form>
      ) : text ? <p className="notes-text">{text}</p> : <p className="dim">Nothing written yet. Rack position, contacts or circuit details are useful here.</p>}
    </section>
  )
}
