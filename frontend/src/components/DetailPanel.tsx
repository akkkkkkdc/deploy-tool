import { useEffect, useRef, useState } from 'react'
import { API, errText } from '../api'
import type {
  AppItem,
  BranchInfo,
  PortCheck,
  RemoteFacts,
  RemoteProcessStatus,
  Selection,
  Server,
  Settings,
} from '../types'
import {
  IconBranch,
  IconCheck,
  IconChevron,
  IconFolderOpen,
  IconInfo,
  IconLog,
  IconPackage,
  IconRefresh,
  IconRocket,
  IconStop,
} from './Icon'
import ContextMenu, { type MenuItem } from './ContextMenu'

interface Props {
  selection: Selection
  servers: Server[]
  apps: AppItem[]
  settings: Settings
  running: boolean
  onDeploy: (app: AppItem) => void
  /** 打开「其它部署方式」菜单（只上传 / 只重启 / 回滚）。 */
  onDeployMenu?: (app: AppItem, x: number, y: number) => void
  /** 取消正在进行的部署。 */
  onCancel?: () => void
  /** 改了部署分支 —— 父组件要把列表里那个应用同步过来。 */
  onBranchChanged?: (appId: number, branch: string) => void
  onReveal: (path: string) => void
  onSelect: (s: Selection) => void
  /** 打开远端日志浏览器。 */
  onOpenRemoteLogs: (app: AppItem) => void
}

function PathCell({
  value,
  onReveal,
  mono = true,
}: {
  value: string
  onReveal: (p: string) => void
  mono?: boolean
}) {
  if (!value) {
    return <span className="muted">未设置</span>
  }
  return (
    <span className="path-cell">
      <span className={mono ? 'mono' : undefined} title={value}>
        {value}
      </span>
      <button
        className="btn btn-sm btn-icon"
        title={`在文件资源管理器中打开：${value}`}
        aria-label="打开所在文件夹"
        onClick={() => onReveal(value)}
      >
        <IconFolderOpen size={13} />
      </button>
    </span>
  )
}

/**
 * 「线上进程」状态行。
 *
 * 不部署的时候也能知道线上那个 jar 进程还活着没有 ——
 * 连上去查一次：先看部署目录里的 pid 文件，没有就按 jar 名扫进程
 * （工具自带的启动脚本模板就是按端口找进程的，很多部署目录里根本没有 pid 文件）。
 *
 * 单独拎成一个组件：它有自己的状态（查一次才知道），
 * 而 DetailPanel 里有多处提前 return，hook 必须在那些 return 之前调 ——
 * 放在子组件里就没这个约束了。
 */
