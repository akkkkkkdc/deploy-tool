import { useEffect, useState } from 'react'
import { API, errText } from '../api'
import type { HostKey, Settings } from '../types'
import { IconCheck, IconShield, IconTrash } from './Icon'
import Modal from './Modal'

interface Props {
  onClose: () => void
  onSaved: () => void
  /** 导入配置后要刷新侧边栏（服务器 / 应用可能变了）。 */
  onImported?: () => void
}

export default function SettingsDialog({ onClose, onSaved, onImported }: Props) {
  const [s, setS] = useState<Settings>({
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
  const [keys, setKeys] = useState<HostKey[]>([])
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)
  const [ioMsg, setIoMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [ioBusy, setIoBusy] = useState(false)

  useEffect(() => {
    API.getSettings()
      .then(setSettings)
      .catch((e) => setErr(errText(e)))
    API.listHostKeys()
      .then((v) => setKeys(v ?? []))
      .catch(() => undefined)
  }, [])

  const setSettings = (v: Settings) => setS(v)

  const save = async () => {
    setErr('')
    setSaving(true)
    try {
      await API.saveSettings(s)
      onSaved()
      onClose()
    } catch (e) {
      setErr(errText(e))
    } finally {
      setSaving(false)
    }
  }

  const forget = async (k: HostKey) => {
    try {
      await API.forgetHostKey(k.host, k.port)
      setKeys((prev) => prev.filter((x) => !(x.host === k.host && x.port === k.port)))
    } catch (e) {
      setErr(errText(e))
    }
  }

  /** 导出配置到 JSON 文件。 */
  const doExport = async () => {
    setErr('')
    setIoMsg(null)
    setIoBusy(true)
    try {
      const path = await API.exportConfig()
      if (path) {
        setIoMsg({ ok: true, text: `配置已导出到：${path}` })
      }
    } catch (e) {
      setIoMsg({ ok: false, text: errText(e) })
    } finally {
      setIoBusy(false)
    }
  }

  /** 从 JSON 文件导入配置。 */
  const doImport = async () => {
    setErr('')
    setIoMsg(null)
    setIoBusy(true)
    try {
      const r = await API.importConfig()
      const parts = [
        `新增服务器 ${r.serversAdded} 台、更新 ${r.serversUpdated} 台`,
        `新增应用 ${r.appsAdded} 个、更新 ${r.appsUpdated} 个`,
      ]
      if (r.groupsAdded > 0) parts.push(`新增分组 ${r.groupsAdded} 个`)
      if (r.settingsImported) parts.push('全局设置已导入')
      let text = `导入完成：${parts.join('；')}`
      if (r.missingCredentials.length > 0) {
        text += `。以下服务器还没有密码或私钥，需要逐个补上：${r.missingCredentials.join('、')}`
      }
      for (const w of r.warnings) text += `\n${w}`
      setIoMsg({ ok: true, text })
      onImported?.()
    } catch (e) {
      setIoMsg({ ok: false, text: errText(e) })
    } finally {
      setIoBusy(false)
    }
  }

  return (
    <Modal
      title="全局设置"
      onClose={onClose}
      wide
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

        <div className="notice notice-info">
          <IconShield size={14} />
          <span>
            留空即使用系统环境变量。服务器密码使用 Windows DPAPI
            加密保存在本机，与当前登录账户绑定，不会离开这台电脑。
          </span>
        </div>

        <div className="field">
          <label>JDK 路径</label>
          <input
            className="input"
            value={s.jdkHome}
            placeholder="例如：C:\demo\jdk"
            onChange={(e) => setSettings({ ...s, jdkHome: e.target.value })}
          />
          <span className="hint">需包含 bin\javac；构建时设置 JAVA_HOME。</span>
        </div>

        <div className="field">
          <label>Maven 路径</label>
          <input
            className="input"
            value={s.mavenHome}
            placeholder="例如：D:\Softwares\apache-maven-3.6.3"
            onChange={(e) => setSettings({ ...s, mavenHome: e.target.value })}
          />
          <span className="hint">Maven 安装根目录；留空则调用 PATH 中的 mvn。</span>
        </div>

        <div className="field">
          <label>Maven 本地仓库</label>
          <input
            className="input"
            value={s.mavenRepo}
            placeholder="例如：D:\Softwares\maven-repo"
            onChange={(e) => setSettings({ ...s, mavenRepo: e.target.value })}
          />
        </div>

        <div className="field">
          <label>私有仓库认证</label>
          <input
            className="input"
            type="password"
            value={s.mavenRealm}
            placeholder="用户名:密码（可选）"
            onChange={(e) => setSettings({ ...s, mavenRealm: e.target.value })}
          />
        </div>

        <div className="kv-block">
          <div className="section-title">Maven 构建方式</div>
          <div className="hint" style={{ marginBottom: 8 }}>
            打包是整个部署里最慢的一步。默认保持「每次全量 clean」，
            下面几项按需打开能明显提速，但各有各的适用前提。
          </div>

          <div className="field">
            <label className="check-row" htmlFor="mv-inplace">
              <input
                id="mv-inplace"
                type="checkbox"
                checked={s.buildInPlace}
                onChange={(e) => setSettings({ ...s, buildInPlace: e.target.checked })}
              />
              <span>就地打包（不复制工作目录）</span>
            </label>
            <span className="hint">
              默认开：直接在项目目录里跑 Maven，不复制一份临时副本 ——
              省掉复制几百 MB 的时间，打出来的包跟复制后一模一样
              （含你本地还没提交的改动）。
              <br />
              关掉就退回「复制到临时副本再打包」：不碰你的工作目录，
              不会跟 IDE 抢同一个 target/、也不会把 IDE 刚编出来的 class clean 掉。
              <br />
              选了别的分支时两种都一样 —— 那时候必须导出到临时目录，
              否则打出来的是当前分支的包。
            </span>
          </div>

          <div className="field">
            <label className="check-row" htmlFor="mv-incremental">
              <input
                id="mv-incremental"
                type="checkbox"
                checked={s.mavenIncremental}
                onChange={(e) => setSettings({ ...s, mavenIncremental: e.target.checked })}
              />
              <span>增量构建（跳过 clean）</span>
            </label>
            <span className="hint">
              不删 target/，只重编改过的源码，大项目能省一半以上时间。
              改了 pom.xml 里的构建配置后建议关掉跑一次全量。
            </span>
          </div>

          <div className="field">
            <label className="check-row" htmlFor="mv-batch">
              <input
                id="mv-batch"
                type="checkbox"
                checked={s.mavenBatch}
                onChange={(e) => setSettings({ ...s, mavenBatch: e.target.checked })}
              />
              <span>批处理模式（-B）</span>
            </label>
            <span className="hint">去掉 ANSI 颜色码和进度条，日志干净、传输量小。默认开。</span>
          </div>

          <div className="field">
            <label className="check-row" htmlFor="mv-skiptest">
              <input
                id="mv-skiptest"
                type="checkbox"
                checked={s.mavenSkipTestCompile}
                onChange={(e) => setSettings({ ...s, mavenSkipTestCompile: e.target.checked })}
              />
              <span>连测试源码都不编译（-Dmaven.test.skip）</span>
            </label>
            <span className="hint">
              比默认的 -DskipTests 更彻底。工程里如果用 maven-jar-plugin 产出 test-jar，
              或某个模块只有测试代码，打开会直接构建失败 —— 那种工程别开。
            </span>
          </div>

          <div className="field">
            <label className="check-row" htmlFor="mv-offline">
              <input
                id="mv-offline"
                type="checkbox"
                checked={s.mavenOffline}
                onChange={(e) => setSettings({ ...s, mavenOffline: e.target.checked })}
              />
              <span>离线构建（-o）</span>
            </label>
            <span className="hint">不联网检查依赖更新。快，但本地仓库缺依赖时会直接失败。</span>
          </div>

          <div className="field">
            <label className="check-row" htmlFor="mv-parallel">
              <input
                id="mv-parallel"
                type="checkbox"
                checked={s.mavenParallel}
                onChange={(e) => setSettings({ ...s, mavenParallel: e.target.checked })}
              />
              <span>多模块并行（-T 1C）</span>
            </label>
            <span className="hint">多模块项目明显提速。个别插件不是线程安全的，出问题就关掉。</span>
          </div>
        </div>

        <div className="kv-block" style={{ marginTop: 4 }}>
          <div className="section-title">部署安全网</div>
          <div className="hint" style={{ marginBottom: 8 }}>
            覆盖 jar 之前，工具会先把远端现在这一版备份进
            <span className="mono"> .dt-history/</span>
            目录。下面这个开关决定：部署失败时要不要
            <strong>自动</strong>换回去。
          </div>

          <div className="field">
            <label className="check-row" htmlFor="auto-rollback">
              <input
                id="auto-rollback"
                type="checkbox"
                checked={s.autoRollback}
                onChange={(e) => setSettings({ ...s, autoRollback: e.target.checked })}
              />
              <span>部署失败时自动回滚到备份版本</span>
            </label>
            <span className="hint">
              完整部署 / 只上传失败时（探活起不来、上传的文件校验对不上），
              自动把远端换回覆盖前的那一版并重新启动。默认关。
              <br />
              你主动点「取消」时<strong>不会</strong>回滚 —— 取消的意思是别再动这台机器；
              只重启和手动回滚也不走这条逻辑。
            </span>
          </div>
        </div>

        <div className="kv-block" style={{ marginTop: 4 }}>
          <div className="section-title">配置导入 / 导出</div>
          <div className="hint" style={{ marginBottom: 8 }}>
            把服务器和应用的定义搬到另一台机器。导出文件里没有密码和私钥 ——
            它们用 Windows DPAPI 加密，跟当前登录账户绑定，跨机器解不开。
            导入后按提示逐台补上凭据即可。
          </div>
          <div className="input-row">
            <button className="btn" onClick={doExport} disabled={ioBusy}>
              {ioBusy ? '处理中…' : '导出配置'}
            </button>
            <button className="btn" onClick={doImport} disabled={ioBusy}>
              {ioBusy ? '处理中…' : '导入配置'}
            </button>
          </div>
          {ioMsg && (
            <div
              className={'notice ' + (ioMsg.ok ? 'notice-ok' : 'notice-err')}
              style={{ marginTop: 8 }}
            >
              <span>{ioMsg.text}</span>
            </div>
          )}
        </div>

        <div className="kv-block" style={{ marginTop: 4 }}>
          <div className="section-title">主机密钥</div>
          {keys.length === 0 ? (
            <div className="hint">还没有信任任何主机。首次连接某台服务器时会自动记录它的密钥指纹。</div>
          ) : (
            <table className="table">
              <thead>
                <tr>
                  <th>主机</th>
                  <th>指纹</th>
                  <th>记录时间</th>
                  <th style={{ width: 40 }} />
                </tr>
              </thead>
              <tbody>
                {keys.map((k) => (
                  <tr key={`${k.host}:${k.port}`}>
                    <td className="mono">
                      {k.host}:{k.port}
                    </td>
                    <td className="mono">{k.fingerprint}</td>
                    <td>{k.addedAt}</td>
                    <td>
                      <button
                        className="btn btn-ghost btn-sm btn-icon"
                        title="删除记录（服务器重装后需要重新信任）"
                        onClick={() => forget(k)}
                      >
                        <IconTrash size={13} />
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </Modal>
  )
}
