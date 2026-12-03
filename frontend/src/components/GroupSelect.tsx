import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { KeyboardEvent as ReactKeyboardEvent } from 'react'
import { createPortal } from 'react-dom'
import type { Group } from '../types'
import { IconCheck, IconChevron, IconFolder, IconLayers, IconPlus } from './Icon'

interface Props {
  /** 当前选中的分组名；空串表示不归入任何分组。 */
  value: string
  groups: Group[]
  onChange: (v: string) => void
  /** 面板底部「新建分组」的回调；不传则不显示该行。 */
  onCreate?: (name: string) => void
  id?: string
}

/** 面板里「不归入任何分组」这一项的虚拟 key。 */
const ROOT_KEY = '__root__'

interface Item {
  key: string
  name: string
  label: string
  count: number
}

/**
 * 分组选择器。
 *
 * 之前用的是原生 <input list> + <datalist>：datalist 在 Chromium/WebView2 里
 * 渲染成系统原生下拉框，浅色样式套在暗色主题里非常突兀，而且完全无法定制
 * （不能显示分组图标、服务器数量，也不能在面板里直接新建分组）。
 * 这里换成自绘的下拉浮层，与侧边栏的分组样式保持一致。
 */
export default function GroupSelect({ value, groups, onChange, onCreate, id }: Props) {
  const [open, setOpen] = useState(false)
  const [hi, setHi] = useState(-1)
  const [draft, setDraft] = useState('')
  const [rect, setRect] = useState<{ top: number; left: number; width: number; up: boolean } | null>(null)

  const btnRef = useRef<HTMLButtonElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)

  const items = useMemo<Item[]>(() => {
    const list: Item[] = [
      { key: ROOT_KEY, name: '', label: '不归入任何分组', count: 0 },
    ]
    for (const g of groups) {
      list.push({
        key: g.id ? `g${g.id}` : `g${g.name}`,
        name: g.name,
        label: g.name,
        count: g.serverCount,
      })
    }
    return list
  }, [groups])

  const current = items.find((i) => i.name === value)

  /** 按触发按钮的位置摆放浮层；空间不够时翻到上方。 */
  const reposition = () => {
    const el = btnRef.current
    if (!el) return
    const r = el.getBoundingClientRect()
    // 预估高度：每项 30px + 底部新建行 42px + 面板上下 padding。
    const est = items.length * 30 + (onCreate ? 42 : 0) + 14
    const up = r.bottom + est > window.innerHeight && r.top > est
    setRect({
      top: up ? r.top - est - 4 : r.bottom + 4,
      left: r.left,
      width: r.width,
      up,
    })
  }

  useLayoutEffect(() => {
    if (!open) return
    reposition()
    const onScroll = () => reposition()
    window.addEventListener('resize', onScroll)
    document.addEventListener('scroll', onScroll, true)
    return () => {
      window.removeEventListener('resize', onScroll)
      document.removeEventListener('scroll', onScroll, true)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, items.length])

  // 点击外部关闭
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (btnRef.current?.contains(t)) return
      if (panelRef.current?.contains(t)) return
      setOpen(false)
      setHi(-1)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [open])

  const pick = (name: string) => {
    onChange(name)
    setOpen(false)
    setHi(-1)
    setDraft('')
  }

  const create = () => {
    const v = draft.trim()
    if (!v) return
    onCreate?.(v)
    onChange(v)
    setDraft('')
    setOpen(false)
    setHi(-1)
  }

  const onTriggerKey = (e: ReactKeyboardEvent) => {
    if (!open) {
      if (e.key === 'Enter' || e.key === ' ' || e.key === 'ArrowDown') {
        e.preventDefault()
        setOpen(true)
        setHi(items.findIndex((i) => i.name === value))
      }
      return
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setHi((h) => Math.min(h + 1, items.length - 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setHi((h) => Math.max(h - 1, 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      const it = items[hi]
      if (it) pick(it.name)
    } else if (e.key === 'Escape') {
      e.preventDefault()
      setOpen(false)
      setHi(-1)
    }
  }

  const panel = open && rect ? (
    <div
      ref={panelRef}
      className="gs-panel"
      style={{ top: rect.top, left: rect.left, width: rect.width }}
      role="listbox"
      aria-label="服务器分组"
    >
      <div className="gs-list">
        {items.map((it, i) => (
          <button
            key={it.key}
            type="button"
            role="option"
            aria-selected={it.name === value}
            className={
              'gs-opt' + (it.name === value ? ' current' : '') + (i === hi ? ' hot' : '')
            }
            onMouseEnter={() => setHi(i)}
            onClick={() => pick(it.name)}
          >
            <span className="gs-opt-icon">
              {it.name === '' ? <IconLayers size={13} /> : <IconFolder size={13} />}
            </span>
            <span className="gs-opt-name">{it.label}</span>
            {it.name !== '' && (
              <span className="gs-opt-count" aria-hidden="true">
                {it.count}
              </span>
            )}
            {it.name === value && (
              <span className="gs-opt-check" aria-hidden="true">
                <IconCheck size={12} />
              </span>
            )}
          </button>
        ))}
      </div>
      {onCreate && (
        <div className="gs-new">
          <span className="gs-new-icon">
            <IconPlus size={13} />
          </span>
          <input
            className="gs-new-input"
            value={draft}
            placeholder="新建分组名…"
            aria-label="新建分组名称"
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                create()
              } else if (e.key === 'Escape') {
                e.preventDefault()
                setOpen(false)
              }
            }}
          />
          <button
            type="button"
            className="gs-new-go"
            disabled={!draft.trim()}
            onClick={create}
          >
            添加
          </button>
        </div>
      )}
    </div>
  ) : null

  return (
    <>
      <button
        ref={btnRef}
        id={id}
        type="button"
        className={'gs-trigger' + (open ? ' open' : '')}
        role="combobox"
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => {
          setOpen((o) => !o)
          setHi(-1)
        }}
        onKeyDown={onTriggerKey}
      >
        <span className={'gs-trigger-icon' + (value ? '' : ' muted')}>
          {value ? <IconFolder size={13} /> : <IconLayers size={13} />}
        </span>
        <span className={'gs-trigger-text' + (value ? '' : ' muted')}>
          {current?.label ?? '不归入任何分组'}
        </span>
        <span className="gs-trigger-caret">
          <IconChevron size={13} />
        </span>
      </button>
      {panel && createPortal(panel, document.body)}
    </>
  )
}