function ProcessRow({ app }: { app: AppItem }) {
  const [st, setSt] = useState<RemoteProcessStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const check = async () => {
    setBusy(true)
    setErr('')
    try {
      setSt(await API.remoteStatus(app.id))
    } catch (e) {
      setErr(errText(e))
      setSt(null)
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <dt>线上进程</dt>
      <dd>
        <span className="proc-state">
          {st ? (
            st.alive ? (
              <>
                <span className="proc-dot on" />
                运行中
                {st.pid > 0 && <span className="mono"> PID {st.pid}</span>}
                {st.ports?.length > 0 && (
                  <span className="muted"> · 监听 {(st.ports ?? []).join(', ')}</span>
                )}
                {st.source && <span className="muted"> · 依据 {st.source}</span>}
              </>
            ) : (
              <>
                <span className="proc-dot off" />
                未运行
                <span className="muted"> · {st.note}</span>
              </>
            )
          ) : err ? (
            <span className="muted">查不到：{err}</span>
          ) : (
            <span className="muted">未查询</span>
          )}
          <button
            className="btn btn-sm btn-icon"
            onClick={() => void check()}
            disabled={busy}
            title="连到服务器上查一下这个应用还活着没有"
            aria-label="查询线上进程状态"
          >
            <IconRefresh size={13} />
          </button>
        </span>
      </dd>
    </>
  )
}

/**
 * 小仪表：一条细横条 + 数值。
 *
 * 用户 12-08 提的：「其他指标能不能用小的图形化展示」。
 * 原来那一行是纯文字（核数 / 负载 / 内存 / 磁盘 / Java 版本挤在一行），
 * 看不出哪个高哪个低 —— 现在每个指标一条小条，
 * 一眼扫过去就知道内存快满了、磁盘还剩多少。
 */
function Meter({
  label,
  percent,
  value,
  title,
}: {
  label: string
  percent: number
  value: string
  title?: string
}) {
  const p = Math.max(0, Math.min(100, Math.round(percent)))
  // 75% 开始变黄，90% 变红 —— 跟部署前体检的阈值一致。
  const level = p >= 90 ? 'danger' : p >= 75 ? 'warn' : 'ok'
  return (
    <span className="meter" title={title ?? `${label} ${p}%`}>
      <span className="meter-label">{label}</span>
      <span className={'meter-track meter-' + level}>
        <span className="meter-fill" style={{ width: p + '%' }} />
      </span>
      <span className="meter-val">{value}</span>
    </span>
  )
}

/**
 * 「远端实况」状态行。
 *
 * 一次 SSH 往返拿回 CPU / 内存 / 磁盘 / Java 版本。
 *
 * 为什么值得单独一行：部署失败最常见的两条原因是「磁盘满了」和
 * 「端口被别人占了」，而这两个在部署**之前**就能看出来。
 * Spug 的监控中心、FinalShell 的服务器面板都有这一块。
 *
 * 手动点一下查一次 —— 不轮询（跟「线上进程」一个规矩）。
 */
function FactsRow({ app }: { app: AppItem }) {
  const [st, setSt] = useState<RemoteFacts | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const check = async () => {
    setBusy(true)
    setErr('')
    try {
      setSt(await API.remoteFacts(app.id))
    } catch (e) {
      setErr(errText(e))
      setSt(null)
    } finally {
      setBusy(false)
    }
  }

  const notes = st?.notes ?? []

  // 负载是「每个核的排队任务数」，要除以核数才是百分比。
  const cores = st?.cores ?? 0
  const load1 = Number.parseFloat((st?.loadAvg ?? '').trim().split(/\s+/)[0] ?? '')
  const loadPct = cores > 0 && Number.isFinite(load1) ? (load1 / cores) * 100 : 0

  // 刷新按钮放在仪表组**里面**（而不是外面）——
  // 窄窗口下仪表组自己会换行，按钮跟着最后一组仪表走，
  // 不会孤零零掉到第三行去。
  const refreshBtn = (
    <button
      className="btn btn-sm btn-icon facts-refresh"
      onClick={() => void check()}
      disabled={busy}
      title="连到服务器上看一眼 CPU / 内存 / 磁盘 / Java 版本"
      aria-label="查询远端实况"
    >
      <IconRefresh size={13} />
    </button>
  )

  return (
    <>
      <dt>远端实况</dt>
      <dd className="kv-wrap">
        {st ? (
          <div className="meters">
            {cores > 0 && (
              <Meter
                label="CPU"
                percent={loadPct}
                value={`${cores} 核 · 负载 ${st.loadAvg}`}
                title={`${cores} 核，负载 ${st.loadAvg}（约 ${Math.round(loadPct)}%）`}
              />
            )}
            {st.memTotalMb > 0 && (
              <Meter
                label="内存"
                percent={st.memPercent}
                value={`${st.memUsedMb}/${st.memTotalMb} MB`}
                title={`已用 ${st.memPercent}%`}
              />
            )}
            {st.diskTotalMb > 0 && (
              <Meter
                label="磁盘"
                percent={st.diskPercent}
                value={`剩 ${st.diskFreeMb} MB`}
                title={`已用 ${st.diskPercent}%，剩余 ${st.diskFreeMb} MB`}
              />
            )}
            {st.javaVersion && <span className="meter-java mono">{st.javaVersion}</span>}
            {refreshBtn}
          </div>
        ) : (
          <>
            {err ? <span className="muted">查不到：{err}</span> : <span className="muted">未查询</span>}
            {refreshBtn}
          </>
        )}
        {notes.length > 0 && <div className="facts-notes">{notes.join('；')}</div>}
      </dd>
    </>
  )
}

/**
 * 「部署分支」选择器 —— 标题正下方，永远一眼可见。
 *
 * 三次返工才做对（用户 12-08 09:42 / 10:10 / 11:57）：
 *   1. 第一版放在「本地构建」区 —— 位置在下半截，被日志面板挡住看不见；
 *   2. 第二版做成只读徽标，点开只能查 —— 用户要的是**能选分支**；
 *   3. 第三版还要**默认就显示当前分支名**，不显示「跟随当前分支」这种
 *      要点开才知道的写法。
 *
 * 现在长这样：
 *   部署分支  [⎇ shuangdi-v8-dev ▾]
 * 点开 → 本地分支列表，选一个就存进去（不用去「编辑应用」弹窗里翻）。
 *
 * 显示规则：
 *   - 应用配了分支 → 显示配的那个；
 *   - 没配 → 显示**本地当前分支**（跟随当前分支，生效的就是它）。
 */
function BranchPicker({ app, onBranchChanged }: { app: AppItem; onBranchChanged?: (appId: number, branch: string) => void }) {
  const [info, setInfo] = useState<BranchInfo | null>(null)
  const [busy, setBusy] = useState(false)
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [err, setErr] = useState('')
  const chipRef = useRef<HTMLButtonElement | null>(null)

  // 换应用 / 换本地路径就重读一次分支列表。
  useEffect(() => {
    const p = (app.localProjectPath ?? '').trim()
    if (!p) {
      setInfo(null)
      return
    }
    let cancelled = false
    setBusy(true)
    API.listBranches(p)
      .then((i) => {
        if (!cancelled) setInfo(i)
      })
      .catch(() => {
        if (!cancelled) setInfo(null)
      })
      .finally(() => {
        if (!cancelled) setBusy(false)
      })
    return () => {
      cancelled = true
    }
  }, [app.id, app.localProjectPath])

  // reload 重读一次本地分支。
  //
  // 打开菜单的时候一定要重读一遍：用户可能刚在 IDE 里切了分支，
  // 界面上还挂着上一次读到的「当前分支」—— 选错分支上线是很疼的事。
  const reload = async () => {
    const p = (app.localProjectPath ?? '').trim()
    if (!p) {
      setInfo(null)
      return
    }
    setBusy(true)
    try {
      setInfo(await API.listBranches(p))
    } catch {
      setInfo(null)
    } finally {
      setBusy(false)
    }
  }

  const list = info?.branches ?? []
  const current = info?.current ?? ''
  // 没配分支时，生效的就是本地当前分支 —— 直接显示它，别写「跟随当前分支」。
  const effective = app.branch || current || ''
  // 配的分支和本地当前不是一个 —— 变黄，部署前会再问一遍。
  const differs = !!app.branch && !!current && app.branch !== current

  const pick = async (branch: string) => {
    setErr('')
    try {
      await API.setAppBranch(app.id, branch)
      onBranchChanged?.(app.id, branch)
    } catch (e) {
      setErr(errText(e))
    }
  }

  const items: MenuItem[] = list.map((b) => ({
    label:
      b.name +
      (b.current ? '（当前分支）' : '') +
      (b.remote ? '（远程）' : ''),
    // 选中项左边一个对勾图标就够了 —— 再加个「✓」文字是重复的。
    icon: effective === b.name ? <IconCheck size={13} /> : undefined,
    onClick: () => void pick(b.name),
  }))
  if (items.length === 0) {
    // 读不到分支也要有话说 —— 空菜单等于"点了没反应"。
    items.push({
      label: busy ? '正在读本地分支…' : info?.message || '本地读不到分支（项目目录不是 Git 仓库？）',
      icon: <IconInfo size={13} />,
      onClick: () => undefined,
    })
  }
  if (app.branch) {
    // 已经指定了分支 —— 得留一条"取消指定"的路，
    // 否则一旦选过就再也回不到"跟着本地当前分支走"的状态。
    if (items.length > 0) {
      items.push({ label: '', divider: true, onClick: () => undefined })
    }
    items.push({
      // 措辞上刻意避开「跟随当前分支」—— 用户明确说过不要这五个字。
      // 这里说的是一个**动作**：清掉指定，改用本地当前分支。
      label: '清除指定，改用本地当前分支',
      icon: <IconInfo size={13} />,
      onClick: () => void pick(''),
    })
  }

  return (
    <div className="branch-chip-row">
      <span className="branch-chip-label">部署分支</span>
      <button
        ref={chipRef}
        className={'branch-chip' + (differs ? ' warn' : '')}
        onClick={(e) => {
          const r = e.currentTarget.getBoundingClientRect()
          const open = menu === null
          // 已经开着就收起来 —— 再点一下同一个按钮，得是"关掉"，
          // 不能是"关了又开"（那看起来就跟点了没反应一样）。
          setMenu(open ? { x: r.left, y: r.bottom + 4 } : null)
          // 打开的时候重读一次分支列表：用户可能刚在 IDE 里切了分支，
          // 界面还挂着上一次读到的「当前分支」就选，容易选错。
          if (open) void reload()
        }}
        title={
          differs
            ? `本地当前在「${current}」分支上，和这里选的不一样 —— 部署时会先问一遍`
            : '点一下选择打包时用的分支'
        }
        // 故意**不写** aria-haspopup="menu"：
        // 带了这个属性，WebView2 会把这个按钮当成「弹出按钮」暴露给 UIA ——
        // 只给 ExpandCollapse，不再给 InvokePattern，
        // 屏幕阅读器和自动化按不动它（真机核对时就是这么抓到的）。
        // 旁边的部署下拉按钮也是同样写法，保持一致。
        aria-label="选择部署分支"
      >
        <IconBranch size={12} />
        {effective || '未指定'}
        <IconChevron size={11} className="chev" />
      </button>
      {err && <span className="branch-warn">{err}</span>}
      {menu && (
        <ContextMenu
          x={menu.x}
          y={menu.y}
          items={items}
          onClose={() => setMenu(null)}
          anchorRef={chipRef}
        />
      )}
    </div>
  )
}

/**
 * 「端口占用」状态行。
 *
 * 端口被别的进程占了 → 应用起不来 → 又是一轮"部署失败"。
 * 部署之前查一次，能省掉整轮试错。
 */
function PortRow({ app }: { app: AppItem }) {
  const [st, setSt] = useState<PortCheck | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const port = app.probePort

  const check = async () => {
    setBusy(true)
    setErr('')
    try {
      setSt(await API.remotePortCheck(app.id, port))
    } catch (e) {
      setErr(errText(e))
      setSt(null)
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <dt>端口占用</dt>
      <dd className="kv-wrap">
        <span className="proc-state">
          {st ? (
            st.inUse ? (
              <>
                <span className="proc-dot warn" />
                已被占用
                {st.listener && <span className="muted"> · {st.listener}</span>}
              </>
            ) : (
              <>
                <span className="proc-dot on" />
                空闲
                {st.source && <span className="muted"> · 依据 {st.source}</span>}
              </>
            )
          ) : err ? (
            <span className="muted">查不到：{err}</span>
          ) : (
            <span className="muted">未查询</span>
          )}
          <button
            className="btn btn-sm btn-icon"
            onClick={() => void check()}
            disabled={busy}
            title={`查一下远端的 ${port} 端口有没有被占用`}
            aria-label="查询端口占用"
          >
            <IconRefresh size={13} />
          </button>
        </span>
        {st?.note && <div className="facts-notes">{st.note}</div>}
      </dd>
    </>
  )
}

export default function DetailPanel(p: Props) {
  const { selection, servers, apps, settings } = p

  if (!selection) {
    return (
      <section className="detail">
        <div className="detail-head">
          <div className="detail-title">
            <h1>未选择任何项</h1>
            <div className="sub">从左侧选择一台服务器或一个应用查看详情</div>
          </div>
        </div>
      </section>
    )
  }

  if (selection.kind === 'server') {
    const s = servers.find((x) => x.id === selection.id)
    if (!s) return null
    const own = apps.filter((a) => a.serverId === s.id)
    return (
      <section className="detail">
        <div className="detail-head">
          <div className="detail-title">
            <h1>{s.name}</h1>
            <div className="sub">
              {s.username}@{s.ip}:{s.port}
              {s.group ? ` · ${s.group}` : ''}
            </div>
          </div>
          <div className="detail-actions">
            <span className="badge badge-muted">{own.length} 个应用</span>
          </div>
        </div>

        <div className="kv-block">
          <div className="section-title">连接</div>
          <dl className="kv">
            <dt>IP 地址</dt>
            <dd className="mono">{s.ip}</dd>
            <dt>SSH 端口</dt>
            <dd className="mono">{s.port}</dd>
            <dt>用户名</dt>
            <dd>{s.username}</dd>
            <dt>密码</dt>
            <dd>{s.hasPassword ? '已保存' : <span className="muted">未设置</span>}</dd>
          </dl>
        </div>

        <div className="kv-block">
          <div className="section-title">部署路径</div>
          <dl className="kv">
            <dt>分组</dt>
            <dd>{s.group || <span className="muted">未分组</span>}</dd>
            <dt>备注</dt>
            <dd>{s.remark || <span className="muted">—</span>}</dd>
          </dl>
          <div className="notice notice-info" style={{ marginTop: 10 }}>
            <span>
              远端部署目录属于「应用」而不是服务器：一台服务器可以挂多个应用，各自部署到不同目录。
            </span>
          </div>
        </div>

        {own.length > 0 && (
          <div className="kv-block">
            <div className="section-title">应用</div>
            <div className="mini-list">
              {own.map((a) => (
                <button
                  key={a.id}
                  className="mini-row"
                  onClick={() => p.onSelect({ kind: 'app', id: a.id })}
                >
                  <IconPackage size={13} />
                  <span className="name">{a.name}</span>
                  <span className="jar">{a.jarName}</span>
                </button>
              ))}
            </div>
          </div>
        )}
      </section>
    )
  }

  const a = apps.find((x) => x.id === selection.id)
  if (!a) return null
  const server = servers.find((s) => s.id === a.serverId)
  // 脚本目录留空时，脚本与 Jar 放在同一个远端部署目录里
  const scriptDir = a.shPath

  return (
    <section className="detail">
      <div className="detail-head">
        <div className="detail-title">
          <h1>{a.name}</h1>
          <div className="sub">{a.jarName}</div>
          {/* 部署分支放标题正下方 —— 放「本地构建」区会被日志面板挡住看不见。 */}
          <BranchPicker app={a} onBranchChanged={p.onBranchChanged} />
        </div>
        <div className="detail-actions">
          <button
            className="btn btn-ghost"
            disabled={p.running}
            onClick={() => p.onOpenRemoteLogs(a)}
            title="直接看远端 logs/ 目录下的日志（错误日志、成功日志）"
          >
            <IconLog size={14} />
            远端日志
          </button>
          {/* 部署中：部署键旁边冒出一个红色的「取消」——
              用户刚点完部署，眼睛就在这儿，不用满屏找。 */}
          {p.running && p.onCancel && (
            <button
              className="btn btn-danger btn-lg"
              onClick={() => p.onCancel?.()}
              title="取消正在进行的部署（不会自动回滚线上）"
            >
              <IconStop size={15} />
              取消
            </button>
          )}
          {/* 部署按钮 + 下拉箭头：默认就是标准部署，另外三种方式收在箭头里。 */}
          <div className="deploy-split">
            <button
              className="btn btn-primary btn-lg"
              disabled={p.running}
              onClick={() => p.onDeploy(a)}
              title="Ctrl + D（重新打包 + 上传 + 重启）"
            >
              <IconRocket size={15} />
              部署
            </button>
            <button
              className="btn btn-primary btn-lg deploy-caret"
              disabled={p.running}
              onClick={(e) => {
                const r = e.currentTarget.getBoundingClientRect()
                // 传右边缘：菜单往左展开，不会贴着窗口右边被挤窄。
                p.onDeployMenu?.(a, r.right, r.bottom)
              }}
              title="其它部署方式：只上传 / 只重启 / 回滚"
              aria-label="其它部署方式"
            >
              <IconChevron size={13} />
            </button>
          </div>
        </div>
      </div>

      <div className="kv-block">
        <div className="section-title">部署目标</div>
        <dl className="kv">
          <dt>服务器</dt>
          <dd>{a.serverName}</dd>
          <dt>地址</dt>
          <dd className="mono">
            {a.username}@{a.ip}:{a.port}
          </dd>
          <dt>远端部署目录</dt>
          <dd className="mono">{a.serverPath || <span className="muted">未设置</span>}</dd>
          <ProcessRow app={a} />
          <FactsRow app={a} />
          {a.probePort > 0 && <PortRow app={a} />}
          <dt>启动脚本</dt>
          <dd className="mono">
            {a.shName} {a.scriptArgs}
          </dd>
          <dt>脚本目录</dt>
          <dd className="mono">{scriptDir || <span className="muted">同远端部署目录</span>}</dd>
          <dt>启动探活</dt>
          <dd>
            {a.probeEnabled ? (
              <span className="muted">
                {`已开启（最长等 ${a.probeTimeoutSec > 0 ? a.probeTimeoutSec : 180} 秒，间隔前密后疏）` +
                  (a.probePort > 0 ? ` · 服务端口 ${a.probePort}` : '') +
                  ' · 等这个 jar 的端口开始监听'}
              </span>
            ) : (
              <span className="muted">未开启</span>
            )}
          </dd>
        </dl>
      </div>

      <div className="kv-block">
        <div className="section-title">本地构建</div>
        <dl className="kv">
          <dt>项目路径</dt>
          <dd>
            <PathCell value={a.localProjectPath} onReveal={p.onReveal} />
          </dd>
          <dt>Maven 模块</dt>
          <dd className="mono">{a.mavenModule || <span className="muted">整包构建</span>}</dd>
        </dl>
      </div>

      <div className="kv-block">
        <div className="section-title">构建环境</div>
        <dl className="kv">
          <dt>JDK</dt>
          <dd className="mono">{settings.jdkHome || <span className="muted">使用系统环境</span>}</dd>
          <dt>Maven</dt>
          <dd className="mono">{settings.mavenHome || <span className="muted">使用系统环境</span>}</dd>
          <dt>本地仓库</dt>
          <dd className="mono">{settings.mavenRepo || <span className="muted">默认</span>}</dd>
        </dl>
      </div>

      {server && (
        <div className="kv-block">
          <div className="section-title">服务器</div>
          <dl className="kv">
            <dt>名称</dt>
            <dd>{server.name}</dd>
            <dt>地址</dt>
            <dd className="mono">
              {server.username}@{server.ip}:{server.port}
            </dd>
          </dl>
        </div>
      )}
    </section>
  )
}
