import { useEffect, useState } from 'react'
import { API, errText } from '../api'
import type { AppItem, JarVersion } from '../types'
import Modal from './Modal'

interface Props {
  app: AppItem
  onClose: () => void
  /** 选中某个版本 → 回调（把文件名带出去）。 */
  onPick: (version: JarVersion) => void
}

/** 字节数显示成人看得懂的样子。 */
function fmtBytes(n: number): string {
  if (!n || n < 0) return '—'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

/**
 * 「回滚到指定版本」弹窗。
 *
 * 以前只有「回滚到上一版」—— 一次退一格，想退到第 3 版要点三下，
 * 而且中间那几版还可能被别的部署顶掉。
 *
 * 现在把远端历史里的版本全列出来（新的在前），
 * 用户直接点「回滚到这一版」—— 退到哪一版由用户说了算。
 *
 * 版本时间用的是 **jar 自己的修改时间**（备份时 `cp -p` 保留了原时间），
 * 所以显示的是"这一版是什么时候构建的"，不是"什么时候备份的"。
 */
export default function RollbackDialog({ app, onClose, onPick }: Props) {
  const [versions, setVersions] = useState<JarVersion[]>([])
  const [loading, setLoading] = useState(true)
  const [err, setErr] = useState('')

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    API.listJarVersions(app.id)
      .then((v) => {
        if (cancelled) return
        setVersions(v ?? [])
      })
      .catch((e) => {
        if (!cancelled) setErr(errText(e))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [app.id])

  return (
    <Modal title="回滚到指定版本" sub={app.name} onClose={onClose}>
      {loading ? (
        <div className="log-empty" style={{ padding: '24px 0' }}>
          正在读取远端历史版本…
        </div>
      ) : err ? (
        <div className="notice notice-err">{err}</div>
      ) : versions.length === 0 ? (
        <div className="log-empty" style={{ padding: '24px 0' }}>
          远端还没有可回滚的历史版本 —— 每次覆盖 jar 之前会自动备份一份
        </div>
      ) : (
        <>
          <div className="notice notice-info" style={{ marginBottom: 10 }}>
            <span>
              选中的版本会被换回远端部署目录，然后重新启动应用。
              远端只保留最新的一个历史版本 —— 下次部署时更老的会被删掉。
            </span>
          </div>
          <table className="table">
            <thead>
              <tr>
                <th>版本文件</th>
                <th className="nowrap">构建时间</th>
                <th className="nowrap">大小</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {versions.map((v) => (
                <tr key={v.file}>
                  <td className="mono">
                    {v.file}
                    {v.current && (
                      <span className="badge badge-ok" style={{ marginLeft: 6 }}>
                        当前
                      </span>
                    )}
                  </td>
                  <td className="mono nowrap">
                    {v.mtimeUnix > 0 ? new Date(v.mtimeUnix * 1000).toLocaleString('zh-CN') : '—'}
                  </td>
                  <td className="mono nowrap">{fmtBytes(v.size)}</td>
                  <td>
                    <button
                      className="btn btn-sm"
                      disabled={v.current}
                      title={
                        v.current
                          ? '当前跑着的就是这一版'
                          : `把远端换回这一版（${v.file}）并重新启动`
                      }
                      onClick={() => onPick(v)}
                    >
                      回滚到这一版
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </Modal>
  )
}
