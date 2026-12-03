import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { API, errText, onEvent } from './api'
import type {
  AppItem,
  DialogState,
  Group,
  HistoryItem,
  LogLine,
  Selection,
  Server,
  Settings,
} from './types'
import AppDialog from './components/AppDialog'
import ConfirmDialog from './components/ConfirmDialog'
import Console from './components/Console'
import ContextMenu, { type MenuItem } from './components/ContextMenu'
import DetailPanel from './components/DetailPanel'
import GroupDialog from './components/GroupDialog'
import HelpDialog from './components/HelpDialog'
import HistoryDialog from './components/HistoryDialog'
import Toasts, { type ToastItem, type ToastKind } from './components/Toast'
import {
  IconCode,
  IconEdit,
  IconFolder,
  IconHistory,
  IconHelp,
  IconLayers,
  IconPackage,
  IconRocket,
  IconServer,
  IconSettings,
  IconTrash,
} from './components/Icon'
import ServerDialog from './components/ServerDialog'
import SettingsDialog from './components/SettingsDialog'
import Sidebar from './components/Sidebar'
import TemplateDialog from './components/TemplateDialog'

const SIDEBAR_MIN = 260
const SIDEBAR_MAX = 620
const SIDEBAR_DEFAULT = 340
const LOG_CAP = 3000

