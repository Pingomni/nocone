import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { Card, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'

interface Limit { key: string; label: string; unit: string; default: number; min: number; max: number }
interface Check { id: string; group: string; name: string; description: string; limits: Limit[] }
interface Settings { disabled: string[]; limits: Record<string, number> }
interface Answer { checks: Check[]; settings: Settings }

// Limits are edited as text, so a half-typed number doesn't jump about.
interface Draft { disabled: string[]; limits: Record<string, string> }

const toDraft = (s: Settings): Draft => ({ disabled: [...s.disabled], limits: Object.fromEntries(Object.entries(s.limits).map(([k, v]) => [k, String(v)])) })

function same(a: Draft, b: Draft): boolean {
  const keys = new Set([...Object.keys(a.limits), ...Object.keys(b.limits)])
  return a.disabled.length === b.disabled.length && a.disabled.every(id => b.disabled.includes(id)) && [...keys].every(k => (a.limits[k] ?? '') === (b.limits[k] ?? ''))
}

export function CheckSettings() {
  usePageTitle('Automatic checks')
  const queryClient = useQueryClient()
  const answer = useQuery({ queryKey: ['problem-settings'], queryFn: () => api.get<Answer>('/problems/settings') })
  const [edited, setEdited] = useState<Draft | null>(null)
  const saved = answer.data ? toDraft(answer.data.settings) : null
  const draft = edited ?? saved
  const dirty = !!draft && !!saved && !same(draft, saved)
  const save = useMutation({
    mutationFn: (d: Draft) => {
      const limits: Record<string, number> = {}
      for (const [k, v] of Object.entries(d.limits)) if (v.trim() !== '') limits[k] = Number(v)
      return api.put<Settings>('/problems/settings', { disabled: d.disabled, limits })
    },
    onSuccess: settings => {
      queryClient.setQueryData<Answer>(['problem-settings'], old => (old ? { ...old, settings } : old))
      queryClient.invalidateQueries({ queryKey: ['problems'] })
      setEdited(null)
    },
  })
  const change = (d: Draft) => { save.reset(); setEdited(d) }

  if (answer.isPending) return <p role="status" className="loading">Loading…</p>
  if (answer.isError || !draft) return <div className="flash" role="alert">Couldn't load the checks: {answer.error?.message}</div>
  const groups = [...new Set(answer.data.checks.map(c => c.group))]
  const off = draft.disabled.length
  const moved = Object.keys(draft.limits).length

  function submit(event: FormEvent) {
    event.preventDefault()
    if (draft) save.mutate(draft)
  }
  function toggle(id: string, on: boolean) {
    if (!draft) return
    change({ ...draft, disabled: on ? draft.disabled.filter(d => d !== id) : [...draft.disabled, id] })
  }
  function setLimit(l: Limit, text: string) {
    if (!draft) return
    const limits = { ...draft.limits }
    if (text === '' || Number(text) === l.default) delete limits[l.key]
    else limits[l.key] = text
    change({ ...draft, limits })
  }

  return (
    <>
      <div className="head"><h1>Automatic checks<span className="sub">What {brandName()} looks for on its own and opens as a <Link to="/problems">problem</Link>. Turn off what doesn't apply to your network, and move limits to suit it.</span></h1></div>
      <form className="form checks-form" onSubmit={submit}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <p className="checks-summary">
          {off === 0 && moved === 0 ? 'Every check is on, with its default limits.' : `${off === 0 ? 'Every check is on' : `${off} ${off === 1 ? 'check is' : 'checks are'} off`}, ${moved === 0 ? 'with default limits' : `${moved} ${moved === 1 ? 'limit' : 'limits'} changed`}.`}
          {(off > 0 || moved > 0) && <> <button type="button" className="btn small" onClick={() => change({ disabled: [], limits: {} })}>Reset all to defaults</button></>}
        </p>
        {groups.map(group => (
          <Card key={group} title={group}>
            <ul className="check-list">
              {answer.data.checks.filter(c => c.group === group).map(c => {
                const on = !draft.disabled.includes(c.id)
                return (
                  <li key={c.id} className={on ? 'check-row' : 'check-row off'}>
                    <label className="check-switch">
                      <input type="checkbox" role="switch" checked={on} onChange={e => toggle(c.id, e.target.checked)} />
                      <span className="check-name">{c.name}</span>
                      <span className="check-desc">{c.description}</span>
                    </label>
                    {c.limits.length > 0 && (
                      <div className="check-limits">
                        {c.limits.map(l => {
                          const value = draft.limits[l.key] ?? String(l.default)
                          const changed = l.key in draft.limits
                          return (
                            <label key={l.key} className={changed ? 'check-limit changed' : 'check-limit'}>
                              <span>{l.label}</span>
                              <span className="check-input">
                                <input className="input" type="number" required disabled={!on} min={l.min} max={l.max} step="any" value={value} onChange={e => setLimit(l, e.target.value)} />
                                <span className="check-unit">{l.unit}</span>
                              </span>
                              {changed ? <button type="button" className="btn small" onClick={() => setLimit(l, String(l.default))}>Default is {l.default.toLocaleString('en-US')}</button> : <span className="check-default">Default</span>}
                            </label>
                          )
                        })}
                      </div>
                    )}
                  </li>
                )
              })}
            </ul>
          </Card>
        ))}
        <div className="form-actions checks-actions">
          <button className="btn primary" disabled={!dirty || save.isPending}>{save.isPending ? 'Saving…' : 'Save changes'}</button>
          {dirty && <button className="btn" type="button" onClick={() => setEdited(null)}>Discard</button>}
          {save.isSuccess && !dirty && <span className="saved" role="status">Saved. Problems are being checked again with these settings.</span>}
        </div>
      </form>
    </>
  )
}
