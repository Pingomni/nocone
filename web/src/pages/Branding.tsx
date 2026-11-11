import { useMutation } from '@tanstack/react-query'
import { useState, type ChangeEvent, type FormEvent } from 'react'
import { usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { accentTheme, applyBrand, contrast, DEFAULT_BRAND, getBrand, logoUrl, type Brand } from '../lib/brand'

const MAX_LOGO = 512 * 1024
const DEFAULT_ACCENT = '#0D7F78'

// The file as base64, without the "data:...;base64," in front.
const readFile = (file: File) => new Promise<string>((resolve, reject) => {
  const reader = new FileReader()
  reader.onload = () => resolve(String(reader.result).split(',')[1] ?? '')
  reader.onerror = () => reject(reader.error)
  reader.readAsDataURL(file)
})

function Preview({ dark, name, accent, logo }: { dark?: boolean; name: string; accent: string; logo: string }) {
  const theme = accentTheme(accent)[dark ? 'dark' : 'light']
  return (
    <div className={dark ? 'brand-preview dark' : 'brand-preview'} aria-label={dark ? 'In dark mode' : 'In light mode'}>
      {logo
        ? <img src={logo} alt="" />
        : <svg viewBox="0 0 64 64" aria-hidden="true"><rect width="64" height="64" rx="14" fill={theme['--accent-solid']} /><text x="32" y="33" textAnchor="middle" dominantBaseline="central" fontSize="34" fontWeight="650" fill="#fff">{Array.from(name)[0]?.toUpperCase()}</text></svg>}
      <strong>{name}</strong>
      <a style={{ color: theme['--accent'] }} onClick={e => e.preventDefault()} href="#preview">A link</a>
      <span className="btn primary" style={{ background: theme['--accent-solid'], color: '#fff' }}>A button</span>
    </div>
  )
}

export function BrandingSettings() {
  usePageTitle('Branding')
  const [saved, setSaved] = useState<Brand>(getBrand)
  const [name, setName] = useState(saved.custom ? saved.name : '')
  const [accent, setAccent] = useState(saved.accent)
  const [note, setNote] = useState(saved.login_note)
  const [support, setSupport] = useState(saved.support_url)
  const [logo, setLogo] = useState<{ data: string; preview: string } | null>(null)
  const [removeLogo, setRemoveLogo] = useState(false)
  const [fileError, setFileError] = useState('')

  const save = useMutation({
    mutationFn: () => api.put<Brand>('/platform/branding', { name, accent, login_note: note, support_url: support, logo: logo?.data ?? '', remove_logo: removeLogo && !logo }),
    onSuccess: brand => {
      applyBrand(brand)
      setSaved(brand)
      setLogo(null)
      setRemoveLogo(false)
      // Everything already on the screen was drawn with the old name, so it's drawn again.
      window.location.reload()
    },
  })

  async function chooseLogo(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0]
    event.target.value = ''
    if (!file) return
    setFileError('')
    if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type)) { setFileError('Choose a PNG, JPEG or WebP image.'); return }
    if (file.size > MAX_LOGO) { setFileError('The logo must be under 512 KB.'); return }
    setLogo({ data: await readFile(file), preview: URL.createObjectURL(file) })
    setRemoveLogo(false)
  }

  function submit(event: FormEvent) {
    event.preventDefault()
    save.mutate()
  }

  const shownName = name.trim() || DEFAULT_BRAND.name
  const shownAccent = /^#[0-9a-f]{6}$/i.test(accent) ? accent : DEFAULT_ACCENT
  const shownLogo = logo?.preview ?? (removeLogo ? '' : logoUrl(saved))
  const weak = contrast(shownAccent, '#FFFFFF') < 3 && contrast(shownAccent, '#171C23') < 3
  const adjusted = /^#[0-9a-f]{6}$/i.test(accent) && accentTheme(accent).light['--accent'].toLowerCase() !== accent.toLowerCase()
  const dirty = name !== (saved.custom ? saved.name : '') || accent !== saved.accent || note !== saved.login_note || support !== saved.support_url || logo !== null || removeLogo

  return (
    <>
      <div className="head"><h1>Branding<span className="sub">The name, logo and colour everyone on this installation sees, on every page, the sign-in page, and in messages and reports.</span></h1></div>
      <form className="form settings-form" onSubmit={submit}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <div className="brand-previews">
          <Preview name={shownName} accent={shownAccent} logo={shownLogo} />
          <Preview dark name={shownName} accent={shownAccent} logo={shownLogo} />
        </div>
        <label className="field">Product name <span className="hint">Up to 40 characters. Leave empty for {DEFAULT_BRAND.name}.</span>
          <input className="input" maxLength={40} value={name} onChange={e => setName(e.target.value)} placeholder={DEFAULT_BRAND.name} />
        </label>
        <div className="field">
          <span>Logo <span className="hint">PNG, JPEG or WebP under 512 KB, on a transparent background if you can. It is shown about 28 pixels tall, and as the browser tab's icon.</span></span>
          <div className="actions">
            <label className="btn">{shownLogo ? 'Replace logo' : 'Choose logo'}<input type="file" accept="image/png,image/jpeg,image/webp" hidden onChange={chooseLogo} /></label>
            {shownLogo && <button type="button" className="btn" onClick={() => { setLogo(null); setRemoveLogo(saved.has_logo) }}>Remove logo</button>}
          </div>
          {fileError && <div className="flash" role="alert">{fileError}</div>}
        </div>
        <label className="field">Accent colour <span className="hint">Used for buttons, links and what's selected. Leave empty for the default.</span>
          <span className="brand-swatch">
            <input type="color" aria-label="Pick the accent colour" value={shownAccent} onChange={e => setAccent(e.target.value.toUpperCase())} />
            <input className="input mono" style={{ maxWidth: 140 }} maxLength={7} spellCheck={false} value={accent} onChange={e => setAccent(e.target.value.trim())} placeholder={DEFAULT_ACCENT} />
            {accent && <button type="button" className="btn small" onClick={() => setAccent('')}>Use the default</button>}
          </span>
        </label>
        {adjusted && <p className="hint" role="status">{weak ? 'This colour is hard to read on both light and dark pages, so it is darkened or lightened a lot where text needs it.' : 'Where text needs it, the colour is darkened in light mode or lightened in dark mode so it stays readable. The previews show the result.'}</p>}
        <label className="field">Note on the sign-in page <span className="hint">Optional, up to 300 characters. For example who may sign in, or who to call.</span>
          <textarea className="input" rows={3} maxLength={300} value={note} onChange={e => setNote(e.target.value)} />
        </label>
        <label className="field">Help link <span className="hint">Optional. Shown on the sign-in page: https://… or mailto:…</span>
          <input className="input" maxLength={300} spellCheck={false} value={support} onChange={e => setSupport(e.target.value)} placeholder="https://support.example.com" />
        </label>
        <div className="form-actions">
          <button className="btn primary" disabled={!dirty || save.isPending}>{save.isPending ? 'Saving…' : 'Save changes'}</button>
        </div>
        <p className="dim">An installer can set the same from the command line, before anyone signs in: <span className="mono">nocone brand set --name "Example NMS" --accent "#1D4ED8" --logo logo.png</span></p>
      </form>
    </>
  )
}
