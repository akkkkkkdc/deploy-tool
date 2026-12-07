import { useEffect, useId, useRef, type ReactNode } from 'react'
import { IconX } from './Icon'

interface Props {
  title: string
  sub?: string
  wide?: boolean
  /** 更宽（1080px）—— 日志浏览器这种要放左右两栏的用。 */
  wider?: boolean
  children: ReactNode
  footer?: ReactNode
  onClose: () => void
}

/**
 * 弹窗内参与 Tab 循环的元素。
 *
 * 刻意排除 tabindex="-1"：弹窗容器自己带着 tabIndex={-1}，
 * 它只是"没东西可聚焦时"的落点，不该出现在 Tab 序列里。
 */
const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(', ')

/** 取真正可见（没被 display:none 藏掉）的可聚焦元素。 */
function focusableIn(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => el.getClientRects().length > 0,
  )
}

/**
 * 打开弹窗时该把焦点放到哪儿。
 *
 * 优先正文（.modal-body）里的第一个可聚焦元素 —— 表单弹窗直接就能打字；
 * 正文里一个都没有（纯文本提示框之类）就退回弹窗里的第一个。
 * 都不行才轮到弹窗容器自己。
 */
function focusTarget(root: HTMLElement): HTMLElement | null {
  const body = root.querySelector<HTMLElement>('.modal-body')
  const inBody = body ? focusableIn(body)[0] : undefined
  if (inBody) return inBody
  return focusableIn(root)[0] ?? null
}

export default function Modal(p: Props) {
  // 标题 id 跟着 useId 走：多个弹窗同时存在也不会撞 id。
  const titleId = useId()
  const modalRef = useRef<HTMLDivElement>(null)
  /** 打开弹窗之前焦点在哪儿 —— 关闭时还回去，键盘用户不会"丢了焦点"。 */
  const restoreRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        p.onClose()
        return
      }
      if (e.key === 'Tab') {
        // 焦点陷阱：Tab / Shift+Tab 在弹窗里转圈，不许跑到遮罩后面的界面上去。
        const root = modalRef.current
        if (!root) return
        const items = focusableIn(root)
        if (items.length === 0) {
          // 弹窗里一个能聚焦的东西都没有 → 焦点钉在容器上，Tab 不许跑出去。
          e.preventDefault()
          root.focus()
          return
        }
        const first = items[0]
        const last = items[items.length - 1]
        const active = document.activeElement as HTMLElement | null
        if (!active || !root.contains(active)) {
          e.preventDefault()
          ;(e.shiftKey ? last : first).focus()
        } else if (e.shiftKey && active === first) {
          e.preventDefault()
          last.focus()
        } else if (!e.shiftKey && active === last) {
          e.preventDefault()
          first.focus()
        }
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [p.onClose])

  /**
   * 打开时把焦点移进弹窗，关闭时还回原处。
   *
   * 优先正文里的第一个可聚焦元素；一个都没有（纯文本提示框之类）就聚焦容器本身
   * （容器带 tabIndex={-1}，只为接收焦点，不进 Tab 序列）。
   */
  useEffect(() => {
    const root = modalRef.current
    restoreRef.current = document.activeElement as HTMLElement | null
    if (root) {
      ;(focusTarget(root) ?? root).focus()
    }
    return () => {
      const el = restoreRef.current
      restoreRef.current = null
      // 触发它的按钮可能已经没了（列表被删掉），那就别往空气里对焦。
      if (el && document.contains(el)) el.focus()
    }
  }, [])

  return (
    <div
      className="overlay"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) p.onClose()
      }}
    >
      <div
        ref={modalRef}
        className={'modal' + (p.wide ? ' wide' : '') + (p.wider ? ' wider' : '')}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
      >
        <div className="modal-head">
          <h2 id={titleId}>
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
