import { useEffect, useState } from 'react'
import { API } from '../api'
import type { HistoryItem } from '../types'
import Modal from './Modal'
import { fmtDuration } from './Console'

const STATUS: Record<string, { text: string; cls: string }> = {
  success: { text: '成功', cls: 'badge-ok' },
  failed: { text: '失败', cls: 'badge-err' },
  cancelled: { text: '已取消', cls: 'badge-warn' },
  // 失败但已经自动回滚了 —— 线上跑的是旧版本，跟"失败"不是一回事。
  rolledback: { text: '已回滚', cls: 'badge-warn' },
}

/** 每页 10 条 —— 部署历史只是留个底，不需要一次铺开。 */
const PAGE_SIZE = 10

/**
 * 排序方式。
 *
 * 排序在**服务端**做（后端对全部记录排序），不是把当前这 10 条在浏览器里排 ——
 * 后者翻一页顺序就变了，等于没排。
 */
const SORT_OPTIONS: Array<{ value: string; label: string }> = [
  { value: 'time_desc', label: '时间：新的在前' },
  { value: 'time_asc', label: '时间：老的在前' },
  { value: 'duration_desc', label: '耗时：最长的在前' },
  { value: 'duration_asc', label: '耗时：最快的在前' },
  { value: 'status', label: '状态' },
  { value: 'app_name', label: '应用名' },
  { value: 'server_ip', label: '服务器 IP' },
]

export default function HistoryDialog({ onClose }: { onClose: () => void }) {
  const [rows, setRows] = useState<HistoryItem[]>([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(1)
  const [order, setOrder] = useState('time_desc')
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    API.listHistoryPage(page, PAGE_SIZE, order)
      .then((p) => {
        if (cancelled) return
        setTotal(p.total)
        setRows(p.items)
        // 记录被删过、或者页码越界时，这页可能是空的 —— 退回最后一页。
        const last = Math.max(1, Math.ceil(p.total / PAGE_SIZE))
        if (page > last) setPage(last)
      })
      .catch(() => undefined)
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [page, order])

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))
  const sortLabel = SORT_OPTIONS.find((o) => o.value === order)?.label ?? ''

  return (
    <Modal title="部署历史" sub={`共 ${total} 条 · ${sortLabel}`} onClose={onClose} wide>
      <div className="history-toolbar">
        <select
          className="select"
          value={order}
          onChange={(e) => {
            setOrder(e.target.value)
            setPage(1) // 换排序要回到第一页，不然可能停在越界的空页上
          }}
          title="排序方式"
        >
          {SORT_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <span className="spacer" />
        <span className="muted small">每页 {PAGE_SIZE} 条</span>
      </div>

      {rows.length === 0 ? (
        <div className="log-empty" style={{ padding: '32px 0' }}>
          {loading ? '加载中…' : '还没有部署记录'}
        </div>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>状态</th>
              <th>应用</th>
              <th>Jar</th>
              <th className="nowrap">服务器</th>
              <th className="nowrap">时间</th>
              <th className="nowrap">耗时</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => {
              const st = STATUS[r.status] ?? { text: r.status, cls: 'badge-muted' }
              return (
                <tr key={r.id}>
                  <td>
                    <span className={'badge ' + st.cls}>{st.text}</span>
                  </td>
                  <td>{r.appName}</td>
                  <td className="mono">{r.jarName}</td>
                  <td className="mono nowrap">{r.serverIp}</td>
                  <td className="mono nowrap">{r.deployedAt}</td>
                  <td className="mono nowrap">
                    <div>{fmtDuration(r.durationMs)}</div>
                    {r.startupMs > 0 && (
                      <div className="muted">启动 {fmtDuration(r.startupMs)}</div>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}

      {total > 0 && (
        <div className="pager">
          <span className="pager-info">
            第 {page} / {totalPages} 页
          </span>
          <button
            className="btn btn-ghost btn-sm"
            disabled={page <= 1}
            onClick={() => setPage((p) => Math.max(1, p - 1))}
          >
            上一页
          </button>
          <button
            className="btn btn-ghost btn-sm"
            disabled={page >= totalPages}
            onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
          >
            下一页
          </button>
        </div>
      )}
    </Modal>
  )
}
