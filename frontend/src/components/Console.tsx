import { useEffect, useRef } from 'react'
import type { LogLine } from '../types'
import { IconCheck, IconCopy, IconStop, IconTrash, IconX } from './Icon'

/** 部署步骤条。 */
const STEPS = [
  { key: 'maven', label: '打包' },
  { key: 'find_jar', label: '定位' },
  { key: 'upload', label: '上传' },
  { key: 'record', label: '记录' },
  { key: 'verify', label: '校验' },
  { key: 'script', label: '脚本' },
  { key: 'probe', label: '探活', probe: true },
]

const PHASE_TEXT: Record<string, string> = {
  prepare: '检查本地环境与配置',
  connect: '建立连接',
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
  /** idle 空闲 / running 进行中 / done 已完成 / failed 失败 */
  phaseState: 'idle' | 'running' | 'done' | 'failed'
  running: boolean
  hasApp: boolean
  /** 当前应用是否开了启动探活（决定步骤条要不要显示第 7 步）。 */
  hasProbe: boolean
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
}

const RENDER_LIMIT = 900

export default function Console(p: Props) {
  const { logs, pct, phase, phaseState, running } = p
  const boxRef = useRef<HTMLDivElement>(null)
  const stickRef = useRef(true)

  // 探活是可选步骤：应用里关掉探活时，步骤条就不该出现第 7 步。
  const steps = p.hasProbe ? STEPS : STEPS.filter((s) => !('probe' in s) || !s.probe)

  // 只有当用户已经在底部时才自动跟随，避免打断向上翻阅
  useEffect(() => {
    const el = boxRef.current
    if (el && stickRef.current) {
      el.scrollTop = el.scrollHeight
    }
  }, [logs])

  const onScroll = () => {
    const el = boxRef.current
    if (!el) return
    stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24
  }

  const copyAll = () => {
    const text = logs.map((l) => `${l.ts}  ${l.text}`).join('\n')
    navigator.clipboard?.writeText(text)
  }

  const visible = logs.length > RENDER_LIMIT ? logs.slice(-RENDER_LIMIT) : logs

  const currentIndex = steps.findIndex((s) => s.key === phase)

  /**
   * 每一步的状态。
   *
   * 关键点：部署成功之后（phaseState='done'）六步全部保持「已完成」的绿勾，
   * 而不是回到未开始的样子——之前 phase 一变成 done/failed 就找不到下标，
   * 整条步骤条被重置成灰色了。
   */
  const stepState = (i: number): string => {
    if (phaseState === 'done') return 'done'
    if (phaseState === 'failed') {
      // 出错阶段不在六步之内（例如「建立连接」失败）→ 第一步标红，
      // 至少让用户看到"卡在哪一环"，而不是整条灰着。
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
            (running ? ' running' : phaseState === 'done' ? ' ok' : phaseState === 'failed' ? ' err' : '')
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
        <button className="btn btn-sm" onClick={p.onClear} disabled={logs.length === 0}>
          <IconTrash size={13} />
          清空
        </button>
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

      <div className="log" ref={boxRef} onScroll={onScroll}>
        {visible.length === 0 ? (
          <div className="log-empty">
            选中一个应用并点击「部署」
            <br />
            这里会实时显示每一步的输出
          </div>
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
