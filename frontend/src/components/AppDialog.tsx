import { useEffect, useRef, useState } from 'react'
import { API, errText } from '../api'
import type { AppItem, BranchInfo, Server } from '../types'
import { IconCheck, IconFolder, IconRefresh } from './Icon'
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
  const [branch, setBranch] = useState(app?.branch ?? '')
  const [branchInfo, setBranchInfo] = useState<BranchInfo | null>(null)
  const [branchBusy, setBranchBusy] = useState(false)
  const [serverPath, setServerPath] = useState(app?.serverPath ?? '')
  const [probeEnabled, setProbeEnabled] = useState(app?.probeEnabled ?? true)
  const [probePort, setProbePort] = useState(app?.probePort ? String(app.probePort) : '')
  const [probeTimeout, setProbeTimeout] = useState(
    app?.probeTimeoutSec ? String(app.probeTimeoutSec) : '',
  )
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

  // ── 分支 ────────────────────────────────────────────────────────────────────
  //
  // 目录改了才重读分支（防抖 400ms —— 别每敲一个字就开一个 git 进程）。
  // branchReload 是「刷新分支」按钮用的：点一下就重读一次。
  const [branchReload, setBranchReload] = useState(0)
  // manualPath 记着用户手动选分支时对应的目录 —— 换个目录就不算了。
  const manualPath = useRef('')
  const savedPath = app?.localProjectPath ?? ''

  useEffect(() => {
    const p = localPath.trim()
    if (!p) {
      setBranchInfo(null)
      setBranch('')
      return
    }
    let cancelled = false
    const timer = setTimeout(() => {
      setBranchBusy(true)
      API.listBranches(p)
        .then((info) => {
          if (cancelled) return
          setBranchInfo(info)
          setBranch((prev) => {
            const names = (info.branches ?? []).map((b) => b.name)
            // 用户在这个目录里手动选过、而且分支还在 —— 尊重用户的选择
            if (manualPath.current === p && names.includes(prev)) return prev
            // 这个应用本来配了分支、目录也没换 —— 沿用原来的
            const saved = app?.branch ?? ''
            if (!manualPath.current && saved && names.includes(saved) && p === savedPath) {
              return saved
            }
            // 其余情况都回到当前分支；当前分支不在列表里（游离 HEAD、
            // 分支刚被删了）就退到列表第一项 —— 下拉里选不中的值等于没选。
            if (names.includes(info.current)) return info.current
            return names[0] ?? ''
          })
        })
        .catch(() => {
          if (!cancelled) setBranchInfo(null)
        })
        .finally(() => {
          if (!cancelled) setBranchBusy(false)
        })
    }, 400)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [localPath, branchReload, app?.branch, savedPath])

  const branchHint = (() => {
    if (!branchInfo?.isRepo) return ''
    const list = branchInfo.branches ?? []
    if (!list.length) {
      return '这个仓库还没有任何提交，没法按分支打包 —— 将直接用当前工作目录的副本打包。'
    }
    if (!branch) {
      return '不指定分支：把当前工作目录复制一份再打包（含你本地的未提交改动，你的目录一点不动）。'
    }
    if (branch === branchInfo.current) {
      return '当前就在这个分支上：把当前工作目录复制一份再打包（含你本地的未提交改动，你的目录一点不动）。'
    }
    return `先把「${branch}」的已提交内容导出到临时目录再打包 —— 你的工作目录（${branchInfo.current} 分支、未提交改动）完全不受影响。`
  })()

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
        branch: branch.trim(),
        serverName: '',
        ip: '',
        port: 22,
        username: '',
        serverPath: serverPath.trim(),
        probeEnabled,
        // 健康检查 URL / 启动日志文件这两个旧字段界面里不再提供，
        // 但老配置里可能已经有值 —— 原样带回去，别给人悄悄抹掉。
        probeUrl: app?.probeUrl ?? '',
        probeLog: app?.probeLog ?? '',
        probePort: Number(probePort) || 0,
        probeTimeoutSec: Number(probeTimeout) || 0,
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
              placeholder="/opt/demo/app-a"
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

          {localPath.trim() && branchInfo?.isRepo && (
            <div className="field span-2">
              <label htmlFor="app-branch">部署分支</label>
              <div className="input-with-btn">
                <select
                  id="app-branch"
                  className="select"
                  value={branch}
                  disabled={branchBusy || !(branchInfo.branches ?? []).length}
                  onChange={(e) => {
                    manualPath.current = localPath.trim()
                    setBranch(e.target.value)
                  }}
                >
                  {(branchInfo.branches ?? []).map((b) => (
                    <option key={b.name} value={b.name}>
                      {b.name}
                      {b.current ? '（当前分支）' : ''}
                      {b.remote ? '（远程）' : ''}
                    </option>
                  ))}
                </select>
                <button
                  className="btn"
                  onClick={() => setBranchReload((k) => k + 1)}
                  title="刷新分支列表"
                  disabled={branchBusy}
                >
                  <IconRefresh size={14} />
                </button>
              </div>
              <span className="hint">{branchHint}</span>
            </div>
          )}

          {localPath.trim() && branchInfo && !branchInfo.isRepo && (
            <div className="field span-2">
              <label htmlFor="app-branch-none">部署分支</label>
              <input
                id="app-branch-none"
                className="input"
                value="不可选"
                disabled
                readOnly
              />
              <span className="hint">
                {branchInfo.message || '该目录不是 Git 仓库，将直接用当前工作目录的副本打包。'}
              </span>
            </div>
          )}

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
              启动脚本跑完不代表应用起来了。开启后会盯着这个 jar 的服务端口，
              等它真正开始监听才算启动成功；默认最长等 3 分钟，间隔前密后疏
              （2 / 3 / 5 / 8 / 12 秒，之后每 20 秒一次）。起不来会说明还在等什么。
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
                  填了就只认这个端口。留空则自动找 —— 从这个 jar 进程实际监听的端口里认。
                </span>
              </div>

              <div className="field">
                <label htmlFor="app-probe-timeout">探活最长等待（秒）</label>
                <input
                  id="app-probe-timeout"
                  className="input"
                  value={probeTimeout}
                  placeholder="180"
                  inputMode="numeric"
                  onChange={(e) => setProbeTimeout(e.target.value.replace(/[^\d]/g, ''))}
                />
                <span className="hint">
                  留空用默认的 180 秒。启动特别慢的项目（Spring Boot 大工程两分钟很常见）
                  可以调大；日志里已经写明启动失败时会立刻结束，不会干等到超时。
                </span>
              </div>
            </>
          )}
        </div>
      </div>
    </Modal>
  )
}
