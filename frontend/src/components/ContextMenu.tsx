import { useEffect, useRef, type ReactNode, type RefObject } from 'react'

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
  /**
   * 触发这个菜单的按钮 —— 点它时菜单**不要**自己关掉。
   *
   * 菜单是「点外面就关」的：这里在 window 上挂了 mousedown 监听，
   * 而按钮自己的 onClick 在 mousedown **之后**才跑。
   * 于是「菜单开着的时候再点一下按钮」会先被关掉、紧接着又被重新打开，
   * 看起来就是「点了没反应」（用户 12-08 11:57 的原话）。
   * 把按钮传进来，点它就不关 —— onClick 自己负责开关。
   */
  anchorRef?: RefObject<HTMLElement | null>
}

/** 菜单大概多宽 —— 用来判断往哪边展开不会顶出窗口。 */
const MENU_W = 260
/** 一行菜单大概多高。 */
const MENU_ITEM_H = 30
/** 菜单离窗口边缘至少留这么多。 */
const EDGE = 8

export default function ContextMenu({ x, y, items, onClose, align, anchorRef }: Props) {
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const close = () => onClose()
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    const onDown = (e: MouseEvent) => {
      // 点在触发按钮上 —— 交给按钮自己处理（开关），这里别抢着关。
      const a = anchorRef?.current
      if (a && e.target instanceof Node && a.contains(e.target)) return
      onClose()
    }
    window.addEventListener('mousedown', onDown)
    window.addEventListener('keydown', onKey)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('mousedown', onDown)
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('resize', close)
    }
  }, [onClose, anchorRef])

  // 贴边时向内翻转，避免菜单被窗口裁掉。
  //
  // 往右展开的话，右边放不下就改成往左展开 ——
  // 否则 fixed 定位的元素宽度会被「到窗口右边剩下的距离」限死，
  // 「只上传现有 jar（跳过打包）」这种长文案就被折成两行。
  const rightAlign = align === 'right' || x + MENU_W > window.innerWidth
  const left = rightAlign ? undefined : x
  const right = rightAlign ? Math.max(0, window.innerWidth - x) : undefined

  // 上下也要摆得下。
  //
  // 以前这里只有一句 `Math.min(y, innerHeight - items.length * 30 - 16)`：
  // 菜单项一多（分支列表几十条），右边算出来是**负数**，
  // 菜单就被顶到窗口外面去了 —— 顶部那一截直接看不见了
  // （用户 12-08 13:37 的截图就是这个样子）。
  //
  // 现在：下面放不下就往上翻（用 bottom 定位，不用知道菜单多高），
  // 实在都不够就限高 + 滚动（CSS 里 .context-menu 有 max-height）。
  const need = items.length * MENU_ITEM_H + 16
  const spaceBelow = window.innerHeight - y - EDGE
  const flipUp = spaceBelow < need && y > need
  const top = flipUp ? undefined : Math.max(EDGE, Math.min(y, window.innerHeight - EDGE - 40))
  const bottom = flipUp ? Math.max(EDGE, window.innerHeight - y + EDGE) : undefined

  return (
    <div
      className="context-menu"
      ref={ref}
      style={{ left, right, top, bottom }}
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
