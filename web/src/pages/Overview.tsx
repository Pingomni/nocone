import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { LayoutGrid, Plus, RotateCcw } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { RefreshBar } from '../components/Live'
import { Confirm, usePageTitle } from '../components/ui'
import { OVERVIEW_LAYOUT, WIDGETS, type Placed } from '../dashboard/catalog'
import { AckContext, RefreshContext } from '../dashboard/live'
import { AddWidget, firstFreeSpot, ModuleGrid, WidgetSettings } from '../dashboard/ModuleGrid'
import { attentionCount } from '../dashboard/overviewModules'
import { api } from '../lib/api'
import type { Alert, Overview as Data, Problem } from '../lib/types'

const LAYOUT_KEY = ['overview-layout']
const ROW = 42 // A grid row and the gap below it.

// The standard arrangement fits its lists to what they hold, so nothing is cut off. Someone who
// arranges their own page chooses the sizes themselves.
function standardLayout(attention: number, devices: number): Placed[] {
  const rows = (items: number, each: number, extra: number) => Math.max(4, Math.ceil((items * each + extra + 12) / ROW))
  const attentionH = rows(Math.min(attention, 6), 56, attention > 6 ? 110 : 66)
  const liveH = rows(devices, 56, 92)
  const heights: Record<string, number> = { attention: attentionH, live: liveH }
  const shift = (y: number) => y + (y > 5 ? attentionH - 9 : 0) + (y > 23 ? liveH - 9 : 0)
  return OVERVIEW_LAYOUT.map(p => ({ ...p, y: shift(p.y), h: heights[p.id] ?? p.h }))
}

