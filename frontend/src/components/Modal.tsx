import { useEffect, type ReactNode } from 'react'
import { IconX } from './Icon'

interface Props {
  title: string
  sub?: string
  wide?: boolean
  children: ReactNode
  footer?: ReactNode
  onClose: () => void
}

export default function Modal(p: Props) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        p.onClose()
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [p.onClose])

  return (
    <div
      className="overlay"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) p.onClose()
      }}
    >
      <div className={'modal' + (p.wide ? ' wide' : '')}>
        <div className="modal-head">
          <h2>
            {p.title}
            {p.sub && <span className="modal-sub"> {p.sub}</span>}
          </h2>
          <button
            className="btn btn-ghost btn-sm btn-icon"
            onClick={p.onClose}
            title="关闭"
            aria-label="关闭"
          >
            <IconX size={14} />
          </button>
        </div>
        <div className="modal-body">{p.children}</div>
        {p.footer && <div className="modal-foot">{p.footer}</div>}
      </div>
    </div>
  )
}
