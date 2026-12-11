import { useEffect, useMemo, useRef, useState } from 'react'
import { filterLogs } from '../lib/logFilter'
import type { BuildDiag, DeployFailure, DeployMode, LogLevel, LogLine } from '../types'
import BuildDiagCard from './BuildDiagCard'
import { IconCheck, IconCopy, IconDownload, IconRefresh, IconSearch, IconStop, IconTrash, IconX } from './Icon'

/** 部署步骤条。 */
const STEPS = [
  { key: 'branch', label: '分支副本' },
  { key: 'maven', label: '打包' },
  { key: 'find_jar', label: '定位' },
  { key: 'upload', label: '上传' },
  { key: 'record', label: '记录' },
  { key: 'verify', label: '校验' },
  { key: 'script', label: '脚本' },
  { key: 'probe', label: '探活', probe: true },
]

/**
 * 每种模式**实际会走哪几步**。
 *
 * 只重启时不该出现「打包 / 定位 / 上传」—— 步骤条上摆着几步根本不会发生的步骤，
 * 用户会以为工具跳过了它们。
 *
 * 「分支副本」更特殊：它只在**本地分支和配置分支不一致**时才走。
 * 那时候由后端推进 branch 阶段、前端把它记下来（见 branchStep），
 * 这一格才出现在步骤条上 —— 不出现的时候它压根不是一步。
 */
const MODE_STEPS: Record<DeployMode, string[]> = {
  full: ['branch', 'maven', 'find_jar', 'upload', 'record', 'verify', 'script', 'probe'],
  upload: ['find_jar', 'upload', 'record', 'verify', 'script', 'probe'],
  restart: ['script', 'probe'],
  rollback: ['upload', 'record', 'verify', 'script', 'probe'],
}

/** 某些模式下同一个步骤槽位干的是别的事，标签要跟着改。 */
const MODE_LABEL: Partial<Record<DeployMode, Record<string, string>>> = {
  rollback: { upload: '回滚' },
}

/**
 * 把后端推来的阶段落到这次流程里真实存在的一步上。
 *
 * 预检（prepare）和建连接（connect）本身不是步骤条上的一格：
 * 不映射的话它们会让整条步骤条变灰（找不到下标）。
 * connect 现在推迟到上传前才发生，所以归到「上传」；只重启模式没有上传，归到第一步。
 */
function phaseStep(phase: string, mode: DeployMode): string {
  const allowed = MODE_STEPS[mode]
  if (allowed.includes(phase)) return phase
  if (phase === 'connect') return allowed.includes('upload') ? 'upload' : allowed[0]
  // prepare / done / failed 之类：归到第一步，步骤条至少有个着落。
  return allowed[0]
}

const PHASE_TEXT: Record<string, string> = {
  prepare: '检查本地环境与配置',
  connect: '建立连接',
  branch: '准备分支副本',
  maven: 'Maven 打包中',
  find_jar: '定位 Jar',
  upload: '上传 Jar',
  record: '生成部署记录',
  verify: '校验远程文件',
  script: '执行启动脚本',
  probe: '等待应用启动',
  done: '部署完成',
  failed: '已结束',
}

/** 把毫秒格式化成「12.3 秒」「2 分 05 秒」这样。 */
export function fmtDuration(ms: number): string {
  if (!ms || ms < 0) return ''
  if (ms < 1000) return `${ms} 毫秒`
  const sec = ms / 1000
  if (sec < 60) return `${sec.toFixed(1)} 秒`
  const min = Math.floor(sec / 60)
  const rest = Math.round(sec % 60)
  return `${min} 分 ${String(rest).padStart(2, '0')} 秒`
}

