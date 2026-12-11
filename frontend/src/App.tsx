import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { API, errText, onEvent } from './api'
import type {
  AppItem,
  BranchCheck,
  BuildDiag,
  DeployFailure,
  DeployMode,
  DialogState,
  Group,
  HistoryItem,
  JarVersion,
  LogLine,
  Selection,
  Server,
  Settings,
} from './types'
import Console from './components/Console'
import ContextMenu, { type MenuItem } from './components/ContextMenu'
import DetailPanel from './components/DetailPanel'
import Toasts, { type ToastItem, type ToastKind } from './components/Toast'
import {
  IconCode,
  IconEdit,
  IconFolder,
  IconHistory,
  IconHelp,
  IconLayers,
  IconPackage,
  IconPlug,
  IconRocket,
  IconServer,
  IconSettings,
  IconTrash,
} from './components/Icon'
import Sidebar from './components/Sidebar'

/**
 * 弹窗按需加载。
 *
 * 11 个弹窗全打进主 chunk，启动时就得把用不上的代码全下载一遍、
 * 全解析一遍 —— 白白拖慢启动。
 * 用 lazy() 拆成独立 chunk：只有真的打开某个弹窗时才去加载那一份。
 *
 * 这些 chunk 从本地 wails:// scheme 取，本地读文件，微秒级，
 * 用户感知不到 —— 真正省下来的是启动时那几百 KB 的解析开销。
 */
const AppDialog = lazy(() => import('./components/AppDialog'))
const ConfirmDialog = lazy(() => import('./components/ConfirmDialog'))
const GroupDialog = lazy(() => import('./components/GroupDialog'))
const HelpDialog = lazy(() => import('./components/HelpDialog'))
const HistoryDialog = lazy(() => import('./components/HistoryDialog'))
const RemoteLogDialog = lazy(() => import('./components/RemoteLogDialog'))
const RollbackDialog = lazy(() => import('./components/RollbackDialog'))
const ServerDialog = lazy(() => import('./components/ServerDialog'))
const SettingsDialog = lazy(() => import('./components/SettingsDialog'))
const TemplateDialog = lazy(() => import('./components/TemplateDialog'))

const SIDEBAR_MIN = 260
const SIDEBAR_MAX = 620
const SIDEBAR_DEFAULT = 340
const LOG_CAP = 3000

