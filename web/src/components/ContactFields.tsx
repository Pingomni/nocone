// The settings of each kind of contact, as fields with names rather than a block of JSON.

interface Field {
  key: string
  label: string
  hint?: string
  kind?: 'text' | 'secret' | 'url' | 'email' | 'number' | 'check'
  optional?: boolean
  placeholder?: string
  /** Fields with the same row sit side by side. */
  row?: number
  initial?: string
}

const WEB_ADDRESS: Field = { key: 'url', label: 'Web address', kind: 'url', placeholder: 'https://' }

export const CONTACT_FIELDS: Record<string, Field[]> = {
  push: [],
  email: [
    { key: 'smtp_host', label: 'Mail server', placeholder: 'smtp.example.com', row: 1 },
    { key: 'smtp_port', label: 'Port', kind: 'number', initial: '587', row: 1 },
    { key: 'username', label: 'Mail username', optional: true, row: 2 },
    { key: 'password', label: 'Mail password', kind: 'secret', optional: true, row: 2 },
    { key: 'from', label: 'From', kind: 'email', row: 3 },
    { key: 'to', label: 'To', hint: 'Separate several with commas.', row: 3 },
  ],
  webhook: [WEB_ADDRESS, { key: 'secret', label: 'Signing secret', kind: 'secret', optional: true, hint: 'Signs each request in the X-NOCOne-Signature header, so the receiver can tell it is genuine.' }],
  slack: [{ ...WEB_ADDRESS, label: 'Webhook address', hint: 'The incoming webhook address Slack or Teams gave you.' }],
  ntfy: [{ ...WEB_ADDRESS, label: 'Topic address', placeholder: 'https://ntfy.sh/your-topic' }],
  telegram: [
    { key: 'bot_token', label: 'Bot token', kind: 'secret', hint: 'From @BotFather.', row: 1 },
    { key: 'chat_id', label: 'Chat ID', hint: 'The person, group or channel the bot writes to.', row: 1 },
  ],
  pagerduty: [{ key: 'routing_key', label: 'Routing key', kind: 'secret', hint: 'The integration key of an Events API v2 integration.' }],
  servicenow: [
    { ...WEB_ADDRESS, label: 'Instance address', placeholder: 'https://example.service-now.com' },
    { key: 'username', label: 'Username', row: 1 },
    { key: 'password', label: 'Password', kind: 'secret', row: 1 },
  ],
  jira: [
    { ...WEB_ADDRESS, label: 'Jira address', placeholder: 'https://example.atlassian.net' },
    { key: 'username', label: 'Username or email', row: 1 },
    { key: 'password', label: 'API token', kind: 'secret', row: 1 },
    { key: 'project', label: 'Project key', placeholder: 'NOC', row: 2 },
    { key: 'issue_type', label: 'Issue type', optional: true, placeholder: 'Task', row: 2 },
  ],
  splunk: [
    { ...WEB_ADDRESS, label: 'Collector address', hint: "The HTTP Event Collector's address." },
    { key: 'token', label: 'Collector token', kind: 'secret' },
  ],
  kafka: [
    { key: 'brokers', label: 'Brokers', placeholder: 'kafka-1:9092, kafka-2:9092', hint: 'Host and port of each, separated by commas.', row: 1 },
    { key: 'topic', label: 'Topic', row: 1 },
    { key: 'username', label: 'Username', optional: true, row: 2 },
    { key: 'password', label: 'Password', kind: 'secret', optional: true, row: 2 },
    { key: 'use_tls', label: 'Connect with TLS', kind: 'check', hint: 'Needed when a username and password are used.' },
  ],
}

export type ContactValues = Record<string, string | boolean>

export function emptyContact(kind: string): ContactValues {
  return Object.fromEntries((CONTACT_FIELDS[kind] ?? []).map(f => [f.key, f.kind === 'check' ? false : f.initial ?? '']))
}

/** The settings as the server takes them: numbers as numbers, and nothing left empty. */
export function contactConfig(kind: string, values: ContactValues): Record<string, string | number | boolean> {
  const out: Record<string, string | number | boolean> = {}
  for (const f of CONTACT_FIELDS[kind] ?? []) {
    const v = values[f.key]
    if (f.kind === 'check') {
      if (v) out[f.key] = true
    } else if (typeof v === 'string' && v.trim() !== '') {
      out[f.key] = f.kind === 'number' ? Number(v) : v.trim()
    }
  }
  return out
}

function One({ field, value, onChange }: { field: Field; value: string | boolean; onChange: (v: string | boolean) => void }) {
  if (field.kind === 'check') {
    return <label className="check"><input type="checkbox" checked={Boolean(value)} onChange={e => onChange(e.target.checked)} /> {field.label}{field.hint && <span className="hint"> {field.hint}</span>}</label>
  }
  const type = field.kind === 'secret' ? 'password' : field.kind === 'number' ? 'number' : field.kind === 'url' ? 'url' : field.kind === 'email' ? 'email' : 'text'
  return (
    <label className="field">{field.label}{field.optional && <span className="hint"> Optional.</span>}{field.hint && <span className="hint"> {field.hint}</span>}
      <input className="input" type={type} required={!field.optional} spellCheck={false} placeholder={field.placeholder}
        autoComplete={field.kind === 'secret' ? 'new-password' : 'off'} min={field.kind === 'number' ? 1 : undefined} max={field.kind === 'number' ? 65535 : undefined}
        value={String(value ?? '')} onChange={e => onChange(e.target.value)} />
    </label>
  )
}

export function ContactFields({ kind, values, onChange }: { kind: string; values: ContactValues; onChange: (next: ContactValues) => void }) {
  const fields = CONTACT_FIELDS[kind] ?? []
  // Fields that share a row number are laid out together, in the order they are listed.
  const groups: Field[][] = []
  for (const f of fields) {
    const last = groups[groups.length - 1]
    if (f.row && last?.[0]?.row === f.row) last.push(f)
    else groups.push([f])
  }
  const set = (key: string, v: string | boolean) => onChange({ ...values, [key]: v })
  return (
    <>
      {groups.map(group => group.length === 1
        ? <One key={group[0].key} field={group[0]} value={values[group[0].key] ?? ''} onChange={v => set(group[0].key, v)} />
        : <div className="row even" key={group[0].key}>{group.map(f => <One key={f.key} field={f} value={values[f.key] ?? ''} onChange={v => set(f.key, v)} />)}</div>)}
    </>
  )
}
