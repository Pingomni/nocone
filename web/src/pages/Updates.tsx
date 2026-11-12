import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CircleDashed, Download, LoaderCircle, RefreshCw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'
import { ago } from '../lib/format'

interface Release { version: string; name: string; notes: string; published_at: string; page: string; installable: boolean }
interface UpdateStatus { state: 'running' | 'done' | 'failed'; step: string; error?: string; from: string; version: string; backup?: string; backup_note?: string; started_at: string; finished_at?: string }
interface UpdateInfo {
  current: string
  repo: string
  latest: Release | null
  available: boolean
  checked_at: string | null
  check_error?: string
  can_update: boolean
  pending: boolean
  status: UpdateStatus | null
}

// What the helper does, in order, so progress can be shown as a list being ticked off.
const STEPS = ['Finding the release', 'Downloading the package', "Checking the package's signature", 'Backing up the database', 'Installing the package', 'Restarting the service', 'Waiting for the service to answer']

function Progress({ status, lost }: { status: UpdateStatus | null; lost: boolean }) {
  const at = status ? STEPS.indexOf(status.step) : -1
  return (
    <section className="panel update-progress" role="status" aria-live="polite">
      <h2 className="panel-title">Updating{status?.version ? ` to ${status.version}` : ''}</h2>
      <p className="dim">Leave this page open. Monitoring pauses for under a minute while the service restarts, and this page reconnects by itself.</p>
      <ol className="update-steps">
        {STEPS.map((step, i) => {
          const done = at > i
          const now = at === i || (at < 0 && i === 0)
          return (
            <li key={step} className={done ? 'done' : now ? 'now' : ''}>
              {done ? <CircleCheck size={16} aria-hidden="true" /> : now ? <LoaderCircle size={16} className="spin" aria-hidden="true" /> : <CircleDashed size={16} aria-hidden="true" />}
              {step}
            </li>
          )
        })}
      </ol>
      {lost && <p className="dim">The service is restarting. Waiting for it to come back…</p>}
    </section>
  )
}

