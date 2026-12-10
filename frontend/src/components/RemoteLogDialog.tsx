import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { API, errText } from '../api'
import type {
  AppItem,
  RemoteLogContent,
  RemoteLogEntry,
  RemoteLogFile,
  RemoteProcessStatus,
} from '../types'
import { IconCopy, IconDownload, IconRefresh } from './Icon'
import Modal from './Modal'
import type { ToastKind } from './Toast'

interface Props {
  app: AppItem
  onClose: () => void
  notify: (text: string, kind: ToastKind) => void
}

/** 错误日志排在最前 —— 出事的时候先看它。 */
const KIND_ORDER: Record<RemoteLogFile['kind'], number> = {
  error: 0,
  success: 1,
  debug: 2,
  log: 3,
}

const KIND_LABEL: Record<RemoteLogFile['kind'], { text: string; cls: string }> = {
  error: { text: '错误', cls: 'badge-err' },
  success: { text: '成功', cls: 'badge-ok' },
  debug: { text: '调试', cls: 'badge-muted' },
  log: { text: '日志', cls: 'badge-muted' },
}

function fmtBytes(n: number): string {
  if (!n || n < 1024) return `${n || 0} B`
  const units = ['KB', 'MB', 'GB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(1)} ${units[i]}`
}

function fmtTime(unix: number): string {
  if (!unix) return '时间未知'
  return new Date(unix * 1000).toLocaleString('zh-CN')
}

/**
 * 远端日志浏览器。
 *
 * 用户那边的结构是 <部署目录>/logs/industry-error.log、industry-success.log，
 * 下面还有一层 bak/，logs/ 里还堆着一串按天滚动的历史文件。
 *
 * 左侧默认只列**当前正在写的那几份**（错误 / 成功 / 调试），
 * 归档和历史折叠在一个「显示归档」开关后面 —— 出事时先看当前这份，
 * 要翻旧账再点开。
 */
export default function RemoteLogDialog({ app, onClose, notify }: Props) {
  const [files, setFiles] = useState<RemoteLogFile[]>([])
  const [selected, setSelected] = useState('')
  const [content, setContent] = useState<RemoteLogContent | null>(null)
  const [status, setStatus] = useState<RemoteProcessStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [reading, setReading] = useState(false)
  const [error, setError] = useState('')
  /** 是否显示归档 / 历史日志。默认不显示。 */
  const [showArchive, setShowArchive] = useState(false)

  /** 列出文件 + 查进程状态。 */
  const load = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const [list, st] = await Promise.all([
        API.listRemoteLogs(app.id),
        API.remoteStatus(app.id).catch(() => null),
      ])
      // 错误日志排最前，其次按修改时间倒序（后端已经排过时间了）。
      //
      // 同类里**先排浅的**：logs/industry-error.log 要排在
      // logs/bak/industry-error.log.20241201 前面 ——
      // 归档文件是历史，出事时先看的是当前那个。
      const sorted = [...(list ?? [])].sort((a, b) => {
        const ka = KIND_ORDER[a.kind] ?? 9
        const kb = KIND_ORDER[b.kind] ?? 9
        if (ka !== kb) return ka - kb
        const da = a.path.split('/').length
        const db = b.path.split('/').length
        if (da !== db) return da - db
        return b.modUnix - a.modUnix
      })
      setFiles(sorted)
      setStatus(st)
    } catch (e) {
      setError(errText(e))
    } finally {
      setLoading(false)
    }
  }, [app.id])

  useEffect(() => {
    void load()
  }, [load])

  /** 归档 / 历史文件有几份。 */
  const archiveCount = useMemo(() => files.filter((f) => f.archived).length, [files])

  /** 默认只显示当前正在写的那几份。 */
  const visible = useMemo(
    () => (showArchive ? files : files.filter((f) => !f.archived)),
    [files, showArchive],
  )

  // 选中的文件必须还在可见列表里 —— 收起归档时要把选中项挪到当前日志上。
  useEffect(() => {
    setSelected((cur) => {
      if (cur && visible.some((f) => f.path === cur)) return cur
      return visible[0]?.path ?? ''
    })
  }, [visible])

  // 选中文件 → 读内容
  useEffect(() => {
    if (!selected) {
      setContent(null)
      return
    }
    let cancelled = false
    setReading(true)
    API.readRemoteLog(app.id, selected)
      .then((c) => {
        if (!cancelled) setContent(c)
      })
      .catch((e) => {
        if (!cancelled) {
          setContent(null)
          setError(errText(e))
        }
      })
      .finally(() => {
        if (!cancelled) setReading(false)
      })
    return () => {
      cancelled = true
    }
  }, [app.id, selected])

  const download = async () => {
    if (!selected) return
    try {
      const p = await API.downloadRemoteLog(app.id, selected)
      if (p) notify(`已下载：${p}`, 'ok')
    } catch (e) {
      notify(`下载失败：${errText(e)}`, 'err')
    }
  }

  const copy = () => {
    if (!content) return
    navigator.clipboard?.writeText(content.content)
    notify('日志内容已复制到剪贴板', 'ok')
  }

  // ── 按时间跳转 ─────────────────────────────────────────────────────────
  //
  // 用户 12-07 提的：日志一大就找不到某个时刻，只能靠肉眼扫。
  // 这里把带时间戳的行挑出来，做成一个「时间轴」：
  // 下拉直接跳到某个时刻，上一条 / 下一条在时间点之间挪。

  /** 正文按行切开（行号和后端给的 entry.line 对得上）。 */
  const lines = useMemo(() => (content ? content.content.split('\n') : []), [content])

  /** 行号 -> 那一条的时间信息。 */
  const entryByLine = useMemo(() => {
    const m = new Map<number, RemoteLogEntry>()
    for (const e of content?.entries ?? []) m.set(e.line, e)
    return m
  }, [content])

  /** 时间轴上的第几条（0 起；-1 = 还没选）。 */
  const [curEntry, setCurEntry] = useState(-1)

  // 换文件时重置选择
  useEffect(() => {
    setCurEntry(-1)
  }, [selected, content])

  /** 跳到第几条（越界就停住）。 */
  const gotoEntry = useCallback(
    (i: number) => {
      const n = content?.entries.length ?? 0
      if (n === 0) return
      setCurEntry(Math.max(0, Math.min(n - 1, i)))
    },
    [content],
  )

  // 选中变了就把那一行滚到中间
  const lineRefs = useRef(new Map<number, HTMLDivElement>())
  useEffect(() => {
    if (curEntry < 0) return
    const e = content?.entries[curEntry]
    if (!e) return
    lineRefs.current.get(e.line)?.scrollIntoView({ block: 'center' })
  }, [curEntry, content])

  /** 当前定位到的那条时间。 */
  const curTS = curEntry >= 0 ? content?.entries[curEntry]?.ts ?? '' : ''

  return (
    <Modal
      title="远端日志"
      sub={`${app.name} · ${app.ip}`}
      onClose={onClose}
      wider
      footer={
        <>
          <span className="muted">
            {status
              ? status.pid > 0
                ? `进程 ${status.pid} · ${status.alive ? '运行中' : '未运行'}`
                : status.note
              : ''}
          </span>
          <span className="spacer" />
          <button className="btn btn-ghost btn-sm" onClick={() => void load()}>
            <IconRefresh size={13} />
            刷新
          </button>
          <button className="btn btn-ghost btn-sm" onClick={copy} disabled={!content}>
            <IconCopy size={13} />
            复制
          </button>
          <button className="btn btn-sm" onClick={() => void download()} disabled={!selected}>
            <IconDownload size={13} />
            下载
          </button>
        </>
      }
    >
      {error && (
        <div className="notice notice-error" style={{ marginBottom: 10 }}>
          <span>{error}</span>
        </div>
      )}

      {loading ? (
        <div className="log-empty" style={{ padding: '32px 0' }}>
          正在连接远端…
        </div>
      ) : files.length === 0 ? (
        <div className="log-empty" style={{ padding: '32px 0' }}>
          远端部署目录下没有找到日志文件
          <br />
          扫的是部署目录本身，以及它下面的 logs/ 与 log/
        </div>
      ) : visible.length === 0 ? (
        <div className="log-empty" style={{ padding: '32px 0' }}>
          只找到 {archiveCount} 个归档 / 历史日志，没有正在写的当前日志
          <br />
          <button
            className="btn btn-ghost btn-sm"
            style={{ marginTop: 10 }}
            onClick={() => setShowArchive(true)}
          >
            显示归档
          </button>
        </div>
      ) : (
        <div className="remote-logs">
          <div className="remote-log-list">
            <div className="remote-log-listhead">
              <span className="muted small">当前日志</span>
              {archiveCount > 0 && (
                <button
                  className={'btn btn-ghost btn-sm' + (showArchive ? ' active' : '')}
                  onClick={() => setShowArchive((v) => !v)}
                  title="bak/ 里的归档和按天滚动的历史日志"
                >
                  {showArchive ? '隐藏归档' : `显示归档 (${archiveCount})`}
                </button>
              )}
            </div>
            {visible.map((f) => {
              const k = KIND_LABEL[f.kind] ?? KIND_LABEL.log
              return (
                <button
                  key={f.path}
                  className={'remote-log-item' + (selected === f.path ? ' active' : '')}
                  onClick={() => setSelected(f.path)}
                  title={f.path}
                >
                  <span className="name mono">{f.name}</span>
                  <span className="meta">
                    <span className={'badge ' + k.cls}>{k.text}</span>
                    <span className="muted">{fmtBytes(f.size)}</span>
                  </span>
                  <span className="muted small">{fmtTime(f.modUnix)}</span>
                </button>
              )
            })}
          </div>

          <div className="remote-log-view">
            {reading ? (
              <div className="log-empty">正在读取…</div>
            ) : content ? (
              <>
                <div className="remote-log-head">
                  <span className="mono">{content.path}</span>
                  <span className="remote-log-meta">
                    {content.lineTruncated && (
                      <span
                        className="badge badge-muted"
                        title={`这份日志更长，这里只显示最后 ${content.maxLines} 行`}
                      >
                        只显示最后 {content.maxLines} 行
                      </span>
                    )}
                    {content.anchorSkipped > 0 && (
                      <span
                        className="badge badge-muted"
                        title="尾部窗口里没有时间戳，把最近的一个时间点提到了最前面"
                      >
                        已折叠 {content.anchorSkipped} 行 · 锚点 {content.anchorTS}
                      </span>
                    )}
                    <span className="muted small">
                      {content.lines} 行 · {fmtBytes(content.totalSize)}
                      {content.truncated ? ' · 只取了文件末尾' : ''}
                      {content.encoding === 'gbk' ? ' · GBK 编码' : ''}
                      {content.anchorTS
                        ? ` · 最近时间点 ${content.anchorTS}`
                        : ' · 这份日志里没有时间戳'}
                    </span>
                  </span>
                </div>
                {content.entries.length > 0 && (
                  <div className="remote-log-nav">
                    <select
                      className="select"
                      aria-label="日志时间轴"
                      value={curEntry}
                      onChange={(e) => gotoEntry(Number(e.target.value))}
                      title="跳到某个时刻"
                    >
                      <option value={-1}>跳到时间…</option>
                      {content.entries.map((e, i) => (
                        <option key={`${e.line}-${i}`} value={i}>
                          {e.ts}
                        </option>
                      ))}
                    </select>
                    <button
                      className="btn btn-ghost btn-sm"
                      onClick={() => gotoEntry(curEntry - 1)}
                      disabled={curEntry <= 0}
                      title="上一条"
                    >
                      上一条
                    </button>
                    <button
                      className="btn btn-ghost btn-sm"
                      onClick={() => gotoEntry(curEntry + 1)}
                      disabled={curEntry >= content.entries.length - 1}
                      title="下一条"
                    >
                      下一条
                    </button>
                    <span className="muted small nowrap">
                      {curEntry >= 0
                        ? `${curEntry + 1} / ${content.entries.length}`
                        : `${content.entries.length} 个时间点`}
                      {curTS ? ` · ${curTS}` : ''}
                    </span>
                  </div>
                )}
                <div className="remote-log-body">
                  {lines.length === 0 ? (
                    <div className="muted">（文件是空的）</div>
                  ) : (
                    lines.map((line, i) => {
                      const e = entryByLine.get(i)
                      const isCurrent = !!e && content.entries[curEntry]?.line === i
                      // 时间戳在这一行里的位置 —— 拆出来好把它高亮出来。
                      const at = e ? line.indexOf(e.ts) : -1
                      const head = at >= 0 ? line.slice(0, at) : ''
                      const ts = at >= 0 && e ? line.slice(at, at + e.ts.length) : ''
                      const tail = at >= 0 && e ? line.slice(at + e.ts.length) : line
                      return (
                        <div
                          key={i}
                          ref={(el) => {
                            if (el) lineRefs.current.set(i, el)
                            else lineRefs.current.delete(i)
                          }}
                          className={
                            'log-line' +
                            (e ? ' is-entry' : ' is-cont') +
                            (isCurrent ? ' is-current' : '')
                          }
                          onClick={() => {
                            if (!e) return
                            const idx = content.entries.indexOf(e)
                            if (idx >= 0) setCurEntry(idx)
                          }}
                        >
                          {at >= 0 ? (
                            <>
                              {head}
                              <span className="log-ts">{ts}</span>
                              {tail}
                            </>
                          ) : (
                            line
                          )}
                        </div>
                      )
                    })
                  )}
                </div>
              </>
            ) : (
              <div className="log-empty">选一个日志文件看看</div>
            )}
          </div>
        </div>
      )}
    </Modal>
  )
}
