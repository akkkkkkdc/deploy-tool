import { useEffect, useState } from 'react'
import { API, errText } from '../api'
import type { HostKey, Settings } from '../types'
import { IconCheck, IconShield, IconTrash } from './Icon'
import Modal from './Modal'

interface Props {
  onClose: () => void
  onSaved: () => void
}

export default function SettingsDialog({ onClose, onSaved }: Props) {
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
  })
  const [keys, setKeys] = useState<HostKey[]>([])
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    API.getSettings()
      .then(setSettings)
      .catch((e) => setErr(errText(e)))
    API.listHostKeys()
      .then(setKeys)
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
            placeholder="例如：C:\environments\java"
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
