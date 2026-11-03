import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Card } from './ui'
import { api } from '../lib/api'
import { ago } from '../lib/format'

interface Version {
  id: string
  fetched_at: string
  lines: number
  added: number
  removed: number
}

async function readText(path: string): Promise<string> {
  const res = await fetch(`/api/v1${path}`, { credentials: 'same-origin' })
  if (res.ok) return res.text()
  const data = await res.json().catch(() => null)
  throw new Error(data?.error ?? (res.status === 404 ? 'The backup server has no configuration for this device.' : "The configuration couldn't be read."))
}

// Configurations hold passwords, and each view is recorded, so text is only fetched when asked for.
export function ConfigBackup({ deviceId, showWhenOff }: { deviceId: string; showWhenOff?: boolean }) {
  const queryClient = useQueryClient()
  const base = `/devices/${deviceId}/config`
  const integrations = useQuery({ queryKey: ['integrations'], queryFn: () => api.get<{ config_backup: boolean }>('/integrations'), staleTime: 300_000 })
  const versions = useQuery({ queryKey: ['config-versions', deviceId], enabled: !!integrations.data?.config_backup, queryFn: () => api.get<Version[]>(`${base}/versions`) })
  const [shown, setShown] = useState<{ label: string; text: string; diff: boolean } | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  if (!integrations.data?.config_backup) {
    if (!showWhenOff || !integrations.data) return null
    return <Card className="s12" title="Configuration backup"><p className="dim">Not set up. Connect an Oxidized server to the server's configuration, with NOCONE_OXIDIZED_URL, to keep each device's configuration and see what changed.</p></Card>
  }

  async function load(path: string, label: string, diff = false) {
    setLoading(true)
    setError('')
    try {
      setShown({ label, text: await readText(path), diff })
      queryClient.invalidateQueries({ queryKey: ['config-versions', deviceId] })
    } catch (e) {
      setError(e instanceof Error ? e.message : "The configuration couldn't be read.")
    } finally {
      setLoading(false)
    }
  }

  const list = versions.data ?? []
  return (
    <Card className="s12" title="Configuration backup" note="Held by Oxidized. It can contain passwords, and each view is recorded in the audit log." action={
      <button className="btn" disabled={loading} onClick={() => load(base, 'Latest from the backup server')}>{loading ? 'Loading…' : 'Show latest'}</button>
    }>
      {error && <div className="notice" role="alert">{error}</div>}
      {versions.isError && <div className="notice" role="alert">{versions.error.message}</div>}
      {shown && (
        <>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, marginBottom: 8 }}>
            <strong>{shown.label}</strong>
            <button className="btn small" onClick={() => setShown(null)}>Hide</button>
          </div>
          {shown.diff
            ? <pre className="config-text">{shown.text ? shown.text.split('\n').map((line, i) => <div key={i} className={line.startsWith('+') ? 'diff-add' : line.startsWith('-') ? 'diff-del' : line === '@@' ? 'diff-gap' : undefined}>{line === '@@' ? '⋯' : line || ' '}</div>) : 'No differences in the text.'}</pre>
            : <pre className="config-text">{shown.text}</pre>}
        </>
      )}
      {list.length === 0 && !versions.isPending && !versions.isError && <p className="dim">No versions kept yet. They're checked every hour.</p>}
      {list.length > 0 && (
        <div className="tbl" style={{ marginTop: shown ? 12 : 0 }}>
          <table>
            <thead><tr><th>Version</th><th className="num">Lines</th><th className="num">Added</th><th className="num">Removed</th><th /></tr></thead>
            <tbody>
              {list.map((v, i) => {
                const when = new Date(v.fetched_at).toLocaleString()
                return (
                  <tr key={v.id}>
                    <td className="nw" title={ago(v.fetched_at)}>{when}</td>
                    <td className="num">{v.lines}</td>
                    <td className="num">{i === list.length - 1 ? '–' : v.added}</td>
                    <td className="num">{i === list.length - 1 ? '–' : v.removed}</td>
                    <td className="table-actions"><div className="actions">
                      <button className="btn small" disabled={loading} onClick={() => load(`${base}/versions/${v.id}`, `Version from ${when}`)}>View</button>
                      {i < list.length - 1 && <button className="btn small" disabled={loading} onClick={() => load(`${base}/versions/${v.id}?view=diff`, `Changes in the version from ${when}`, true)}>Changes</button>}
                    </div></td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  )
}
