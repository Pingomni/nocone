import { useMutation } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { api, type User } from '../lib/api'
import { brandName, getBrand } from '../lib/brand'
import { Drawer } from './Drawer'

/** A panel anyone can open from the account menu to say something is wrong, in their own words. */
export function ReportProblem({ user, version }: { user: User; version?: string }) {
  const { pathname } = useLocation()
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const send = useMutation({ mutationFn: () => api.post('/problem-reports', { description: text, page: pathname }) })
  const { reset } = send
  useEffect(() => {
    const show = () => { reset(); setText(''); setOpen(true) }
    window.addEventListener('nocone:report', show)
    return () => window.removeEventListener('nocone:report', show)
  }, [reset])
  if (!open) return null
  const close = () => setOpen(false)
  const support = getBrand().support_url
  if (send.isSuccess) {
    return (
      <Drawer open onClose={close} title="Report received" footer={<button type="button" className="btn primary" onClick={close}>Done</button>}>
        <div className="saved" role="status">Thank you. Your report was saved.</div>
        <p>{user.platform_admin
          ? <>It is listed under <Link to="/settings/health" onClick={close}>Settings → System health</Link>, where you can download a support file that includes it.</>
          : <>The people who look after this {brandName()} installation can now see it, together with any errors {brandName()} recorded by itself.</>}</p>
        {support && <p>If it can't wait, <a href={support} target="_blank" rel="noreferrer">contact support</a>.</p>}
      </Drawer>
    )
  }
  return (
    <Drawer open onClose={close} onSubmit={() => send.mutate()} title="Report a problem"
      sub={`Something wrong, missing or confusing in ${brandName()}? Say it in your own words.`}
      footer={<><button className="btn primary" disabled={send.isPending || !text.trim()}>{send.isPending ? 'Sending…' : 'Send report'}</button><button type="button" className="btn" onClick={close}>Cancel</button></>}>
      {send.isError && <div className="flash" role="alert">{send.error.message}</div>}
      <label className="field">What went wrong?
        <textarea className="input" required autoFocus rows={7} maxLength={4000} value={text} onChange={e => setText(e.target.value)}
          placeholder="For example: the traffic graph for port 3 on the core switch has been empty since yesterday, but the port is up." />
        <span className="hint">What you did, what you expected, and what you saw instead.</span>
      </label>
      <dl className="report-facts">
        <dt>Sent with your words</dt>
        <dd>The page you're on: <span className="mono">{pathname}</span></dd>
        <dd>Your username: {user.username}</dd>
        <dd>{brandName()} {version && version !== 'dev' ? `version ${version}` : 'version'} and your browser's name</dd>
      </dl>
      <p className="hint">It stays in this installation. No screenshot is taken and nothing from the page is copied.</p>
    </Drawer>
  )
}