export default function App() {
  const [booted, setBooted] = useState(false)
  const [servers, setServers] = useState<Server[]>([])
  const [apps, setApps] = useState<AppItem[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [settings, setSettings] = useState<Settings>({
    jdkHome: '',
    mavenHome: '',
    mavenRepo: '',
    mavenRealm: '',
  })
  const [history, setHistory] = useState<HistoryItem[]>([])
  const [selection, setSelection] = useState<Selection>(null)
  const [query, setQuery] = useState('')
  const [dialog, setDialog] = useState<DialogState>(null)
  const [menu, setMenu] = useState<{ x: number; y: number; items: MenuItem[] } | null>(null)

  const [logs, setLogs] = useState<LogLine[]>([])
  const [pct, setPct] = useState(0)
  // phase：当前处在哪个步骤（maven / upload / ...）
  // phaseState：整体状态（idle 空闲 / running 进行中 / done 已完成 / failed 失败）
  // 两者分开，是为了让「部署结束后步骤条保持全绿」而不是重置成未开始。
  const [phase, setPhase] = useState('')
  const [phaseState, setPhaseState] = useState<'idle' | 'running' | 'done' | 'failed'>('idle')
  const [running, setRunning] = useState(false)
  const [status, setStatus] = useState('正在启动…')
  // 本次部署耗时：总耗时（点击部署 → 结束）与启动耗时（脚本跑完 → 探活通过）
  const [durationMs, setDurationMs] = useState(0)
  const [startupMs, setStartupMs] = useState(0)
  // 探活的判定来源：log / http / port。只有 log 的启动耗时是应用自报的真实值。
  const [startupSource, setStartupSource] = useState('')
  // 探活判定用的端口（0 = 没拿到端口）。
  const [startupPort, setStartupPort] = useState(0)

  const [sidebarW, setSidebarW] = useState(SIDEBAR_DEFAULT)
  const searchRef = useRef<HTMLInputElement>(null)
  const logSeq = useRef(0)
  const toastSeq = useRef(0)
  const [toasts, setToasts] = useState<ToastItem[]>([])

  /** 弹一条右上角通知。错误留得久一点，给用户看清的时间。 */
  const notify = useCallback((text: string, kind: ToastKind = 'info') => {
    const id = ++toastSeq.current
    setToasts((v) => [...v, { id, kind, text }])
    window.setTimeout(
      () => setToasts((v) => v.filter((t) => t.id !== id)),
      kind === 'err' ? 7000 : 3200,
    )
  }, [])

  const dismissToast = useCallback((id: number) => {
    setToasts((v) => v.filter((t) => t.id !== id))
  }, [])

  // ── 数据加载 ──────────────────────────────────────────────────────────────

  const reload = useCallback(async () => {
    try {
      const [s, a, g, st, h] = await Promise.all([
        API.listServers(),
        API.listApps(),
        API.listGroups(),
        API.getSettings(),
        API.listHistory(12),
      ])
      setServers(s)
      setApps(a)
      setGroups(g)
      setSettings(st)
      setHistory(h)
    } catch (e) {
      setStatus(errText(e))
    }
  }, [])

  useEffect(() => {
    let cancelled = false

    const boot = async () => {
      // 后端在 OnStartup 的后台线程里打开数据库，轮询到就绪即可
      for (let i = 0; i < 100; i++) {
        if (cancelled) return
        try {
          if (await API.isReady()) {
            await reload()
            if (!cancelled) {
              setBooted(true)
              setStatus('就绪')
            }
            return
          }
        } catch {
          /* 后端还没起来，继续等 */
        }
        await new Promise((r) => setTimeout(r, 30))
      }
      if (!cancelled) setStatus('数据库初始化超时')
    }
    boot()

    const offReady = onEvent('store:ready', () => {
      reload()
      setBooted(true)
      setStatus('就绪')
    })
    const offError = onEvent('store:error', (msg: string) => {
      setStatus(`数据库打开失败：${msg}`)
    })

    return () => {
      cancelled = true
      offReady()
      offError()
    }
  }, [reload])

  // ── 部署事件 ──────────────────────────────────────────────────────────────

  useEffect(() => {
    const offLog = onEvent('deploy:log', (e: { level: LogLine['level']; text: string; ts: string }) => {
      const line: LogLine = { id: logSeq.current++, ...e }
      setLogs((prev) => {
        const next = prev.length >= LOG_CAP ? prev.slice(prev.length - LOG_CAP + 1) : prev.slice()
        next.push(line)
        return next
      })
    })

    const offProgress = onEvent('deploy:progress', (e: { pct: number; phase: string }) => {
      setPct(e.pct)
      setPhase(e.phase)
    })

    const offStart = onEvent('deploy:start', (e: { appName: string }) => {
      setRunning(true)
      setPct(0)
      setPhase('connect')
      setPhaseState('running')
      setDurationMs(0)
      setStartupMs(0)
      setStatus(`正在部署 ${e.appName}…`)
    })

    const offDone = onEvent(
      'deploy:done',
      (e: {
        ok: boolean
        error: string
        phase?: string
        durationMs?: number
        startupMs?: number
        startupSource?: string
        startupPort?: number
      }) => {
        setRunning(false)
        setDurationMs(e.durationMs ?? 0)
        setStartupMs(e.startupMs ?? 0)
        setStartupSource(e.startupSource ?? '')
        setStartupPort(e.startupPort ?? 0)
        if (e.ok) {
          // 全部步骤通过：步骤条停在「全绿」，不要重置回未开始
          setPct(100)
          setPhase('done')
          setPhaseState('done')
          setStatus('部署完成')
        } else {
          // 失败：停在出错的那一步，把该步标红
          if (e.phase) setPhase(e.phase)
          setPhaseState('failed')
          setStatus(`部署失败：${e.error}`)
        }
        API.listHistory(12).then(setHistory).catch(() => undefined)
      },
    )

    return () => {
      offLog()
      offProgress()
      offStart()
      offDone()
    }
  }, [])

  useEffect(() => {
    // 首屏渲染完成后回报一次，供启动耗时基准使用。
    // 只在 booted 变为 true 后上报，避免挂载时重复打点。
    if (!booted) return
    const b = window.go?.main?.App as { ReportFrontendReady?: (ms: number) => void } | undefined
    b?.ReportFrontendReady?.(performance.now())
  }, [booted])

  // ── 快捷键 ────────────────────────────────────────────────────────────────

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const inField =
        document.activeElement instanceof HTMLInputElement ||
        document.activeElement instanceof HTMLTextAreaElement ||
        document.activeElement instanceof HTMLSelectElement

      if (e.key === 'Escape' && dialog) {
        setDialog(null)
        return
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'f') {
        e.preventDefault()
        searchRef.current?.focus()
        searchRef.current?.select()
        return
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'd' && !inField) {
        e.preventDefault()
        if (selection?.kind === 'app') {
          const a = apps.find((x) => x.id === selection.id)
          if (a) doDeploy(a)
        }
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  // ── 侧边栏拖拽 ────────────────────────────────────────────────────────────

  const startResize = (e: React.PointerEvent) => {
    e.preventDefault()
    const startX = e.clientX
    const startW = sidebarW
    const move = (ev: PointerEvent) => {
      const w = Math.min(SIDEBAR_MAX, Math.max(SIDEBAR_MIN, startW + (ev.clientX - startX)))
      setSidebarW(w)
    }
    const up = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      document.body.style.cursor = ''
      document.body.style.userSelect = ''
    }
    document.body.style.cursor = 'col-resize'
    document.body.style.userSelect = 'none'
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
  }

  // ── 动作 ──────────────────────────────────────────────────────────────────

  const doDeploy = async (a: AppItem) => {
    setLogs([])
    setPct(0)
    setPhase('connect')
    setPhaseState('running')
    try {
      await API.startDeploy(a.id)
    } catch (e) {
      setRunning(false)
      setPhaseState('failed')
      setStatus(`无法开始部署：${errText(e)}`)
      setLogs([
        { id: logSeq.current++, level: 'err', text: errText(e), ts: now() },
      ])
    }
  }

  // ── 目标相关动作 ──────────────────────────────────────────────────────────
  //
  // 这几个动作都**显式接收目标**，不读全局的 selection。
  //
  // 原因（踩过的坑）：右键菜单的 items 是在事件当轮创建并存进 state 的，
  // 里面的 onClick 闭包捕获的是**那一轮渲染**的 selection。
  // 而右键时顺手调用的 setSelection 要到下一轮渲染才生效 ——
  // 于是菜单文案按「右键的那一行」显示（正确），
  // 点下去却作用在「上一次选中的那一行」（错误）。
  // 所以菜单项必须自带目标，不能依赖全局状态。

  /** 编辑一个指定目标（服务器或应用）。 */
  const editTarget = (sel: NonNullable<Selection>) => {
    if (sel.kind === 'server') {
      const s = servers.find((v) => v.id === sel.id)
      if (s) setDialog({ type: 'server', server: s })
    } else {
      const a = apps.find((v) => v.id === sel.id)
      if (a) setDialog({ type: 'app', app: a })
    }
  }

  /** 删除一个指定目标。 */
  const deleteTarget = (sel: NonNullable<Selection>) => {
    if (sel.kind === 'server') {
      const s = servers.find((x) => x.id === sel.id)
      const count = apps.filter((a) => a.serverId === sel.id).length
      setDialog({
        type: 'confirm',
        title: '删除服务器',
        message: `确定删除服务器「${s?.name ?? ''}」吗？该服务器下的 ${count} 个应用会一并删除。`,
        danger: true,
        confirmText: '删除',
        onConfirm: async () => {
          try {
            await API.deleteServer(sel.id)
            setSelection(null)
            await reload()
            setStatus('已删除服务器')
          } catch (e) {
            setStatus(errText(e))
          }
        },
      })
    } else {
      const a = apps.find((x) => x.id === sel.id)
      setDialog({
        type: 'confirm',
        title: '删除应用',
        message: `确定删除应用「${a?.name ?? ''}」吗？`,
        danger: true,
        confirmText: '删除',
        onConfirm: async () => {
          try {
            await API.deleteApp(sel.id)
            setSelection(null)
            await reload()
            setStatus('已删除应用')
          } catch (e) {
            setStatus(errText(e))
          }
        },
      })
    }
  }

  /** 复制一个指定应用。 */
  const copyAppById = async (appId: number) => {
    try {
      const copy = await API.copyApp(appId)
      setDialog({ type: 'app', app: copy })
    } catch (e) {
      setStatus(errText(e))
    }
  }

  // 侧边栏底部按钮用的是「当前选中项」，走全局 selection 是对的。
  const doCopyApp = async () => {
    if (selection?.kind !== 'app') return
    await copyAppById(selection.id)
  }

  const doDelete = () => {
    if (!selection) return
    deleteTarget(selection)
  }

  const onContextMenu = (sel: NonNullable<Selection>, x: number, y: number) => {
    const items: MenuItem[] = []
    if (sel.kind === 'server') {
      items.push({
        label: '在此服务器新增应用',
        icon: <IconPackage size={13} />,
        onClick: () => setDialog({ type: 'app', presetServerId: sel.id }),
      })
      items.push({
        label: '移动到分组…',
        icon: <IconFolder size={13} />,
        onClick: () => setDialog({ type: 'move', serverId: sel.id }),
      })
      items.push({
        label: '编辑服务器',
        icon: <IconServer size={13} />,
        onClick: () => editTarget(sel),
      })
      items.push({
        label: '删除服务器',
        icon: <IconTrash size={13} />,
        onClick: () => deleteTarget(sel),
        danger: true,
      })
    } else {
      const a = apps.find((v) => v.id === sel.id)
      items.push({ label: '部署此应用', icon: <IconRocket size={13} />, onClick: () => a && doDeploy(a) })
      items.push({
        label: '编辑应用',
        icon: <IconPackage size={13} />,
        onClick: () => editTarget(sel),
      })
      items.push({
        label: '复制应用',
        icon: <IconLayers size={13} />,
        onClick: () => copyAppById(sel.id),
      })
      items.push({
        label: '删除应用',
        icon: <IconTrash size={13} />,
        onClick: () => deleteTarget(sel),
        danger: true,
      })
    }
    setMenu({ x, y, items })
  }

  const doEdit = () => {
    if (!selection) return
    editTarget(selection)
  }

  // ── 分组（文件夹）操作 ──────────────────────────────────────────────────────

  const createGroup = async (name: string) => {
    try {
      await API.createGroup(name)
      await reload()
      setStatus(`已创建分组「${name}」`)
    } catch (e) {
      setStatus(errText(e))
    }
  }

  const renameGroup = async (oldName: string, newName: string) => {
    try {
      await API.renameGroup(oldName, newName)
      await reload()
      setStatus(`分组已重命名为「${newName}」`)
    } catch (e) {
      setStatus(errText(e))
    }
  }

  const deleteGroup = (g: Group) => {
    const count = servers.filter((s) => (s.group ?? '').trim() === g.name).length
    setDialog({
      type: 'confirm',
      title: '删除分组',
      message: `确定删除分组「${g.name}」吗？分组里的 ${count} 台服务器不会被删除，会回到侧边栏根层。`,
      danger: true,
      confirmText: '删除',
      onConfirm: async () => {
        try {
          await API.deleteGroup(g.name)
          await reload()
          setStatus(`已删除分组「${g.name}」`)
        } catch (e) {
          setStatus(errText(e))
        }
      },
    })
  }

  const moveServerToGroup = async (serverId: number, group: string) => {
    try {
      await API.moveServersToGroup([serverId], group)
      await reload()
      setStatus(group ? `已移动到分组「${group}」` : '已移出分组')
    } catch (e) {
      setStatus(errText(e))
    }
  }

  /** 分组右键菜单：重命名 / 删除。 */
  const onGroupContextMenu = (g: Group, x: number, y: number) => {
    setMenu({
      x,
      y,
      items: [
        {
          label: '重命名分组',
          icon: <IconEdit size={13} />,
          onClick: () => setDialog({ type: 'group', group: g }),
        },
        {
          label: '删除分组',
          icon: <IconTrash size={13} />,
          onClick: () => deleteGroup(g),
          danger: true,
        },
      ],
    })
  }

  const selectedApp = useMemo(
    () => (selection?.kind === 'app' ? apps.find((a) => a.id === selection.id) : undefined),
    [selection, apps],
  )

  /**
   * 切换当前应用的启动探活开关（控制台右上角那个按钮）。
   *
   * 改完立刻落库并刷新：步骤条会随之增减（第 7 步「探活」出现 / 消失），
   * 下次部署时后端读到的也是新值 —— 日志里的步骤编号也跟着变（/6 还是 /7）。
   */
  const toggleProbe = async () => {
    if (!selectedApp) return
    const next = !selectedApp.probeEnabled
    try {
      await API.setAppProbe(selectedApp.id, next)
      await reload()
      notify(
        next
          ? '已开启启动探活：部署后会继续等待应用真正启动'
          : '已关闭启动探活：脚本执行完即视为部署完成',
        'ok',
      )
    } catch (e) {
      notify(`切换失败：${errText(e)}`, 'err')
    }
  }

  // ── 渲染 ──────────────────────────────────────────────────────────────────

  if (!booted) {
    return (
      <div className="boot">
        <div className="boot-inner">
          <div className="skeleton" style={{ width: 180, height: 14 }} />
          <div className="skeleton" style={{ width: 120, height: 12 }} />
        </div>
      </div>
    )
  }

  const lastHistory = history[0]

  return (
    <div className="app" style={{ ['--sidebar-w' as string]: `${sidebarW}px` }}>
      <header className="titlebar">
        <div className="brand">
          <span className="brand-mark">
            <IconRocket size={14} />
          </span>
          一键部署
          <span className="brand-sub">Java 微服务</span>
        </div>
        <div className="titlebar-spacer" />
        <div className="titlebar-actions">
          <button
            className="btn btn-sm"
            onClick={() => setDialog({ type: 'template' })}
            title="启动脚本模板（不知道脚本怎么写？看这里）"
          >
            <IconCode size={14} />
            脚本模板
          </button>
          <button
            className="btn btn-sm"
            onClick={() => setDialog({ type: 'history' })}
            title="部署历史"
          >
            <IconHistory size={14} />
            历史
          </button>
          <button
            className="btn btn-sm"
            onClick={() => setDialog({ type: 'settings' })}
            title="全局设置"
          >
            <IconSettings size={14} />
            设置
          </button>
          <button
            className="btn btn-sm btn-icon"
            onClick={() => setDialog({ type: 'help' })}
            title="使用说明"
            aria-label="使用说明"
          >
            <IconHelp size={14} />
          </button>
        </div>
      </header>

      <div className="body">
        <Sidebar
          servers={servers}
          apps={apps}
          groups={groups}
          selection={selection}
          query={query}
          onQuery={setQuery}
          onSelect={setSelection}
          onAddServer={() => setDialog({ type: 'server' })}
          onAddApp={() =>
            setDialog({
              type: 'app',
              presetServerId:
                selection?.kind === 'server'
                  ? selection.id
                  : selection?.kind === 'app'
                    ? apps.find((a) => a.id === selection.id)?.serverId
                    : undefined,
            })
          }
          onNewGroup={() => setDialog({ type: 'group' })}
          onEdit={doEdit}
          onDelete={doDelete}
          onCopy={doCopyApp}
          onContextMenu={onContextMenu}
          onGroupMenu={onGroupContextMenu}
        />

        <div className="resizer" onPointerDown={startResize} />

        <main className="content">
          <DetailPanel
            selection={selection}
            servers={servers}
            apps={apps}
            settings={settings}
            running={running}
            onDeploy={doDeploy}
            onReveal={(p) =>
              API.revealPath(p)
                .then(() => notify(`已在文件资源管理器中打开：${p}`, 'ok'))
                .catch((e) => {
                  const msg = errText(e)
                  setStatus(msg)
                  notify(`打开失败：${msg}`, 'err')
                })
            }
            onSelect={setSelection}
          />

          <Console
            logs={logs}
            pct={pct}
            phase={phase}
            phaseState={phaseState}
            running={running}
            hasApp={!!selectedApp}
            hasProbe={!!selectedApp?.probeEnabled}
            probeEnabled={!!selectedApp?.probeEnabled}
            onToggleProbe={toggleProbe}
            startupSource={startupSource}
            startupPort={startupPort}
            durationMs={durationMs}
            startupMs={startupMs}
            onClear={() => setLogs([])}
            onCancel={() =>
              API.cancelDeploy()
                .then(() => setStatus('正在取消…'))
                .catch((e) => setStatus(errText(e)))
            }
            onDeploy={() => selectedApp && doDeploy(selectedApp)}
          />
        </main>
      </div>

      <footer className="statusbar">
        <span className={'status-item ' + (running ? 'status-warn' : 'status-ok')}>
          <span className="phase-dot" style={{ width: 5, height: 5 }} />
          {status}
        </span>
        <span className="spacer" />
        {lastHistory && (
          <span className="status-item">
            上次部署：{lastHistory.appName} · {lastHistory.deployedAt}
          </span>
        )}
        <span className="status-item">v{__APP_VERSION__} · Go + WebView2</span>
      </footer>

      <Toasts items={toasts} onDismiss={dismissToast} />

      {menu && <ContextMenu x={menu.x} y={menu.y} items={menu.items} onClose={() => setMenu(null)} />}

      {dialog?.type === 'server' && (
        <ServerDialog
          server={dialog.server}
          groups={groups}
          onClose={() => setDialog(null)}
          onSaved={reload}
          onRefresh={reload}
        />
      )}

      {dialog?.type === 'app' && (
        <AppDialog
          app={dialog.app}
          servers={servers}
          presetServerId={dialog.presetServerId}
          onClose={() => setDialog(null)}
          onSaved={reload}
        />
      )}

      {dialog?.type === 'settings' && (
        <SettingsDialog onClose={() => setDialog(null)} onSaved={reload} />
      )}

      {dialog?.type === 'history' && <HistoryDialog onClose={() => setDialog(null)} />}

      {dialog?.type === 'help' && <HelpDialog onClose={() => setDialog(null)} />}

      {dialog?.type === 'template' && (
        <TemplateDialog
          appId={selection?.kind === 'app' ? selection.id : 0}
          appName={selectedApp?.name ?? ''}
          onClose={() => setDialog(null)}
        />
      )}

      {dialog?.type === 'group' && (
        <GroupDialog
          mode={dialog.group ? 'rename' : 'create'}
          group={dialog.group}
          groups={groups}
          onClose={() => setDialog(null)}
          onSubmit={(name) => {
            const old = dialog.group?.name
            setDialog(null)
            if (old) void renameGroup(old, name)
            else void createGroup(name)
          }}
        />
      )}

      {dialog?.type === 'move' && (
        <GroupDialog
          mode="move"
          group={groups.find((g) => g.name === servers.find((s) => s.id === dialog.serverId)?.group)}
          groups={groups}
          onClose={() => setDialog(null)}
          onSubmit={(name) => {
            const id = dialog.serverId
            setDialog(null)
            void moveServerToGroup(id, name)
          }}
        />
      )}

      {dialog?.type === 'confirm' && (
        <ConfirmDialog
          title={dialog.title}
          message={dialog.message}
          danger={dialog.danger}
          confirmText={dialog.confirmText}
          onConfirm={dialog.onConfirm}
          onClose={() => setDialog(null)}
        />
      )}
    </div>
  )
}

function now(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}
