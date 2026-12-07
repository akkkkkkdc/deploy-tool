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
  /**
   * 菜单往哪边展开。
   *
   * 'left'（默认）：菜单左边贴着 x，往右长 —— 右键菜单用这个。
   * 'right'：菜单右边贴着 x，往左长 —— 从右上角的按钮拉下来的菜单用这个，
   *         不然贴着窗口右边缘会被挤窄、字都折行。
   */
  align?: 'left' | 'right'
}

/** 菜单大概多宽 —— 用来判断往哪边展开不会顶出窗口。 */
const MENU_W = 260

export default function ContextMenu({ x, y, items, onClose, align }: Props) {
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

  // 贴边时向内翻转，避免菜单被窗口裁掉。
  //
  // 往右展开的话，右边放不下就改成往左展开 ——
  // 否则 fixed 定位的元素宽度会被「到窗口右边剩下的距离」限死，
  // 「只上传现有 jar（跳过打包）」这种长文案就被折成两行。
  const rightAlign = align === 'right' || x + MENU_W > window.innerWidth
  const left = rightAlign ? undefined : x
  const right = rightAlign ? Math.max(0, window.innerWidth - x) : undefined
  const top = Math.min(y, window.innerHeight - items.length * 30 - 16)

  return (
    <div
      className="context-menu"
      ref={ref}
      style={{ left, right, top }}
      onMouseDown={(e) => e.stopPropagation()}
    >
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
