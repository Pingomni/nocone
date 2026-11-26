import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, LoaderCircle } from 'lucide-react'
import { Link } from 'react-router-dom'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'
import { ago, count } from '../lib/format'

export interface Capture { status: 'running' | 'done' | 'failed'; error?: string; note?: string; values: number; requested_by: string; started_at: string; finished_at: string | null }
interface UnsupportedDevice { id: string; name: string; host: string; sys_object_id: string; description: string; readings: number; remote: boolean; capture: Capture | null }

const download = (id: string) => `/api/v1/devices/${id}/capture/download`

function CaptureState({ capture }: { capture: Capture | null }) {
  if (!capture) return <span className="dim">Not recorded</span>
  if (capture.status === 'running') return <span className="capture-running"><LoaderCircle size={14} className="spin" aria-hidden="true" /> Recording… this can take a few minutes</span>
  if (capture.status === 'failed') return <span className="capture-failed">{capture.error || 'The recording failed.'}</span>
  return <span title={capture.note}>Recorded {ago(capture.finished_at)}, {count(capture.values)} values{capture.note ? ', some parts left out' : ''}</span>
}

/** A tenant's devices that no profile recognises, each with a way to record it for support. */
export function UnsupportedDevices({ canWrite }: { canWrite: boolean }) {
  const queryClient = useQueryClient()
  const list = useQuery({
    queryKey: ['unsupported-devices'],
    queryFn: () => api.get<UnsupportedDevice[]>('/devices/unsupported'),
    // A recording finishes by itself, so the list is asked again while one runs.
    refetchInterval: query => (query.state.data?.some(d => d.capture?.status === 'running') ? 3000 : false),
  })
  const record = useMutation({ mutationFn: (id: string) => api.post(`/devices/${id}/capture/run`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['unsupported-devices'] }) })
  if (!list.data?.length) return null
  return (
    <section className="card unsupported">
      <div className="card-head"><h2>Your devices without full support</h2></div>
      <p className="dim">{brandName()} doesn't recognise {list.data.length === 1 ? 'this model' : 'these models'} yet, so only standard data is collected: ports, traffic and uptime, without the vendor's own sensors. A recording of what the device answers over SNMP is what's needed to add support. Names, addresses, contacts, serial numbers and interface descriptions are replaced in it, and it is yours to read before you send it.</p>
      {record.isError && <div className="flash" role="alert">{record.error.message}</div>}
      <div className="tbl">
        <table>
          <thead><tr><th>Device</th><th>What it says it is</th><th>Recording</th><th /></tr></thead>
          <tbody>
            {list.data.map(d => (
              <tr key={d.id}>
                <td className="nw"><Link to={`/devices/${d.id}`}><strong>{d.name}</strong></Link><div className="dim mono">{d.sys_object_id}</div></td>
                <td className="dim unsupported-descr">{d.description || '–'}</td>
                <td><CaptureState capture={d.capture} /></td>
                <td className="nw unsupported-actions">
                  {d.remote
                    ? <span className="dim">Polled by a remote collector: run <span className="mono">nocone capture</span> there</span>
                    : canWrite && (
                      <>
                        {d.capture?.status === 'done' && <a className="btn small primary" href={download(d.id)} download><Download size={13} aria-hidden="true" /> Download</a>}
                        {d.capture?.status !== 'running' && <button type="button" className="btn small" disabled={record.isPending} onClick={() => record.mutate(d.id)}>{d.capture ? 'Record again' : 'Record'}</button>}
                      </>
                    )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
