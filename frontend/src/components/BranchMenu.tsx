import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type RefObject,
} from 'react'
import type { GitBranch } from '../types'
import { IconCheck, IconInfo, IconSearch } from './Icon'

interface Props {
  /** 面板左上角的 fixed 坐标（触发按钮的位置）。 */
  x: number
  y: number
  /** 本地分支列表（当前分支排最前）。 */
  branches: GitBranch[]
  /** 本地当前分支。 */
  current: string
  /** 应用里配的分支；空串 = 跟随本地当前分支。 */
  selected: string
  /** 一个分支都读不到时的说明。 */
  emptyMessage?: string
  /** 触发这个面板的按钮 —— 点它时面板不自己关。 */
  anchorRef?: RefObject<HTMLElement | null>
  onPick: (branch: string) => void
  /** 清除指定，改用本地当前分支。 */
  onClear: () => void
  onClose: () => void
}

/** 列表最多显示多高 —— 超出就滚动，几十个分支也看得完。 */
const LIST_MAX_H = 320
/** 面板离窗口边缘至少留这么多。 */
const EDGE = 8
/** 面板最宽多少。 */
const PANEL_MAX_W = 520

/**
 * 「部署分支」下拉面板。
 *
 * 不用通用 ContextMenu 的原因（用户 12-08 13:37 反馈）：
 *   - 分支动辄几十个，菜单装不下 → 必须能滚动、必须有筛选框；
 *   - 通用菜单的定位算法按「菜单项数 × 30」算高度，
 *     分支一多就算出负数，菜单顶部直接被顶到屏幕外面去了。
 *
 * 所以这里自己管定位（下面放不下就往上翻）和高度（限高 + 滚动）。
 */
export default function BranchMenu({
  x,
  y,
  branches,
  current,
  selected,
  emptyMessage,
  anchorRef,
  onPick,
  onClear,
  onClose,
}: Props) {
  const [q, setQ] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  // 生效的分支：配了就用配的，没配就是本地当前分支。
  const effective = selected || current

  const shown = useMemo(() => {
    const key = q.trim().toLowerCase()
    if (!key) return branches
    return branches.filter((b) => b.name.toLowerCase().includes(key))
  }, [branches, q])

  // 打开就聚焦筛选框 —— 直接能打字，不用先点一下。
  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        onClose()
      }
    }
    const onDown = (e: MouseEvent) => {
      // 点在面板里（筛选框、列表）不关；点在触发按钮上也不关（由按钮管开关）。
      const p = panelRef.current
      if (p && e.target instanceof Node && p.contains(e.target)) return
      const a = anchorRef?.current
      if (a && e.target instanceof Node && a.contains(e.target)) return
      onClose()
    }
    window.addEventListener('mousedown', onDown)
    window.addEventListener('keydown', onKey)
    window.addEventListener('resize', onClose)
    return () => {
      window.removeEventListener('mousedown', onDown)
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('resize', onClose)
    }
  }, [onClose, anchorRef])

  // 定位：下面放不下就往上翻（用 bottom 定位，不用先知道面板多高）。
  const spaceBelow = window.innerHeight - y - EDGE
  const flipUp = spaceBelow < LIST_MAX_H + 90 && y > LIST_MAX_H + 90
  const left = Math.max(EDGE, Math.min(x, window.innerWidth - 300))
  const style: CSSProperties = {
    left,
    maxWidth: Math.max(220, Math.min(PANEL_MAX_W, window.innerWidth - left - EDGE)),
    ...(flipUp
      ? { bottom: Math.max(EDGE, window.innerHeight - y + EDGE) }
      : { top: Math.max(EDGE, Math.min(y, window.innerHeight - EDGE - 60)) }),
  }

  return (
    <div
      className="branch-menu"
      ref={panelRef}
      style={style}
      onMouseDown={(e) => e.stopPropagation()}
    >
      <div className="branch-menu-search">
        <IconSearch size={13} />
        <input
          ref={inputRef}
          className="branch-menu-input"
          type="text"
          value={q}
          placeholder="筛选分支…"
          spellCheck={false}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            // 回车 = 选第一个匹配项（筛选完直接回车就能选）。
            if (e.key === 'Enter') {
              const first = shown[0]
              if (first) {
                onPick(first.name)
                onClose()
              }
            }
          }}
        />
        {q && (
          <button className="branch-menu-clear" title="清空筛选" onClick={() => setQ('')}>
            ×
          </button>
        )}
      </div>

      <div className="branch-menu-list" style={{ maxHeight: LIST_MAX_H }}>
        {shown.length === 0 ? (
          <div className="branch-menu-empty">
            {branches.length === 0
              ? emptyMessage || '本地读不到分支（项目目录不是 Git 仓库？）'
              : `没有匹配「${q}」的分支`}
          </div>
        ) : (
          shown.map((b) => (
            <button
              key={b.name}
              className={'branch-menu-item' + (b.name === effective ? ' picked' : '')}
              title={b.name}
              onClick={() => {
                onPick(b.name)
                onClose()
              }}
            >
              <span className="branch-menu-check">
                {b.name === effective ? <IconCheck size={13} /> : null}
              </span>
              <span className="branch-menu-name" title={b.name}>
                {b.name}
              </span>
              {b.current && <span className="branch-menu-tag">当前分支</span>}
              {b.remote && <span className="branch-menu-tag">远程</span>}
            </button>
          ))
        )}
      </div>

      {selected && (
        <div className="branch-menu-foot">
          <button
            className="branch-menu-item"
            onClick={() => {
              onClear()
              onClose()
            }}
          >
            <span className="branch-menu-check">
              <IconInfo size={13} />
            </span>
            <span className="branch-menu-name">清除指定，改用本地当前分支</span>
          </button>
        </div>
      )}
    </div>
  )
}
