import { useEffect, useState } from 'react'
import { API, errText } from '../api'
import type { AppItem, Server } from '../types'
import { IconCheck, IconFolder } from './Icon'
import Modal from './Modal'

interface Props {
  app?: AppItem
  servers: Server[]
  presetServerId?: number
  onClose: () => void
  onSaved: () => void
}

export default function AppDialog({ app, servers, presetServerId, onClose, onSaved }: Props) {
  const editing = !!app
  const [name, setName] = useState(app?.name ?? '')
  const [jarName, setJarName] = useState(app?.jarName ?? '')
  const [shName, setShName] = useState(app?.shName ?? '')
  const [shPath, setShPath] = useState(app?.shPath ?? '')
  const [scriptArgs, setScriptArgs] = useState(app?.scriptArgs ?? 'restart')
  const [mavenModule, setMavenModule] = useState(app?.mavenModule ?? '')
  const [localPath, setLocalPath] = useState(app?.localProjectPath ?? '')
  const [serverPath, setServerPath] = useState(app?.serverPath ?? '')
  const [probeEnabled, setProbeEnabled] = useState(app?.probeEnabled ?? true)
  const [probeUrl, setProbeUrl] = useState(app?.probeUrl ?? '')
  const [probeLog, setProbeLog] = useState(app?.probeLog ?? '')
  const [probePort, setProbePort] = useState(app?.probePort ? String(app.probePort) : '')
  const [serverId, setServerId] = useState<number>(
    app?.serverId ?? presetServerId ?? servers[0]?.id ?? 0,
  )
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)

  // 新建应用时，用所选服务器的历史路径预填远端部署目录。
  // 一台服务器可以挂多个应用，每个应用的目录可以各自改。
  useEffect(() => {
    if (editing) return
    if (serverPath.trim()) return
    const s = servers.find((x) => x.id === serverId)
    if (s?.serverPath) setServerPath(s.serverPath)
  }, [editing, serverId, servers, serverPath])

  const browse = async () => {
    try {
      const dir = await API.chooseDirectory('选择本地 Maven 项目目录', localPath)
      if (dir) setLocalPath(dir)
    } catch (e) {
      setErr(errText(e))
    }
  }

  const save = async () => {
    setErr('')
    if (!name.trim()) return setErr('应用名称不能为空')
    if (!jarName.trim()) return setErr('Jar 包名不能为空')
    if (!serverId) return setErr('请选择所属服务器')

    setSaving(true)
    try {
      await API.saveApp({
        id: app?.id ?? 0,
        serverId,
        name: name.trim(),
        jarName: jarName.trim(),
        shName: shName.trim(),
        shPath: shPath.trim(),
        scriptArgs: scriptArgs.trim() || 'restart',
        mavenModule: mavenModule.trim(),
        localProjectPath: localPath.trim(),
        serverName: '',
        ip: '',
        port: 22,
        username: '',
        serverPath: serverPath.trim(),
        probeEnabled,
        probeUrl: probeUrl.trim(),
        probeLog: probeLog.trim(),
        probePort: Number(probePort) || 0,
      })
      onSaved()
      onClose()
    } catch (e) {
      setErr(errText(e))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      title={editing ? '编辑应用' : '新增应用'}
      sub={editing ? app?.name : ''}
      onClose={onClose}
      footer={
        <>
          <span className="spacer" />
          <button className="btn" onClick={onClose}>
            取消
          </button>
          <button className="btn btn-primary" onClick={save} disabled={saving}>
            <IconCheck size={14} />
            保存
          </button>
        </>
      }
    >
      <div className="form">
        {err && (
          <div className="notice notice-err">
            <span>{err}</span>
          </div>
        )}

        <div className="form-grid">
          <div className="field">
            <label htmlFor="app-name">应用名称</label>
            <input
              id="app-name"
              className="input"
              value={name}
              placeholder="例如：industry"
              autoFocus
              onChange={(e) => setName(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && save()}
            />
          </div>

          <div className="field">
            <label htmlFor="app-server">所属服务器</label>
            <select
              id="app-server"
              className="select"
              value={serverId}
              onChange={(e) => setServerId(Number(e.target.value))}
            >
              {servers.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}（{s.ip}）
                </option>
              ))}
            </select>
          </div>

          <div className="field">
            <label htmlFor="app-jar">Jar 包名</label>
            <input
              id="app-jar"
              className="input"
              value={jarName}
              placeholder="industry-0.0.1-SNAPSHOT.jar"
              onChange={(e) => setJarName(e.target.value)}
            />
          </div>

          <div className="field">
            <label htmlFor="app-sh">启动脚本（可选）</label>
            <input
              id="app-sh"
              className="input"
              value={shName}
              placeholder="留空则用默认启动（java -jar）"
              onChange={(e) => setShName(e.target.value)}
            />
            <span className="hint">
              留空 = 默认启动：停掉旧进程后 <code>nohup java -jar</code> 后台跑。
              填了脚本名就用你的脚本（工具会执行 <code>sh 脚本名 restart</code>）。
              顶栏「脚本模板」里有一份带说明的参考。
            </span>
          </div>

          <div className="field">
            <label htmlFor="app-args">脚本参数</label>
            <input
              id="app-args"
              className="input"
              value={scriptArgs}
              placeholder="restart"
              onChange={(e) => setScriptArgs(e.target.value)}
            />
            <span className="hint">默认启动方式下这个参数用不上。</span>
          </div>

          <div className="field">
            <label htmlFor="app-shpath">脚本目录（可选）</label>
            <input
              id="app-shpath"
              className="input"
              value={shPath}
              placeholder="留空则用远端部署目录"
              onChange={(e) => setShPath(e.target.value)}
            />
          </div>

          <div className="field span-2">
            <label htmlFor="app-serverpath">远端部署目录</label>
            <input
              id="app-serverpath"
              className="input"
              value={serverPath}
              placeholder="/home/wy/testA"
              onChange={(e) => setServerPath(e.target.value)}
            />
            <span className="hint">
              Jar 会上传到这台服务器的这个目录。一台服务器上的每个应用可以填不同的目录。
            </span>
          </div>

          <div className="field span-2">
            <label htmlFor="app-localpath">本地项目路径</label>
            <div className="input-with-btn">
              <input
                id="app-localpath"
                className="input"
                value={localPath}
                placeholder="包含 pom.xml 的 Maven 工程目录"
                onChange={(e) => setLocalPath(e.target.value)}
              />
              <button className="btn" onClick={browse} title="浏览目录">
                <IconFolder size={14} />
              </button>
            </div>
            <span className="hint">部署前会在这个目录下执行 mvn clean package。</span>
          </div>

          <div className="field span-2">
            <label htmlFor="app-module">Maven 模块（可选）</label>
            <input
              id="app-module"
              className="input"
              value={mavenModule}
              placeholder="多模块项目填子模块名；留空则整包构建"
              onChange={(e) => setMavenModule(e.target.value)}
            />
          </div>

          <div className="field span-2 probe-block">
            <label className="check-row" htmlFor="app-probe">
              <input
                id="app-probe"
                type="checkbox"
                checked={probeEnabled}
                onChange={(e) => setProbeEnabled(e.target.checked)}
              />
              <span>部署后等待应用真正启动（启动探活）</span>
            </label>
            <span className="hint">
              启动脚本跑完不代表应用起来了。开启后会继续探测：最多 5 次、每次间隔
              30 秒，一旦确认起来就立即结束并记录启动耗时；起不来会把远端启动日志
              打印到部署日志里。
            </span>
          </div>

          {probeEnabled && (
            <>
              <div className="field">
                <label htmlFor="app-probe-port">服务端口（可选）</label>
                <input
                  id="app-probe-port"
                  className="input"
                  value={probePort}
                  placeholder="8080"
                  inputMode="numeric"
                  onChange={(e) => setProbePort(e.target.value.replace(/[^\d]/g, ''))}
                />
                <span className="hint">
                  填了就按「这个端口有没有开始监听」判定应用是否就绪。
                  留空则自动找：先看日志里应用自报的端口，再看这个 jar 进程实际持有的端口。
                </span>
              </div>

              <div className="field">
                <label htmlFor="app-probe-url">健康检查 URL（可选）</label>
                <input
                  id="app-probe-url"
                  className="input"
                  value={probeUrl}
                  placeholder="http://127.0.0.1:8080/actuator/health"
                  onChange={(e) => setProbeUrl(e.target.value)}
                />
                <span className="hint">
                  填了就多一路判定：能返回 2xx/3xx 就确认应用真的可用了。
                </span>
              </div>

              <div className="field">
                <label htmlFor="app-probe-log">启动日志文件（可选）</label>
                <input
                  id="app-probe-log"
                  className="input"
                  value={probeLog}
                  placeholder="nohup.out 或 app.log"
                  onChange={(e) => setProbeLog(e.target.value)}
                />
                <span className="hint">
                  留空则自动取远端目录里最近修改的 .log / nohup.out。日志里若写着
                  「Started X in 12.3 seconds」，就能读出应用自己的启动耗时。
                </span>
              </div>
            </>
          )}
        </div>
      </div>
    </Modal>
  )
}