interface Props {
  logs: LogLine[]
  pct: number
  phase: string
  /** idle 空闲 / running 进行中 / done 已完成 / failed 失败 / cancelled 已取消 */
  phaseState: 'idle' | 'running' | 'done' | 'failed' | 'cancelled'
  running: boolean
  hasApp: boolean
  /** 当前应用是否开了启动探活（决定步骤条要不要显示第 7 步）。 */
  hasProbe: boolean
  /** 本次部署走的哪种模式（决定步骤条上该显示哪几步）。 */
  mode: DeployMode
  /**
   * 本次部署要不要走「分支副本」这一步。
   *
   * 只有本地分支和配置分支不一致时才是 true。
   * 这一格只在这一步真的会发生时才出现在步骤条上 ——
   * 摆着一格不会发生的步骤，用户会以为工具跳过了它。
   */
  branchStep?: boolean
  /** 探活开关的当前状态（控制台右上角那个按钮）。 */
  probeEnabled: boolean
  /** 点击切换当前应用的启动探活开关。 */
  onToggleProbe: () => void
  /**
   * 探活是通过哪一层判定通过的：
   * log = 日志里应用自报的启动完成（最准）/ http = 健康检查 / port = 端口开始监听。
   * 只有 log 这一层能给出真实的启动耗时，另外两层只能说明"它已经起来了"。
   */
  startupSource: string
  /** 探活判定用的端口（0 = 没拿到端口）。 */
  startupPort: number
  /** 本次部署总耗时（毫秒），从点击「部署」算起。 */
  durationMs: number
  /** 本次启动耗时（毫秒），从启动脚本执行完算起。 */
  startupMs: number
  onClear: () => void
  onCancel: () => void
  onDeploy: () => void
  /**
   * Ctrl+F 触发信号：父组件每按一次 Ctrl+F 就加一，
   * 控制台据此把焦点放到搜索框（WebView2 没有浏览器自带的查找栏，
   * 日志搜索框就是这里的"页面内查找"）。
   */
  focusSearchSignal: number
  /** 导出日志：父组件负责弹「另存为」对话框并写文件。 */
  onExportLogs: (text: string) => void
  /** 上一次部署的失败信息（没有失败时为 null）。 */
  failure: DeployFailure | null
  /**
   * 构建失败诊断（后端从 Maven 输出里提炼的）。
   *
   * 有值就渲染一张「构建失败诊断」卡片：哪一阶段、哪个文件第几行、
   * 这属于哪类问题、怎么改 —— 不用在几千行日志里翻。
   */
  buildDiag?: BuildDiag | null
  /** 关掉诊断卡片。 */
  onDismissDiag?: () => void
  /** 失败后重试（按上次的应用与模式再来一遍）。 */
  onRetry: () => void
  /** 复制失败原因 + 最近几行日志。 */
  onCopyError: () => void
}

const RENDER_LIMIT = 900

/**
 * 日志级别过滤项。
 *
 * 「全部」之外按后端的 5 个级别给：info / cmd / ok / warn / err。
 */
const LEVEL_OPTIONS: Array<{ value: LogLevel | 'all'; label: string }> = [
  { value: 'all', label: '全部级别' },
  { value: 'err', label: '仅错误' },
  { value: 'warn', label: '仅警告' },
  { value: 'ok', label: '仅成功' },
  { value: 'cmd', label: '仅命令' },
  { value: 'info', label: '仅信息' },
]

