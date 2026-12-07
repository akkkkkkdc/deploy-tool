import type { AppItem, Selection, Server, Settings } from '../types'
import {
  IconFolderOpen,
  IconLog,
  IconPackage,
  IconRocket,
} from './Icon'

interface Props {
  selection: Selection
  servers: Server[]
  apps: AppItem[]
  settings: Settings
  running: boolean
  onDeploy: (app: AppItem) => void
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
          <button
            className="btn btn-primary btn-lg"
            disabled={p.running}
            onClick={() => p.onDeploy(a)}
            title="Ctrl + D"
          >
            <IconRocket size={15} />
            部署
          </button>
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
