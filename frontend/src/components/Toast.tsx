import { IconAlert, IconCheck, IconInfo, IconX } from './Icon'

export type ToastKind = 'ok' | 'err' | 'info'

export interface ToastItem {
  id: number
  kind: ToastKind
  text: string
}

/**
 * 右上角的轻量通知。
 *
 * 之前所有反馈都只写进左下角状态栏，而状态栏字号 11px、颜色偏灰，
 * 出错时还是绿的——「点了没反应」正是这么来的：RevealPath 失败了，
 * 但没人看得见。通知是给用户的第一眼反馈。
 */
export default function Toasts({
  items,
  onDismiss,
}: {
  items: ToastItem[]
  onDismiss: (id: number) => void
}) {
  if (!items.length) return null
  return (
    <div className="toasts">
      {items.map((t) => (
        <div
          key={t.id}
          className={'toast toast-' + t.kind}
          role={t.kind === 'err' ? 'alert' : 'status'}
        >
          <span className="toast-icon">
            {t.kind === 'err' ? (
              <IconAlert size={14} />
            ) : t.kind === 'ok' ? (
              <IconCheck size={14} />
            ) : (
              <IconInfo size={14} />
            )}
          </span>
          <span className="toast-text">{t.text}</span>
          <button
            type="button"
            className="toast-x"
            aria-label="关闭通知"
            onClick={() => onDismiss(t.id)}
          >
            <IconX size={12} />
          </button>
        </div>
      ))}
    </div>
  )
}
