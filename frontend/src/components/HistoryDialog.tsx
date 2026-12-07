import { useEffect, useState } from 'react'
import { API } from '../api'
import type { HistoryItem } from '../types'
import Modal from './Modal'
import { fmtDuration } from './Console'

const STATUS: Record<string, { text: string; cls: string }> = {
  success: { text: '成功', cls: 'badge-ok' },
  failed: { text: '失败', cls: 'badge-err' },
  cancelled: { text: '已取消', cls: 'badge-warn' },
}

/** 每页 10 条 —— 部署历史只是留个底，不需要一次铺开。 */
const PAGE_SIZE = 10

export default function HistoryDialog({ onClose }: { onClose: () => void }) {
  const [rows, setRows] = useState<HistoryItem[]>([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(1)
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    API.listHistoryPage(page, PAGE_SIZE)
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
  }, [page])

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE))

  return (
    <Modal title="部署历史" sub={`共 ${total} 条 · 新的在前`} onClose={onClose} wide>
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