export function Overview({ canWrite, canAck }: { canWrite: boolean; canAck: boolean }) {
  usePageTitle('Overview')
  const queryClient = useQueryClient()
  const [range, setRange] = useState<Range>('1h')
  const [editing, setEditing] = useState(false)
  const [adding, setAdding] = useState(false)
  const [resetting, setResetting] = useState(false)
  const [settingsFor, setSettingsFor] = useState<string | null>(null)
  const overview = useQuery({ queryKey: ['overview'], queryFn: () => api.get<Data>('/overview'), refetchInterval: 15_000 })
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000 })
  const problems = useQuery({ queryKey: ['problems', 'overview'], queryFn: () => api.get<Problem[]>('/problems'), refetchInterval: 15_000 })
  const saved = useQuery({ queryKey: LAYOUT_KEY, queryFn: () => api.get<{ layout: Placed[] | null }>('/overview/layout'), refetchOnWindowFocus: false, staleTime: 60_000 })

  const save = useMutation({ mutationFn: (layout: Placed[]) => api.put('/overview/layout', { layout }) })
  const saveMutate = save.mutate
  const timer = useRef<number | undefined>(undefined)
  const pending = useRef<Placed[] | null>(null)
  const flush = useCallback(() => {
    window.clearTimeout(timer.current)
    if (pending.current) saveMutate(pending.current)
    pending.current = null
  }, [saveMutate])
  useEffect(() => flush, [flush])
  function change(next: Placed[]) {
    queryClient.setQueryData(LAYOUT_KEY, { layout: next })
    pending.current = next
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(flush, 500)
  }
  const reset = useMutation({
    mutationFn: () => {
      window.clearTimeout(timer.current)
      pending.current = null
      return api.delete('/overview/layout')
    },
    onSuccess: () => { queryClient.setQueryData(LAYOUT_KEY, { layout: null }); setResetting(false) },
    onError: () => setResetting(false),
  })

  if (overview.isPending || saved.isPending) return <p role="status" className="loading">Loading…</p>
  if (overview.isError) return <div className="notice" role="alert">{overview.error.message}</div>
  const o = overview.data
  if (o.devices_total === 0) {
    return (
      <div className="card empty">
        <h2>No devices yet</h2>
        <p>Add a router or switch to start monitoring your network.</p>
        {canWrite && <Link className="btn primary" to="/devices/new">Add your first device</Link>}
      </div>
    )
  }
  const attention = attentionCount(problems.data ?? [], alerts.data ?? [])
  const placed = saved.data?.layout ?? standardLayout(attention, o.devices.length)
  const custom = saved.data?.layout != null
  // While arranging, every module stays visible so that it can be moved or removed.
  const hidden = !editing && attention === 0 ? ['attention'] : []
  function addModule(key: string) {
    const type = WIDGETS[key]
    const module: Placed = { id: crypto.randomUUID(), widget: key, ...firstFreeSpot(placed, type.w, type.h), w: type.w, h: type.h, config: {} }
    change([...placed, module])
    setAdding(false)
    if (type.fields?.length) setSettingsFor(module.id)
  }
  const settingsModule = placed.find(p => p.id === settingsFor)
  return (
    <>
      <div className="head">
        <h1>Network operations<span className="sub">Live data · refreshes every 15 seconds</span></h1>
        <div className="dash-controls">
          <RangeSelect value={range} onChange={setRange} />
          {editing
            ? <button type="button" className="btn primary" onClick={() => { flush(); setEditing(false) }}>Done</button>
            : <button type="button" className="btn" onClick={() => setEditing(true)}><LayoutGrid size={15} aria-hidden="true" /> Customize</button>}
        </div>
      </div>
      <RefreshBar at={overview.dataUpdatedAt} every={15_000} />
      {o.disk_low && <div className="notice" role="alert">The disk has {(o.disk_low.free_bytes / 2 ** 30).toFixed(1)} GB left. Graphs stop recording when it falls to {(o.disk_low.limit_bytes / 2 ** 30).toFixed(1)} GB, so free some space or grow the disk.</div>}
      {save.isError && <div className="notice" role="alert">Your changes couldn't be saved: {save.error.message}</div>}
      {reset.isError && <div className="notice" role="alert">{reset.error.message}</div>}
      {saved.isError && <div className="notice" role="alert">Your own arrangement couldn't be loaded, so this is the standard one: {saved.error.message}</div>}
      {editing && (
        <div className="dash-editbar panel">
          <span className="dim">This arrangement is yours alone. Drag a module by its title, or its corner to resize.</span>
          <span className="dash-editbar-actions">
            <button type="button" className="btn small primary" onClick={() => setAdding(true)}><Plus size={14} aria-hidden="true" /> Add module</button>
            <button type="button" className="btn small" disabled={!custom} onClick={() => setResetting(true)}><RotateCcw size={14} aria-hidden="true" /> Reset to standard</button>
          </span>
        </div>
      )}
      <div className={`dash-screen live${editing ? ' editing' : ''}`}>
        <AckContext.Provider value={canAck}>
          <RefreshContext.Provider value={15_000}>
            {placed.length === 0
              ? <div className="card empty"><h2>This page is empty</h2><button type="button" className="btn primary" onClick={() => { setEditing(true); setAdding(true) }}>Add a module</button></div>
              : <ModuleGrid placed={placed} hidden={hidden} range={range} editing={editing} onChange={change} onSettings={setSettingsFor} />}
          </RefreshContext.Provider>
        </AckContext.Provider>
      </div>
      {adding && <AddWidget title="Add a module" onAdd={addModule} onClose={() => setAdding(false)} />}
      {settingsModule && WIDGETS[settingsModule.widget] && (
        <WidgetSettings
          key={settingsModule.id}
          type={WIDGETS[settingsModule.widget]}
          placed={settingsModule}
          onClose={() => setSettingsFor(null)}
          onSave={config => { change(placed.map(p => (p.id === settingsModule.id ? { ...p, config } : p))); setSettingsFor(null) }}
        />
      )}
      <Confirm open={resetting} title="Reset to the standard arrangement?" body="Your own arrangement of this page is removed. Other people's are not affected." confirm="Reset" busy={reset.isPending} onConfirm={() => reset.mutate()} onCancel={() => setResetting(false)} />
    </>
  )
}
