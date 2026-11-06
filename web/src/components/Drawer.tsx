import { X } from 'lucide-react'
import { useEffect, useRef, type FormEvent, type ReactNode } from 'react'

/** A panel from the right for adding or editing one thing, so a list page keeps its list in view. */
export function Drawer({ open, title, sub, onClose, onSubmit, footer, wide = false, size, children }: {
  open: boolean
  /** 'large' for editors with tables, such as a checker. */
  size?: 'large'
  /** Room for rows of conditions. */
  wide?: boolean
  title: string
  sub?: ReactNode
  onClose: () => void
  /** With this, the panel is a form and its footer's submit button sends it. */
  onSubmit?: () => void
  footer?: ReactNode
  children: ReactNode
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = ref.current
    if (!d) return
    if (open && !d.open) d.showModal()
    if (!open && d.open) d.close()
  }, [open])
  const body = (
    <>
      <header className="drawer-head">
        <div>
          <h2>{title}</h2>
          {sub && <p className="drawer-sub">{sub}</p>}
        </div>
        <button type="button" className="drawer-close" aria-label="Close" onClick={onClose}><X size={18} aria-hidden="true" /></button>
      </header>
      <div className="drawer-body">{children}</div>
      {footer && <footer className="drawer-foot">{footer}</footer>}
    </>
  )
  return (
    <dialog ref={ref} className={['drawer', wide && 'wide', size].filter(Boolean).join(' ')} onCancel={e => { e.preventDefault(); onClose() }} onClick={e => { if (e.target === ref.current) onClose() }}>
      {onSubmit ? <form className="drawer-form" onSubmit={(e: FormEvent) => { e.preventDefault(); onSubmit() }}>{body}</form> : <div className="drawer-form">{body}</div>}
    </dialog>
  )
}

/** A quiet section at the end of a drawer for things that are hard to undo. */
export function DrawerDanger({ children }: { children: ReactNode }) {
  return <section className="drawer-danger"><h3>Less common</h3><div className="drawer-danger-actions">{children}</div></section>
}