export default function Console(p: Props) {
  const { logs, pct, phase, phaseState, running } = p
  const boxRef = useRef<HTMLDivElement>(null)
  const stickRef = useRef(true)
  /** 当前渲染出来的窗口起点（上翻冻结时用）。 */
  const shownStartRef = useRef(0)
  const searchRef = useRef<HTMLInputElement>(null)

  // 日志搜索与级别过滤。
  const [query, setQuery] = useState('')
  const [level, setLevel] = useState<LogLevel | 'all'>('all')

  /**
   * 渲染窗口的状态。
   *
   * - followTail：窗口是不是还跟着日志尾部走（= 用户停在底部）。
   * - winStart：用户往上翻了以后，窗口起点冻结在 filtered 的第几行。
   *
   * 为什么要记：日志是不断往后追加的，"永远取最后 900 行"意味着每来一条
   * 新日志，整个窗口就整体往后挪一行 —— 用户正在往上翻阅时，内容在眼皮
   * 底下往上跑，刚读到的那行直接滑走了。
   */
  const [followTail, setFollowTail] = useState(true)
  const [winStart, setWinStart] = useState(0)

  // 步骤条只显示这次流程真实会走的步；探活关掉时再去掉最后一步。
  //
  // 「分支副本」只有真的要导分支时才出现（branchStep）。
  const allowed = MODE_STEPS[p.mode] ?? MODE_STEPS.full
  const labels = MODE_LABEL[p.mode]
  const steps = STEPS.filter(
    (s) =>
      allowed.includes(s.key) &&
      (s.key !== 'branch' || p.branchStep === true) &&
      (p.hasProbe || s.key !== 'probe'),
  ).map((s) => (labels?.[s.key] ? { ...s, label: labels[s.key] } : s))

  /**
   * 过滤后的日志。
   *
   * Maven 打包能刷几千行，出了错要在一堆输出里翻 —— 搜索 + 级别过滤
   * 是刚需，不是锦上添花。过滤规则在 lib/logFilter.ts（纯函数，可单独验证）。
   */
  const filtered = useMemo(() => filterLogs(logs, query, level), [logs, query, level])

  /**
   * 渲染窗口：[start, start + RENDER_LIMIT)。
   *
   * - 跟着尾部走（followTail）→ 起点 = 总行数 - 900，永远显示最新的一段；
   * - 用户往上翻了 → 起点冻结在 winStart，新日志进来不改变可见区。
   *
   * 起点必须夹紧：filtered 变短（清空日志、过滤条件变了）时不能越界。
   */
  const total = filtered.length
  const tailStart = Math.max(0, total - RENDER_LIMIT)
  const start = followTail ? tailStart : Math.min(winStart, tailStart)
  const visible = filtered.slice(start, start + RENDER_LIMIT)

  /**
   * 过滤条件（搜索词 / 级别）一变 → 窗口重置。
   *
   * filtered 已经是另一份数据，旧的起点下标对它没有意义，
   * 直接作废、重新跟着尾部走。
   */
  useEffect(() => {
    setWinStart(0)
    setFollowTail(true)
    stickRef.current = true
  }, [query, level])

  // 只有当用户已经在底部时才自动跟随，避免打断向上翻阅
  // （stickRef 是用户真实滚动位置的判定，冻结时不会把用户拽走）。
  // query / level 也进依赖：换了过滤条件之后窗口会重置，这时要重新贴到底部。
  useEffect(() => {
    const el = boxRef.current
    if (el && stickRef.current) {
      el.scrollTop = el.scrollHeight
    }
  }, [filtered.length, followTail, query, level])

  // 记住当前真正显示出来的窗口起点：用户上翻时用它把窗口冻在原处。
  useEffect(() => {
    shownStartRef.current = start
  }, [start])

  // Ctrl+F 来了就把焦点放到搜索框（父组件用自增的信号通知）。
  useEffect(() => {
    if (!p.focusSearchSignal) return
    searchRef.current?.focus()
    searchRef.current?.select()
  }, [p.focusSearchSignal])

  const onScroll = () => {
    const el = boxRef.current
    if (!el) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24
    stickRef.current = atBottom
    // 到底部 → 窗口跟着尾部走；往上翻 → 冻在当前可见区，新日志进来不再顶走内容。
    setFollowTail(atBottom)
    if (!atBottom) setWinStart(shownStartRef.current)
  }

  /** 复制当前显示出来的那些行（没过滤时就是全部）。 */
  const copyAll = () => {
    const text = filtered.map((l) => `${l.ts}  ${l.text}`).join('\n')
    navigator.clipboard?.writeText(text)
  }

  /** 导出成文件：交给父组件弹「另存为」对话框。 */
  const exportAll = () => {
    const head =
      `# 一键部署工具 部署日志\n` +
      `# 导出时间：${new Date().toLocaleString('zh-CN')}\n` +
      `# 共 ${filtered.length} 条\n\n`
    const body = filtered.map((l) => `[${l.level}] ${l.ts}  ${l.text}`).join('\n')
    p.onExportLogs(head + body)
  }

  const filtering = query.trim() !== '' || level !== 'all'

  const stepKey = phaseStep(phase, p.mode)
  const currentIndex = steps.findIndex((s) => s.key === stepKey)

  /**
   * 每一步的状态。
   *
   * 关键点：部署成功之后（phaseState='done'）六步全部保持「已完成」的绿勾，
   * 而不是回到未开始的样子——之前 phase 一变成 done/failed 就找不到下标，
   * 整条步骤条被重置成灰色了。
   */
  const stepState = (i: number): string => {
    if (phaseState === 'done') return 'done'
    if (phaseState === 'failed' || phaseState === 'cancelled') {
      // 出错阶段不在六步之内（例如「建立连接」失败）→ 第一步标红，
      // 至少让用户看到"卡在哪一环"，而不是整条灰着。
      // 取消也走这条：停在用户按下取消的那一步。
      if (currentIndex < 0) return i === 0 ? 'err' : ''
      if (i < currentIndex) return 'done'
      if (i === currentIndex) return 'err'
      return ''
    }
    if (phaseState === 'running') {
      if (currentIndex < 0) return ''
      if (i < currentIndex) return 'done'
      if (i === currentIndex) return 'active'
      return ''
    }
    return ''
  }

  const stateLabel =
    phaseState === 'done'
      ? '部署完成'
      : phaseState === 'cancelled'
        ? '部署已取消'
        : phaseState === 'failed'
          ? `${PHASE_TEXT[phase] ?? '部署'}失败`
          : running
            ? (PHASE_TEXT[phase] ?? '处理中')
            : '空闲'

  return (
    <section className="console">
      <div className="console-head">
        <h2>部署日志</h2>
        <span
          className={
            'phase' +
            (running
              ? ' running'
              : phaseState === 'done'
                ? ' ok'
                : phaseState === 'failed'
                  ? ' err'
                  : phaseState === 'cancelled'
                    ? ' cancelled'
                    : '')
          }
        >
          <span className="phase-dot" />
          {stateLabel}
          {running && <span style={{ color: 'var(--text-3)' }}>{pct}%</span>}
        </span>
        {!running && p.durationMs > 0 && (
          <span className="phase-cost">
            总耗时 {fmtDuration(p.durationMs)}
            {p.startupMs > 0 &&
              (p.startupSource === 'log'
                ? ` · 启动 ${fmtDuration(p.startupMs)}`
                : p.startupSource === 'port' && p.startupPort > 0
                  ? ` · 端口 ${p.startupPort} 已就绪`
                  : ' · 应用已就绪')}
          </span>
        )}
        <span className="spacer" />
        {/* 取消按钮 —— 用户点完部署最想找的就是它（以前定义了但从来没渲染过）。 */}
        <CancelButton running={p.running} onCancel={p.onCancel} />
        {p.failure && !running && (
          <>
            <button
              className="btn btn-sm btn-primary"
              onClick={p.onRetry}
              title={`重新部署 ${p.failure.appName}`}
            >
              <IconRefresh size={13} />
              重试
            </button>
            <button
              className="btn btn-sm btn-ghost"
              onClick={p.onCopyError}
              title="复制失败原因与最近几行日志"
            >
              <IconCopy size={13} />
              复制错误
            </button>
          </>
        )}
        <button
          className={'btn btn-sm probe-toggle' + (p.probeEnabled ? ' on' : '')}
          onClick={p.onToggleProbe}
          disabled={!p.hasApp || running}
          aria-pressed={p.probeEnabled}
          title={
            !p.hasApp
              ? '先选中一个应用才能切换探活'
              : p.probeEnabled
                ? '启动探活已开启：脚本执行完会继续等待应用真正启动。点击关闭'
                : '启动探活已关闭：脚本执行完即视为部署完成。点击开启'
          }
        >
          <span className="probe-dot" />
          探活
        </button>
        <button className="btn btn-sm" onClick={copyAll} disabled={logs.length === 0}>
          <IconCopy size={13} />
          复制
        </button>
        <button
          className="btn btn-sm"
          onClick={exportAll}
          disabled={filtered.length === 0}
          title={`把当前显示的 ${filtered.length} 条日志导出成文本文件`}
        >
          <IconDownload size={13} />
          导出
        </button>
        <button className="btn btn-sm" onClick={p.onClear} disabled={logs.length === 0}>
          <IconTrash size={13} />
          清空
        </button>
      </div>

      {/* 搜索 / 级别过滤 —— 几千行 Maven 输出里翻一条报错全靠它 */}
      <div className="console-toolbar">
        <div className="log-search">
          <IconSearch size={13} />
          <input
            ref={searchRef}
            className="log-search-input"
            type="text"
            value={query}
            placeholder="搜索日志（Ctrl+F）"
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                setQuery('')
                e.stopPropagation()
              }
            }}
          />
          {query !== '' && (
            <button className="log-search-clear" onClick={() => setQuery('')} title="清空搜索">
              <IconX size={12} />
            </button>
          )}
        </div>
        <select
          className="select log-level-select"
          value={level}
          onChange={(e) => setLevel(e.target.value as LogLevel | 'all')}
          title="按日志级别过滤"
        >
          {LEVEL_OPTIONS.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <span className="spacer" />
        <span className="log-count">
          {filtering ? `${filtered.length} / ${logs.length} 条` : `${logs.length} 条`}
        </span>
      </div>

      <div className="steps">
        {steps.map((s, i) => {
          const st = stepState(i)
          return (
            <div className={'step ' + st} key={s.key}>
              <span className="step-node">
                {st === 'done' ? <IconCheck size={11} /> : i + 1}
              </span>
              <span className="step-label">{s.label}</span>
              {i < steps.length - 1 && <span className={'step-line' + (st === 'done' ? ' done' : '')} />}
            </div>
          )
        })}
      </div>

      <div className={'progress'}>
        <div
          className={
            'progress-fill' +
            (phaseState === 'done' ? ' ok' : phaseState === 'failed' ? ' err' : '')
          }
          style={{ width: `${Math.max(0, Math.min(100, pct))}%` }}
        />
      </div>

      {/* 构建失败诊断卡片 —— 打包失败时直接摆在日志上方（用户 12-11）。 */}
      {p.buildDiag && (
        <BuildDiagCard diag={p.buildDiag} onClose={() => p.onDismissDiag?.()} />
      )}

      <div className="log" ref={boxRef} onScroll={onScroll} role="log" aria-label="部署日志">
        {visible.length === 0 ? (
          logs.length === 0 ? (
            <div className="log-empty">
              选中一个应用并点击「部署」
              <br />
              这里会实时显示每一步的输出
            </div>
          ) : (
            <div className="log-empty">没有匹配的日志 —— 换个关键词或把级别过滤调成「全部级别」</div>
          )
        ) : (
          visible.map((l) => (
            <div className={'log-row log-' + l.level} key={l.id}>
              <span className="log-ts">{l.ts}</span>
              <span className="log-text">{l.text}</span>
            </div>
          ))
        )}
      </div>
    </section>
  )
}

/** 取消按钮单独放这里，避免 Console 过度膨胀。 */
export function CancelButton({ running, onCancel }: { running: boolean; onCancel: () => void }) {
  if (!running) return null
  return (
    <button className="btn btn-danger" onClick={onCancel}>
      <IconStop size={13} />
      取消
    </button>
  )
}

export function ClearIcon() {
  return <IconX size={12} />
}
