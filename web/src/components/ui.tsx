import { useEffect, useId, useRef } from 'react'
import type { ButtonHTMLAttributes, ReactNode } from 'react'
import { useAction } from '../api/hooks'
import { AlertCircle, ChevronRight, X } from 'lucide-react'
import type { LucideIcon } from 'lucide-react'

export function Icon({ icon: Glyph, size = 18, className }: { icon: LucideIcon; size?: number; className?: string }) {
  return <Glyph aria-hidden="true" size={size} strokeWidth={1.75} className={className} />
}

export function Button({ variant = 'secondary', icon, className = '', children, ...props }:
  ButtonHTMLAttributes<HTMLButtonElement> & { variant?: 'primary' | 'secondary' | 'plain' | 'danger'; icon?: LucideIcon }) {
  return <button type="button" {...props} className={`button button--${variant} ${className}`}>
    {icon && <Icon icon={icon} />}{children}
  </button>
}

export function IconButton({ label, icon, className = '', ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { label: string; icon: LucideIcon }) {
  return <Button {...props} variant="plain" className={`icon-button ${className}`} aria-label={label} title={label} icon={icon} />
}

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return <label className="field-label"><span>{label}</span>{children}</label>
}

export function Toggle({ label, checked, onChange, disabled }: {
  label: string; checked: boolean; onChange: (enabled: boolean) => void; disabled?: boolean
}) {
  return <label className="toggle">
    <input type="checkbox" role="switch" checked={checked} onChange={event => onChange(event.target.checked)} disabled={disabled} />
    <span className="toggle-track" aria-hidden="true" />
    <span>{label}</span>
  </label>
}

export function Segmented<T extends string>({ label, options, value, onChange }: {
  label: string; options: readonly (readonly [T, string])[]; value: T; onChange: (value: T) => void
}) {
  return <div className="segmented" role="group" aria-label={label}>
    {options.map(([key, text]) => <button type="button" key={key} aria-pressed={key === value} onClick={() => onChange(key)}>{text}</button>)}
  </div>
}

export function Notice({ error, children }: { error?: boolean; children?: ReactNode }) {
  if (!children) return null
  return <div className={`notice ${error ? 'notice--error' : ''}`} role={error ? 'alert' : 'status'}>
    {error && <Icon icon={AlertCircle} />}{children}
  </div>
}

export function Empty({ icon, title, children }: { icon: LucideIcon; title: string; children?: ReactNode }) {
  return <div className="empty">
    <span className="empty-icon"><Icon icon={icon} size={25} /></span>
    <h3>{title}</h3>
    {children && <div className="muted">{children}</div>}
  </div>
}

export function PageHeading({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return <header className="page-heading">
    <div><h1>{title}</h1>{children && <p>{children}</p>}</div>
    {actions && <div className="actions">{actions}</div>}
  </header>
}

export function Disclosure({ title, children, open }: { title: ReactNode; children: ReactNode; open?: boolean }) {
  return <details className="disclosure" open={open}>
    <summary><Icon icon={ChevronRight} size={16} className="disclosure-arrow" />{title}</summary>
    <div className="disclosure-body">{children}</div>
  </details>
}

export function Json({ data }: { data: unknown }) {
  return <pre className="json">{typeof data === 'string' ? data : JSON.stringify(data, null, 2)}</pre>
}

export function ChoiceList({ label, options, value, onChange, disabled }: {
  label: string
  options: { id: string; name: string }[]
  value: string[]
  onChange: (value: string[]) => void
  disabled?: boolean
}) {
  return <fieldset className="choices" disabled={disabled}>
    <legend>{label}</legend>
    {options.map(option => <label className="choice" key={option.id}>
      <input type="checkbox" checked={value.includes(option.id)} onChange={event => onChange(
        event.target.checked ? [...value, option.id] : value.filter(id => id !== option.id),
      )} />
      <span>{option.name}</span>
    </label>)}
    {options.length === 0 && <p className="muted">没有可选项目</p>}
  </fieldset>
}

export function Sheet({ title, children, onClose, drawer = false }: {
  title: string; children: ReactNode; onClose?: () => void; drawer?: boolean
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const titleId = useId()

  useEffect(() => {
    const dialog = ref.current
    dialog?.showModal()
    return () => dialog?.close()
  }, [])

  return <dialog ref={ref} aria-labelledby={titleId} className={drawer ? 'sheet sheet--drawer' : 'sheet'}
    onCancel={event => { event.preventDefault(); onClose?.() }}>
    <header className="sheet-heading">
      <h2 id={titleId}>{title}</h2>
      {onClose && <IconButton label="关闭" icon={X} onClick={onClose} />}
    </header>
    <div className="sheet-body">{children}</div>
  </dialog>
}

export function ConfirmSheet({ title, children, onClose, onConfirm }: {
  title: string; children: ReactNode; onClose: () => void; onConfirm: () => Promise<void>
}) {
  const action = useAction()
  return <Sheet title={title} onClose={action.busy ? undefined : onClose}>
    <p>{children}</p>
    <Notice error>{action.error}</Notice>
    <div className="actions end">
      <Button disabled={action.busy} onClick={onClose}>取消</Button>
      <Button variant="danger" disabled={action.busy} onClick={() => void action.run(onConfirm)}>确认删除</Button>
    </div>
  </Sheet>
}
