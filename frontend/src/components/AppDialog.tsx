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
    if (!shName.trim()) return setErr('启动脚本不能为空')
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
            <label htmlFor="app-sh">启动脚本</label>
            <input
              id="app-sh"
              className="input"
              value={shName}
              placeholder="uu-industry.sh"
              onChange={(e) => setShName(e.target.value)}
            />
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
        </div>
      </div>
    </Modal>
  )
}
