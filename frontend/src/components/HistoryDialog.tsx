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

export default function HistoryDialog({ onClose }: { onClose: () => void }) {
  const [rows, setRows] = useState<HistoryItem[]>([])

  useEffect(() => {
    API.listHistory(100).then(setRows).catch(() => undefined)
  }, [])

  return (
    <Modal title="部署历史" sub={`最近 ${rows.length} 条`} onClose={onClose} wide>
      {rows.length === 0 ? (
        <div className="log-empty" style={{ padding: '32px 0' }}>
          还没有部署记录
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
    </Modal>
  )
}
