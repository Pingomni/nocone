import { useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import type { DeviceField } from '../lib/types'

const DETAILS: [string, string][] = [
  ['{{.Text}}', 'What happened'],
  ['{{.Device}}', 'Device'],
  ['{{.Host}}', 'Address'],
  ['{{.Location}}', 'Location'],
  ['{{join .Affected ", "}}', 'Customers or projects affected'],
  ['{{upper .Severity}}', 'Severity'],
  ['{{.Rule}}', 'Rule'],
  ['{{.Event}}', 'firing, escalated or resolved'],
  ['{{since .StartedAt}}', 'How long ago it started'],
  ['{{time .StartedAt "Europe/Tirane"}}', 'When it started'],
]

/** A channel's message template, with the details it can use and a preview on a sample alert. */
export function TemplateEditor({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const ref = useRef<HTMLTextAreaElement>(null)
  const fields = useQuery({ queryKey: ['device-fields'], queryFn: () => api.get<DeviceField[]>('/device-fields') })
  const [preview, setPreview] = useState<{ text?: string; error?: string } | null>(null)
  useEffect(() => {
    if (!value.trim()) return
    let live = true
    const timer = setTimeout(() => {
      api.post<{ text?: string; error?: string }>('/channels/template-preview', { template: value })
        .then(p => { if (live) setPreview(p) })
        .catch(() => { if (live) setPreview(null) })
    }, 300)
    return () => { live = false; clearTimeout(timer) }
  }, [value])
  function insert(text: string) {
    const el = ref.current
    const start = el?.selectionStart ?? value.length
    const end = el?.selectionEnd ?? value.length
    onChange(value.slice(0, start) + text + value.slice(end))
    requestAnimationFrame(() => { el?.focus(); el?.setSelectionRange(start + text.length, start + text.length) })
  }
  const own = (fields.data ?? []).map(f => [/^[A-Za-z_][A-Za-z0-9_]*$/.test(f.name) ? `{{.Fields.${f.name}}}` : `{{index .Fields "${f.name}"}}`, f.name] as [string, string])
  return (
    <div className="template-editor">
      <label className="field">Message <span className="hint">Leave empty for the standard text. Click a detail to add it where the cursor is.</span>
        <textarea ref={ref} className="input mono" rows={3} maxLength={2000} spellCheck={false} value={value} onChange={e => onChange(e.target.value)} placeholder="[{{upper .Severity}}] {{.Device}}: {{.Text}}" />
      </label>
      <div className="template-chips" role="group" aria-label="Details to add">
        {[...DETAILS, ...own].map(([code, label]) => <button key={code} type="button" className="chip" title={code} onClick={() => insert(code)}>{label}</button>)}
      </div>
      {value.trim() && preview && (
        preview.error
          ? <p className="template-preview bad" role="alert">{preview.error}</p>
          : <div className="template-preview" role="status"><span className="dim">On a sample alert:</span><pre>{preview.text}</pre></div>
      )}
    </div>
  )
}