export function Updates() {
  usePageTitle('Updates')
  const queryClient = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  // True from pressing the button until the helper reports how it ended. Until then the page keeps
  // asking, through the minute in which the restarting server gives no answer.
  const [waiting, setWaiting] = useState(false)
  // Whether this page started the update, so the result of an earlier one isn't shown as news.
  const startedHere = useRef(false)
  const info = useQuery({
    queryKey: ['update'],
    queryFn: () => api.get<UpdateInfo>('/platform/update'),
    // While an update runs the answer changes every few seconds, and for a while there is none.
    refetchInterval: query => (query.state.data?.pending || query.state.data?.status?.state === 'running' || waiting ? 2000 : false),
    retry: false,
  })
  const check = useMutation({ mutationFn: () => api.post<UpdateInfo>('/platform/update/check', {}), onSuccess: data => queryClient.setQueryData(['update'], data) })
  const start = useMutation({
    mutationFn: () => api.post<UpdateInfo>('/platform/update', {}),
    onSuccess: data => { startedHere.current = true; setWaiting(true); setConfirming(false); queryClient.setQueryData(['update'], data) },
    onError: () => setConfirming(false),
  })
  const data = info.data
  const status = data?.status ?? null
  const running = !!data && (data.pending || status?.state === 'running')
  // The new version answers once it is running, so "done" counts only when it says so itself.
  const finished = startedHere.current && status?.state === 'done' && data?.current === status.version
  const failed = status?.state === 'failed' && (startedHere.current || status.version === data?.latest?.version)
  const ended = finished || status?.state === 'failed'
  useEffect(() => {
    if (waiting && ended && !running) setWaiting(false)
  }, [waiting, ended, running])
  // During the restart the server doesn't answer. That is expected, not an error to show.
  const lost = info.isError && (waiting || running)
  // Between pressing the button and the helper's first report there is nothing to show but progress.
  const starting = waiting && !ended && !running && !lost

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Updates</h1>
          <p>New versions of {brandName()} come from its releases on GitHub. Before one is installed its package is checked against the release key built into this installation, so only a genuine release can be installed.</p>
        </div>
      </div>
      {info.isPending && <p role="status">Checking…</p>}
      {info.isError && !lost && <div className="notice" role="alert">{info.error.message}</div>}
      {(running || lost || starting) && <Progress status={starting ? null : status} lost={lost} />}

      {data && !running && !lost && !starting && (
        <>
          {finished && (
            <section className="panel update-result good" role="status">
              <h2 className="panel-title">Updated to {status?.version}</h2>
              <p>This installation was on {status?.from}. Reload so this browser uses the new version too.</p>
              {status?.backup && <p className="dim">Before installing, the database was backed up to <span className="mono">{status.backup}</span>.</p>}
              {status?.backup_note && <p className="dim">{status.backup_note}</p>}
              <button type="button" className="btn primary" onClick={() => window.location.reload()}>Reload</button>
            </section>
          )}
          {failed && status && (
            <section className="panel update-result bad" role="alert">
              <h2 className="panel-title">The update to {status.version} didn't finish</h2>
              <p>{status.error}</p>
              <p className="dim">It stopped at: {status.step}. {status.backup ? <>The database was backed up first, to <span className="mono">{status.backup}</span>.</> : 'Nothing was changed before that.'}</p>
            </section>
          )}

          <section className="panel update-now">
            <dl className="update-facts">
              <div><dt>Installed</dt><dd>{data.current === 'dev' ? 'A development build' : data.current}</dd></div>
              <div><dt>Latest release</dt><dd>{data.latest ? data.latest.version : 'None found'}</dd>{data.latest && <dd className="more">Published {ago(data.latest.published_at)}</dd>}</div>
              <div><dt>Releases come from</dt><dd className="mono update-repo">github.com/{data.repo}</dd>{data.checked_at && <dd className="more">Checked {ago(data.checked_at)}</dd>}</div>
            </dl>
            {data.check_error && <div className="notice" role="alert">{data.check_error}</div>}
            {start.isError && <div className="flash" role="alert">{start.error.message}</div>}

            {data.available && data.latest && (
              <>
                <h2 className="panel-title">Version {data.latest.version} is available</h2>
                {data.latest.notes.trim() ? <pre className="update-notes">{data.latest.notes.trim()}</pre> : <p className="dim">The release has no notes.</p>}
                {data.can_update
                  ? <div className="form-actions"><button type="button" className="btn primary" disabled={start.isPending} onClick={() => setConfirming(true)}><Download size={15} aria-hidden="true" /> Update to {data.latest.version}</button><a className="btn" href={data.latest.page} target="_blank" rel="noreferrer">Open the release on GitHub</a></div>
                  : <p className="dim">This installation can't update itself, because it wasn't installed from the package. Update it the way it was installed: for a container, pull the image for {data.latest.version}.</p>}
              </>
            )}
            {!data.available && data.latest && !data.latest.installable && (
              <p className="dim">Release {data.latest.version} is published, but it doesn't carry a signed package for this system yet, so it can't be installed from here.</p>
            )}
            {!data.available && data.latest?.installable && !data.check_error && (
              <p className="update-current"><CircleCheck size={16} aria-hidden="true" /> This installation is up to date.</p>
            )}
            <div className="form-actions">
              <button type="button" className="btn" disabled={check.isPending} onClick={() => check.mutate()}><RefreshCw size={14} aria-hidden="true" /> {check.isPending ? 'Checking…' : 'Check again'}</button>
            </div>
          </section>

          <section className="panel update-how">
            <h2 className="panel-title">What an update does</h2>
            <ol>
              <li>Downloads the release's package from GitHub.</li>
              <li>Checks its signature. A package that isn't signed with the release key is refused.</li>
              <li>Backs up the database to <span className="mono">/var/backups/nocone</span>, keeping the last five.</li>
              <li>Installs the package and restarts the service. Monitoring pauses for under a minute.</li>
            </ol>
            <p className="dim">The repository is set by <span className="mono">NOCONE_UPDATE_REPO</span> in <span className="mono">/etc/nocone/nocone.env</span>, with <span className="mono">NOCONE_UPDATE_TOKEN</span> if it is private. Each update is written to the audit log.</p>
          </section>
        </>
      )}
      <Confirm open={confirming} title={`Update to ${data?.latest?.version ?? 'the latest version'}?`}
        body="The database is backed up first. Then the new version is installed and the service restarts: monitoring pauses for under a minute, and everyone using the app is disconnected briefly."
        confirm="Update now" busy={start.isPending} onConfirm={() => start.mutate()} onCancel={() => setConfirming(false)} />
    </>
  )
}