/** 字节数格式化成「12.3 MB」。回滚确认框里要显示历史 jar 有多大。 */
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
    mavenIncremental: false,
    mavenBatch: true,
    mavenSkipTestCompile: false,
    mavenOffline: false,
    mavenParallel: false,
    autoRollback: false,
    buildInPlace: true,
  })
  // 状态栏右下角只显示"上一次部署了什么"，不需要整张历史表。
  const [lastHistory, setLastHistory] = useState<HistoryItem | null>(null)
  const [selection, setSelection] = useState<Selection>(null)
  const [query, setQuery] = useState('')
  const [dialog, setDialog] = useState<DialogState>(null)
  const [menu, setMenu] = useState<{
    x: number
    y: number
    items: MenuItem[]
    align?: 'left' | 'right'
  } | null>(null)

  const [logs, setLogs] = useState<LogLine[]>([])
  const [pct, setPct] = useState(0)
  /** 本次部署走的哪种模式 —— 决定步骤条上显示哪几步。 */
  const [deployMode, setDeployMode] = useState<DeployMode>('full')
  // phase：当前处在哪个步骤（maven / upload / ...）
  // phaseState：整体状态（idle 空闲 / running 进行中 / done 已完成 / failed 失败）
  // 两者分开，是为了让「部署结束后步骤条保持全绿」而不是重置成未开始。
  const [phase, setPhase] = useState('')
  const [phaseState, setPhaseState] = useState<'idle' | 'running' | 'done' | 'failed' | 'cancelled'>('idle')
  // 本次部署要不要走「分支副本」这一步（本地分支和配置分支不一致时才有）。
  // 它决定步骤条上多不多出那一格 —— 不该出现一个不会发生的步骤。
  const [branchStep, setBranchStep] = useState(false)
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
  // Ctrl+F 通知控制台把焦点放到日志搜索框（每按一次 +1）。
  const [logSearchSignal, setLogSearchSignal] = useState(0)
  const logSeq = useRef(0)
  // 分支核对进行中 —— 防止连点部署时弹两个确认框。
  const branchCheckBusy = useRef(false)
  // 上一次部署的目标与失败原因 —— 「重试」按钮要用。
  // 放在 ref 里是因为 deploy:done 的回调是闭包，拿不到最新的 state。
  const deployTargetRef = useRef<{ appId: number; appName: string; mode: DeployMode } | null>(null)
  const [failure, setFailure] = useState<DeployFailure | null>(null)
  /**
   * 上一次构建失败的诊断结论（后端从 Maven 输出里提炼的）。
   *
   * 单独存一份是为了渲染「构建失败诊断」卡片 ——
   * Maven 几千行输出里翻错误太慢（用户 12-11）。
   */
  const [buildDiag, setBuildDiag] = useState<BuildDiag | null>(null)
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
        API.listHistoryPage(1, 1),
      ])
      setServers(s)
      setApps(a)
      setGroups(g)
      setSettings(st)
      setLastHistory(h.items[0] ?? null)
    } catch (e) {
      setStatus(errText(e))
    }
  }, [])

  useEffect(() => {
    let cancelled = false
    // loaded 保证 reload() 只跑一遍 ——
    // 下面两条路径（store:ready 事件 / 兜底问一次状态）都可能先到。
    let loaded = false

    const finish = async () => {
      if (cancelled || loaded) return
      loaded = true
      await reload()
      if (!cancelled) {
        setBooted(true)
        setStatus('就绪')
      }
    }

    // 监听器**先注册**，再问状态。
    //
    // 后端是「先置 ready 再发事件」（app.go），所以：
    //   - 事件在监听器注册之后到 → 这里收到 → finish()
    //   - 事件早于监听器发出（前端 JS 还没加载完，Wails 事件不重放）
    //     → 那时 ready 已经是 true → 下面问一次就能问到 → finish()
    // 两条路径用 loaded 互斥，reload() 只会跑一遍。
    const offReady = onEvent('store:ready', () => {
      void finish()
    })
    const offError = onEvent('store:error', (msg: string) => {
      setStatus(`数据库打开失败：${msg}`)
    })

    // 兜底：最多问 3 次，间隔 150ms。
    //
    // 这里**不是**轮询等数据库（那是 store:ready 的活），
    // 只是防「window.go 还没注入好、第一次调用直接抛异常」这种情况。
    void (async () => {
      for (let i = 0; i < 3; i++) {
        if (cancelled || loaded) return
        try {
          if (await API.isReady()) {
            await finish()
            return
          }
        } catch {
          /* 后端还没起来，继续等 */
        }
        await new Promise((r) => setTimeout(r, 150))
      }
      if (!cancelled && !loaded) setStatus('数据库初始化超时')
    })()

    return () => {
      cancelled = true
      offReady()
      offError()
    }
  }, [reload])

  // ── 任务栏闪烁确认 ─────────────────────────────────────────────────────────
  //
  // 部署结束后任务栏按钮会一直闪，等用户点开窗口再停。
  // 后台轮询 GetForegroundWindow 只是兜底，实机上并不可靠；
  // 页面拿到焦点、重新可见、或用户有任何键鼠操作，才是「结果已经被看到了」
  // 的直接证据 —— 直接让后端停闪。幂等，所以可以放心多挂几个事件；
  // 300ms 节流避免一次点击触发好几次 IPC。
  useEffect(() => {
    let last = 0
    const ack = () => {
      const now = Date.now()
      if (now - last < 300) return
      last = now
      API.ackTaskbarResult().catch(() => undefined)
    }
    const onVisibility = () => {
      if (document.visibilityState === 'visible') ack()
    }

    window.addEventListener('focus', ack)
    window.addEventListener('pointerdown', ack, true)
    window.addEventListener('keydown', ack, true)
    document.addEventListener('visibilitychange', onVisibility)

    return () => {
      window.removeEventListener('focus', ack)
      window.removeEventListener('pointerdown', ack, true)
      window.removeEventListener('keydown', ack, true)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [])

  // ── 部署事件 ──────────────────────────────────────────────────────────────

  useEffect(() => {
    // 后端把日志**攒成批**发过来（50ms 一批），这里一次追加一整批。
    //
    // 以前是一行一个事件、每行一次 setState + 一次 O(n) 数组复制 ——
    // Maven 刷几千行就是几千次 React 提交，界面明显卡。
    const offLog = onEvent(
      'deploy:logs',
      (batch: Array<{ level: LogLine['level']; text: string; ts: string }>) => {
        if (!Array.isArray(batch) || batch.length === 0) return
        setLogs((prev) => {
          const add: LogLine[] = batch.map((e) => ({ id: logSeq.current++, ...e }))
          if (prev.length + add.length <= LOG_CAP) {
            return prev.concat(add)
          }
          // 超出上限：丢掉最早的，只留最近 LOG_CAP 条。
          const keep = LOG_CAP - add.length
          const head = keep > 0 ? prev.slice(prev.length - keep) : []
          const tail = add.length > LOG_CAP ? add.slice(add.length - LOG_CAP) : add
          return head.concat(tail)
        })
      },
    )

    const offProgress = onEvent('deploy:progress', (e: { pct: number; phase: string }) => {
      setPct(e.pct)
      setPhase(e.phase)
      // 后端真的走到了「准备分支副本」这一步 —— 步骤条上那一格必须有。
      // （正常情况下部署前的分支核对已经判过了，这里是兜底。）
      if (e.phase === 'branch') setBranchStep(true)
    })

    const offStart = onEvent(
      'deploy:start',
      (e: { appId?: number; appName: string; mode?: DeployMode }) => {
        setRunning(true)
        setPct(0)
        setDeployMode(e.mode ?? 'full')
        setPhase(initialPhase(e.mode))
        setPhaseState('running')
        setDurationMs(0)
        setStartupMs(0)
        setStatus(`正在部署 ${e.appName}…`)
        // 记下这次部署的目标 —— 失败后「重试」要按同样的方式再来一遍。
        deployTargetRef.current = {
          appId: e.appId ?? 0,
          appName: e.appName,
          mode: e.mode ?? 'full',
        }
        // 新的一轮开始，上一次的失败信息就没意义了。
        setFailure(null)
        setBuildDiag(null)
      },
    )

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
        rolledBack?: boolean
        cancelled?: boolean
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
        } else if (e.cancelled) {
          // **用户主动取消 —— 这不是失败。**
          // 以前一律写成「部署失败：部署已取消」，用户看着莫名其妙：
          // 是他自己按的取消，凭什么叫失败。
          if (e.phase) setPhase(e.phase)
          setPhaseState('cancelled')
          setStatus('部署已取消')
          // 取消也给「重试」—— 用户取消往往是因为按错了或者想改主意，
          // 马上能重来一次比什么都强。
          const tc = deployTargetRef.current
          setFailure(
            tc
              ? { appId: tc.appId, appName: tc.appName, mode: tc.mode, error: e.error, cancelled: true }
              : { appId: 0, appName: '', mode: 'full', error: e.error, cancelled: true },
          )
        } else {
          // 失败：停在出错的那一步，把该步标红
          if (e.phase) setPhase(e.phase)
          setPhaseState('failed')
          setStatus(`部署失败：${e.error}`)
          if (e.rolledBack) {
            // 自动回滚过了 —— 线上跑的是旧版本，这条必须单独说清楚，
            // 不然用户会以为"部署失败了但线上已经变了"。
            notify('部署失败，已自动回滚到备份版本并重新启动', 'err')
          }
          const t = deployTargetRef.current
          setFailure(
            t
              ? { appId: t.appId, appName: t.appName, mode: t.mode, error: e.error }
              : { appId: 0, appName: '', mode: 'full', error: e.error },
          )
        }
        API.listHistoryPage(1, 1)
          .then((p) => setLastHistory(p.items[0] ?? null))
          .catch(() => undefined)
      },
    )

    // 托盘菜单点「部署历史」时后端发这个事件，让前端把历史弹窗打开。
    const offOpenHistory = onEvent('ui:open-history', () => {
      setDialog({ type: 'history' })
    })

    // 打包失败时后端发这个事件 —— 里面是提炼好的诊断结论
    // （哪一阶段、哪个文件第几行、这属于哪类问题、怎么改）。
    const offDiag = onEvent('deploy:diag', (d: BuildDiag) => {
      if (!d || typeof d.stageText !== 'string') return
      setBuildDiag(d)
    })

    return () => {
      offLog()
      offProgress()
      offStart()
      offDone()
      offOpenHistory()
      offDiag()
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

  // 处理函数存进 ref，监听器只挂一次。
  //
  // 原来这个 effect 没有依赖数组 —— 每渲染一次就 remove + add 一次 keydown 监听器。
  // 日志一多（每秒几十次渲染）就是几十次无谓的挂载/卸载。
  const keyHandlerRef = useRef<(e: KeyboardEvent) => void>(() => undefined)
  keyHandlerRef.current = (e: KeyboardEvent) => {
    const inField =
      document.activeElement instanceof HTMLInputElement ||
      document.activeElement instanceof HTMLTextAreaElement ||
      document.activeElement instanceof HTMLSelectElement

    if (e.key === 'Escape' && dialog) {
      setDialog(null)
      return
    }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'f') {
      // Ctrl+F 不再劫持到「侧边栏搜索」。
      //
      // WebView2 **没有**浏览器自带的查找栏（go-webview2 里没有任何
      // FindBar API），所以「放行给浏览器」等于什么都不发生。
      // 日志区才有几千行可找的内容 —— 焦点给日志搜索框才是对的。
      e.preventDefault()
      setLogSearchSignal((n) => n + 1)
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

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => keyHandlerRef.current(e)
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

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

  /**
   * 部署刚点下去那一刻，步骤条该停在哪一步。
   *
   * 不能一律停在 connect：connect 现在推迟到上传前才发生，
   * 而且在前端被归到「上传」那一步 —— 完整部署一上来就显示
   * 「打包✓ 定位✓ 上传进行中」，两步还没开始就被标成完成了。
   */
  const initialPhase = (mode?: DeployMode): string => {
    switch (mode) {
      case 'upload':
        return 'find_jar'
      case 'restart':
        return 'script'
      case 'rollback':
        return 'upload'
      default:
        return 'maven'
    }
  }

  /**
   * 真正开始部署（不管有没有经过分支确认弹窗）。
   */
  const runDeploy = async (a: AppItem, mode: DeployMode, rollbackVersion: string) => {
    setLogs([])
    setPct(0)
    setDeployMode(mode)
    setPhase(initialPhase(mode))
    setPhaseState('running')
    try {
      await API.startDeploy(a.id, mode, rollbackVersion)
    } catch (e) {
      setRunning(false)
      setPhaseState('failed')
      setStatus(`无法开始部署：${errText(e)}`)
      setLogs([
        { id: logSeq.current++, level: 'err', text: errText(e), ts: now() },
      ])
    }
  }

  /**
   * 部署入口。
   *
   * 只有「完整部署」（要重新打包）才需要核对分支：配置里选了别的分支、
   * 而本地正在另一个分支上时，弹一次二次确认 —— 打错分支上线是很疼的事，
   * 而用户很容易忘了自己配的是哪个分支。
   *
   * 分支一致时不弹窗，不给老用户添麻烦。
   * 只上传 / 只重启 / 回滚都不打包，用不到分支，不核对。
   */
  const doDeploy = async (a: AppItem, mode: DeployMode = 'full', rollbackVersion = '') => {
    if (mode === 'full') {
      // 核对分支要跑一次 git（几十毫秒）。这段时间按钮还是可点的，
      // 连点两下会弹两个确认框 —— 用一个标志挡住。
      if (branchCheckBusy.current) return
      branchCheckBusy.current = true
      let chk: BranchCheck | null = null
      try {
        chk = await API.deployBranchCheck(a.id)
      } catch {
        // 核对不了就照常部署 —— 核对是提醒，不是拦路石。
        chk = null
      } finally {
        branchCheckBusy.current = false
      }
      if (chk?.differs) {
        setDialog({
          type: 'confirm',
          title: '确认部署分支',
          message: chk.message,
          confirmText: '仍然部署',
          onConfirm: () => {
            // 这次要导分支副本 —— 步骤条上多出那一格。
            setBranchStep(true)
            void runDeploy(a, mode, rollbackVersion)
          },
        })
        return
      }
    }
    setBranchStep(false)
    await runDeploy(a, mode, rollbackVersion)
  }

  /**
   * 取消正在进行的部署。
   *
   * 后端 CancelDeploy 只是把 context 取消掉 —— 正在跑的 maven / ssh 会自己收摊。
   * **取消不等于回滚**：线上 jar 已经换掉的话，后端会单独提示一句
   * 「jar 已经被换成了新版」，让用户自己决定要不要去回滚。
   */
  const cancelDeploy = () => {
    API.cancelDeploy()
      .then(() => setStatus('正在取消…'))
      .catch((e) => setStatus(errText(e)))
  }

  /**
   * 「部署此应用」这一项。
   *
   * 单独拎出来，是因为**右键菜单和下拉菜单不一样**（用户 12-08 定的）：
   *   - 右键菜单：只留「部署此应用」—— 只上传 / 只重启 / 回滚这些是
   *     偶尔才用的高级操作，摆在右键里反而把「部署」挤到下面去；
   *   - 部署按钮旁边的下拉：五项全留（用户自己点开下拉去挑）。
   */
  const deployItem = (a: AppItem): MenuItem => ({
    label: '部署此应用',
    icon: <IconRocket size={13} />,
    onClick: () => void doDeploy(a),
  })

  /**
   * 四种部署方式。
   *
   * 「部署」按钮旁边的下拉箭头用的就是这份。
   */
  const deployModeItems = (a: AppItem): MenuItem[] => [
    deployItem(a),
    {
      label: '只上传现有 jar（跳过打包）',
      icon: <IconLayers size={13} />,
      onClick: () => void doDeploy(a, 'upload'),
    },
    {
      label: '只重启（不打包不上传）',
      icon: <IconPlug size={13} />,
      onClick: () => void doDeploy(a, 'restart'),
    },
    {
      label: '回滚到上一版',
      icon: <IconHistory size={13} />,
      onClick: () => void doRollback(a),
    },
    {
      label: '回滚到指定版本…',
      icon: <IconHistory size={13} />,
      onClick: () => setDialog({ type: 'rollback', app: a }),
    },
  ]

  /**
   * 失败后重试：按上次的应用、同样的模式再来一遍。
   *
   * 「重试」最容易犯的错是丢参数 —— 上次是「只上传」还是「完整部署」，
   * 重试时必须一样，所以模式存在 failure 里。
   */
  const retryLastFailure = () => {
    if (!failure || running) return
    const a = apps.find((x) => x.id === failure.appId)
    if (!a) {
      notify('找不到失败的那个应用了（可能已经被删除）', 'err')
      return
    }
    void doDeploy(a, failure.mode)
  }

  /**
   * 复制失败信息。
   *
   * 只复制一句「部署失败」没有用 —— 真正有用的是失败原因加上最后几行日志，
   * 贴到群里别人才能看出问题在哪。
   */
  const copyFailure = () => {
    if (!failure) return
    const tail = logs
      .slice(-20)
      .map((l) => `${l.ts}  [${l.level}] ${l.text}`)
      .join('\n')
    const text =
      (failure.cancelled ? '部署已取消' : `部署失败：${failure.error}`) + `\n\n最近日志：\n${tail}`
    navigator.clipboard?.writeText(text)
    notify('失败信息已复制到剪贴板', 'ok')
  }

  /** 回滚到远端历史里的上一版（比当前这一版更早的那一版）。 */
  const doRollback = async (a: AppItem) => {
    let versions: JarVersion[]
    try {
      versions = (await API.listJarVersions(a.id)) ?? []
    } catch (e) {
      notify(`读取远端历史版本失败：${errText(e)}`, 'err')
      return
    }
    if (versions.length === 0) {
      notify('远端还没有可回滚的历史版本 —— 每次覆盖 jar 之前会自动备份一份', 'info')
      return
    }
    // 挑「比当前这一版更早的那一版」。
    //
    // 不能简单取「最新的那个不是当前的」—— 那样退到 B 之后再点一次会退到 A，
    // 第三次又弹回 B（往回弹），越点越乱。
    //
    // 版本按**构建时间**排序（备份时 cp -p 保留了原 jar 的修改时间），
    // 所以「更早」= 修改时间更小。
    const cur = versions.find((x) => x.current)
    const v = cur
      ? versions.find((x) => !x.current && x.mtimeUnix < cur.mtimeUnix)
      : // 还没回滚过（当前跑的是新部署的那版）→ 退到历史里最新的一版
        versions.find((x) => !x.current)
    if (!v) {
      notify(
        cur
          ? '已经是最早的一版了，没有更早的版本可以退回去了'
          : '当前跑着的已经是历史里最新的一版，没有更早的版本可以退回去了',
        'info',
      )
      return
    }
    const when = new Date(v.mtimeUnix * 1000).toLocaleString('zh-CN')
    setDialog({
      type: 'confirm',
      title: '回滚到上一版',
      message: `将把远端的 ${a.jarName} 换回 ${when} 备份的版本（${fmtBytes(v.size)}），然后重新启动。`,
      confirmText: '回滚并重启',
      onConfirm: () => void doDeploy(a, 'rollback', v.file),
    })
  }

  // ── 目标相关动作 ──────────────────────────────────────────────────────────  //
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
      // 右键菜单只给「部署此应用」这一项（用户 12-08 定的）。
      // 只上传 / 只重启 / 回滚这些留给「部署」按钮旁边的下拉 ——
      // 右键是"最快的路"，菜单里塞五个反而让人找不到部署。
      if (a) items.push(deployItem(a))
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

  const lastDeploy = lastHistory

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
            aria-label="全局设置"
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
            onDeployMenu={(app, x, y) =>
              setMenu({ x, y, items: deployModeItems(app), align: 'right' })
            }
            onCancel={cancelDeploy}
            onBranchChanged={(appId, branch) => {
              // 详情页的分支徽标改完，把列表里那个应用同步过来 ——
              // 不整表重载（重载会把用户正在看的东西闪一下）。
              setApps((v) => v.map((x) => (x.id === appId ? { ...x, branch } : x)))
              notify(
                branch ? `部署分支已改为「${branch}」` : '已清除分支指定，之后跟着本地当前分支走',
                'ok'
              )
            }}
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
            onOpenRemoteLogs={(app) => setDialog({ type: 'remotelogs', app })}
          />

          <Console
            logs={logs}
            pct={pct}
            phase={phase}
            phaseState={phaseState}
            running={running}
            hasApp={!!selectedApp}
            hasProbe={!!selectedApp?.probeEnabled}
            mode={deployMode}
            branchStep={branchStep}
            probeEnabled={!!selectedApp?.probeEnabled}
            onToggleProbe={toggleProbe}
            startupSource={startupSource}
            startupPort={startupPort}
            durationMs={durationMs}
            startupMs={startupMs}
            onClear={() => setLogs([])}
            focusSearchSignal={logSearchSignal}
            failure={failure}
            buildDiag={buildDiag}
            onDismissDiag={() => setBuildDiag(null)}
            onRetry={retryLastFailure}
            onCopyError={copyFailure}
            onExportLogs={(text) => {
              API.saveLogFile(text)
                .then((path) => {
                  if (path) notify(`日志已导出：${path}`, 'ok')
                })
                .catch((e) => notify(`导出失败：${errText(e)}`, 'err'))
            }}
            onCancel={cancelDeploy}
            onDeploy={() => selectedApp && doDeploy(selectedApp)}
          />
        </main>
      </div>

      <footer className="statusbar">
        <span
          className={
            'status-item ' +
            // 失败时必须是红的 —— 原来只看 running，失败后 running=false
            // 就落到了 status-ok（绿色），文字写着「部署失败」圆点却是绿的。
            // 取消是黄的：既不是成功也不是失败。
            (running
              ? 'status-warn'
              : phaseState === 'failed'
                ? 'status-err'
                : phaseState === 'cancelled'
                  ? 'status-warn'
                  : 'status-ok')
          }
        >
          <span className="phase-dot" style={{ width: 5, height: 5 }} />
          {status}
        </span>
        <span className="spacer" />
        {lastDeploy && (
          <span className="status-item">
            上次部署：{lastDeploy.appName} · {lastDeploy.deployedAt}
          </span>
        )}
        <span className="status-item">v{__APP_VERSION__} · Go + WebView2</span>
      </footer>

      <Toasts items={toasts} onDismiss={dismissToast} />

      {menu && <ContextMenu x={menu.x} y={menu.y} items={menu.items} onClose={() => setMenu(null)} />}

      {/*
        弹窗全部按需加载，Suspense 兜住「chunk 还在路上」的那一瞬间。
        fallback 给 null：弹窗本来就是点开才出现的，
        加载期间多一个「加载中」的框反而碍眼。
      */}
      <Suspense fallback={null}>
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
          <SettingsDialog
            onClose={() => setDialog(null)}
            onSaved={reload}
            onImported={reload}
          />
        )}

        {dialog?.type === 'history' && <HistoryDialog onClose={() => setDialog(null)} />}

        {dialog?.type === 'remotelogs' && (
          <RemoteLogDialog
            app={dialog.app}
            onClose={() => setDialog(null)}
            notify={notify}
          />
        )}

        {dialog?.type === 'rollback' && (
          <RollbackDialog
            app={dialog.app}
            onClose={() => setDialog(null)}
            onPick={(v) => {
              // 关掉版本列表，再弹确认 —— 确认框说清楚要退到哪一版。
              setDialog(null)
              const when = new Date(v.mtimeUnix * 1000).toLocaleString('zh-CN')
              setDialog({
                type: 'confirm',
                title: '回滚到指定版本',
                message: `将把远端的 ${dialog.app.jarName} 换回 ${when} 那一版（${fmtBytes(v.size)}），然后重新启动。`,
                confirmText: '回滚并重启',
                onConfirm: () => void doDeploy(dialog.app, 'rollback', v.file),
              })
            }}
          />
        )}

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
      </Suspense>
    </div>
  )
}

function now(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}
