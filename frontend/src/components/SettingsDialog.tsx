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
