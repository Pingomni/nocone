import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Card } from './ui'
import { api } from '../lib/api'

// Configurations hold passwords, and each view is recorded, so one is only fetched when asked for.
export function ConfigBackup({ deviceId }: { deviceId: string }) {
  const integrations = useQuery({ queryKey: ['integrations'], queryFn: () => api.get<{ config_backup: boolean }>('/integrations'), staleTime: 300_000 })
  const [shown, setShown] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  if (!integrations.data?.config_backup) return null

  async function load() {
    setLoading(true)
    setError('')
    try {
      const res = await fetch(`/api/v1/devices/${deviceId}/config`, { credentials: 'same-origin' })
      if (!res.ok) throw new Error(res.status === 404 ? 'The backup server has no configuration for this device.' : "The configuration couldn't be read.")
      setShown(await res.text())
    } catch (e) {
      setError(e instanceof Error ? e.message : "The configuration couldn't be read.")
    } finally {
      setLoading(false)
    }
  }

  return (
    <Card className="s12" title="Configuration backup" note="Held by Oxidized. It can contain passwords, and each view is recorded in the audit log." action={
      shown === null
        ? <button className="btn" disabled={loading} onClick={load}>{loading ? 'Loading…' : 'Show configuration'}</button>
        : <button className="btn" onClick={() => setShown(null)}>Hide</button>
    }>
      {error && <div className="notice" role="alert">{error}</div>}
      {shown !== null && <pre className="config-text">{shown}</pre>}
    </Card>
  )
}
