import { useEffect, useRef, type ReactNode } from 'react'

export interface MenuItem {
  label: string
  icon?: ReactNode
  onClick: () => void
  danger?: boolean
  divider?: boolean
}

interface Props {
  x: number
  y: number
  items: MenuItem[]
  onClose: () => void
}

export default function ContextMenu({ x, y, items, onClose }: Props) {
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const close = () => onClose()
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('mousedown', close)
    window.addEventListener('keydown', onKey)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('mousedown', close)
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('resize', close)
    }
  }, [onClose])

  // 贴边时向内翻转，避免菜单被窗口裁掉
  const left = Math.min(x, window.innerWidth - 190)
  const top = Math.min(y, window.innerHeight - items.length * 30 - 16)

  return (
    <div className="context-menu" ref={ref} style={{ left, top }} onMouseDown={(e) => e.stopPropagation()}>
      {items.map((it, i) =>
        it.divider ? (
          <div className="context-divider" key={i} />
        ) : (
          <button
            key={i}
            className={'context-item' + (it.danger ? ' danger' : '')}
            onClick={() => {
              it.onClick()
              onClose()
            }}
          >
            {it.icon && <span className="context-icon">{it.icon}</span>}
            {it.label}
          </button>
        ),
      )}
    </div>
  )
}
