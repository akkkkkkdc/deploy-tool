import { useEffect, useState } from 'react'
import { API, errText } from '../api'
import type { AuthType, Group, Server, ServerAuthInput } from '../types'
import { IconCheck, IconPlug } from './Icon'
import GroupSelect from './GroupSelect'
import Modal from './Modal'

interface Props {
  server?: Server
  groups: Group[]
  onClose: () => void
  onSaved: () => void
  /** 分组列表需要刷新时回调（例如在弹窗里新建了分组）。 */
  onRefresh?: () => void
}

export default function ServerDialog({ server, groups, onClose, onSaved, onRefresh }: Props) {
  const editing = !!server
  const [name, setName] = useState(server?.name ?? '')
  const [ip, setIp] = useState(server?.ip ?? '')
  const [port, setPort] = useState(String(server?.port ?? 22))
  const [username, setUsername] = useState(server?.username ?? 'root')
  const [password, setPassword] = useState('')
  const [group, setGroup] = useState(server?.group ?? '')
  const [remark, setRemark] = useState(server?.remark ?? '')
  const [showPw, setShowPw] = useState(false)
  const [err, setErr] = useState('')
  const [testing, setTesting] = useState(false)
  const [testMsg, setTestMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [saving, setSaving] = useState(false)

  // 认证方式：密码 / 私钥。老服务器（没存 authType）一律当密码。
  const [authType, setAuthType] = useState<AuthType>(
    server?.authType === 'key' ? 'key' : 'password',
  )
  const [privateKey, setPrivateKey] = useState('')
  const [passphrase, setPassphrase] = useState('')

  const portNum = parseInt(port, 10)

  /**
   * 这次要用的凭据。
   *
   * 没填的那一项留空 —— 后端把空值理解成「保持原值不变」，
   * 所以编辑时只要不动输入框，已存的密码 / 私钥不会被清掉。
   */
  const authPayload = (): ServerAuthInput => ({
    password: authType === 'password' ? password : '',
    privateKey: authType === 'key' ? privateKey : '',
    passphrase: authType === 'key' ? passphrase : '',
  })

  /** 从文件里挑一个私钥。浏览器读不了本地路径，走后端。 */
  const pickKey = async () => {
    setErr('')
    try {
      const text = await API.pickPrivateKeyFile()
      if (text) setPrivateKey(text)
    } catch (e) {
      setErr(errText(e))
    }
  }

  // 编辑已有服务器时把已保存的密码回填进输入框（默认掩码）。
  // 旧版 PyQt6 就是这么做的；v2 早先只回填了一个 hasPassword 布尔值，
  // 结果框是空的，点「显示」也看不出任何东西。
  useEffect(() => {
    if (!server?.id) return
    let cancelled = false
    API.getServerPassword(server.id)
      .then((pw) => {
        if (!cancelled && pw) setPassword(pw)
      })
      .catch(() => {
        /* 取不到就留空，让用户手动填 */
      })
    return () => {
      cancelled = true
    }
  }, [server?.id])

  const test = async () => {
    setErr('')
    setTestMsg(null)
    if (!ip.trim() || !username.trim()) {
      setErr('IP 地址和用户名不能为空')
      return
    }
    if (!Number.isFinite(portNum) || portNum < 1 || portNum > 65535) {
      setErr('端口号必须是 1-65535 之间的数字')
      return
    }
    if (authType === 'password' && !password && !server?.hasPassword) {
      setErr('请填写服务器密码')
      return
    }
    if (authType === 'key' && !privateKey.trim() && !server?.hasPrivateKey) {
      setErr('请填写私钥，或点「选择文件」挑一个私钥文件')
      return
    }
    setTesting(true)
    try {
      const r = await API.testConnection(ip.trim(), portNum, username.trim(), authPayload())
      setTestMsg({ ok: r.ok, text: r.message })
    } catch (e) {
      setTestMsg({ ok: false, text: errText(e) })
    } finally {
      setTesting(false)
    }
  }

  const save = async () => {
    setErr('')
    if (!name.trim()) return setErr('服务器名称不能为空')
    if (!ip.trim()) return setErr('IP 地址不能为空')
    if (!username.trim()) return setErr('用户名不能为空')
    if (!Number.isFinite(portNum) || portNum < 1 || portNum > 65535)
      return setErr('端口号必须是 1-65535 之间的数字')
    if (authType === 'password' && !password && !editing)
      return setErr('新增服务器必须填写密码')
    if (authType === 'key' && !privateKey.trim() && !editing)
      return setErr('新增服务器必须填写私钥')

    setSaving(true)
    try {
      await API.saveServer(
        {
          id: server?.id ?? 0,
          name: name.trim(),
          ip: ip.trim(),
          port: portNum,
          username: username.trim(),
          serverPath: server?.serverPath ?? '',
          remark: remark.trim(),
          group: group.trim(),
          hasPassword: server?.hasPassword ?? false,
          authType,
          hasPrivateKey: server?.hasPrivateKey ?? false,
        },
        authType === 'password' ? password : '',
        authPayload(),
      )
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
      title={editing ? '编辑服务器' : '新增服务器'}
      sub={editing ? server?.name : ''}
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={test} disabled={testing}>
            <IconPlug size={13} />
            {testing ? '连接中…' : '测试连接'}
          </button>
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
        {testMsg && (
          <div className={'notice ' + (testMsg.ok ? 'notice-ok' : 'notice-err')}>
            <span>{testMsg.text}</span>
          </div>
        )}

        <div className="form-grid">
          <div className="field">
            <label htmlFor="server-name">服务器名称</label>
            <input
              id="server-name"
              className="input"
              value={name}
              placeholder="例如：测试环境"
              autoFocus
              onChange={(e) => setName(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && save()}
            />
          </div>

          <div className="field">
            <label htmlFor="server-group">分组</label>
            <GroupSelect
              id="server-group"
              value={group}
              groups={groups}
              onChange={setGroup}
              onCreate={(name) => {
                API.createGroup(name)
                  .then(() => onRefresh?.())
                  .catch((e) => setErr(errText(e)))
              }}
            />
            <span className="hint">
              从已有分组里选，或直接新建一个。留空则显示在侧边栏根层。
            </span>
          </div>

          <div className="field">
            <label htmlFor="server-ip">IP 地址</label>
            <input
              id="server-ip"
              className="input"
              value={ip}
              placeholder="192.168.90.16"
              onChange={(e) => setIp(e.target.value)}
            />
          </div>

          <div className="field">
            <label htmlFor="server-port">SSH 端口</label>
            <input
              id="server-port"
              className="input"
              value={port}
              placeholder="22"
              onChange={(e) => setPort(e.target.value)}
            />
          </div>

          <div className="field">
            <label htmlFor="server-user">用户名</label>
            <input
              id="server-user"
              className="input"
              value={username}
              placeholder="root"
              onChange={(e) => setUsername(e.target.value)}
            />
          </div>

          <div className="field">
            <label>认证方式</label>
            {/* 用单选按钮而不是下拉：就两个选项，下拉多一次点击；
                单选按钮还能被键盘 / 读屏直接读到。 */}
            <div className="check-row">
              <label className="check-row" htmlFor="server-auth-password">
                <input
                  id="server-auth-password"
                  type="radio"
                  name="server-auth-type"
                  checked={authType === 'password'}
                  onChange={() => setAuthType('password')}
                />
                <span>密码</span>
              </label>
              <label className="check-row" htmlFor="server-auth-key">
                <input
                  id="server-auth-key"
                  type="radio"
                  name="server-auth-type"
                  checked={authType === 'key'}
                  onChange={() => setAuthType('key')}
                />
                <span>SSH 私钥</span>
              </label>
            </div>
            <span className="hint">
              私钥方式支持 OpenSSH / PKCS#1 / PKCS#8 的 RSA、ECDSA、ED25519。
            </span>
          </div>

          {authType === 'password' ? (
            <div className="field">
              <label htmlFor="server-password">密码</label>
              <div className="input-with-btn">
                <input
                  id="server-password"
                  className="input"
                  type={showPw ? 'text' : 'password'}
                  value={password}
                  placeholder={editing ? '服务器密码' : '服务器密码'}
                  onChange={(e) => setPassword(e.target.value)}
                />
                <button
                  className="btn btn-sm"
                  title={showPw ? '隐藏密码' : '显示密码'}
                  onClick={() => setShowPw((v) => !v)}
                >
                  {showPw ? '隐藏' : '显示'}
                </button>
              </div>
              {editing && (
                <span className="hint">
                  已保存的密码已回填（掩码显示）。留空表示不修改。
                </span>
              )}
            </div>
          ) : (
            <>
              <div className="field span-2">
                <label htmlFor="server-private-key">私钥</label>
                <textarea
                  id="server-private-key"
                  className="input"
                  style={{ height: 132, padding: '8px 9px', lineHeight: 1.5, resize: 'vertical' }}
                  spellCheck={false}
                  value={privateKey}
                  placeholder={
                    '-----BEGIN OPENSSH PRIVATE KEY-----\n（把私钥正文粘在这里，或点下面的「选择文件」）\n-----END OPENSSH PRIVATE KEY-----'
                  }
                  onChange={(e) => setPrivateKey(e.target.value)}
                />
                <div className="input-with-btn">
                  <button className="btn btn-sm" onClick={pickKey} title="从本地选一个私钥文件">
                    选择文件
                  </button>
                  {editing && server?.hasPrivateKey && (
                    <span className="hint">已保存私钥（留空表示不修改）。</span>
                  )}
                </div>
              </div>

              <div className="field">
                <label htmlFor="server-passphrase">私钥口令</label>
                <input
                  id="server-passphrase"
                  className="input"
                  type={showPw ? 'text' : 'password'}
                  value={passphrase}
                  placeholder="私钥没设口令就留空"
                  onChange={(e) => setPassphrase(e.target.value)}
                />
              </div>
            </>
          )}

          <div className="field span-2">
            <label htmlFor="server-remark">备注</label>
            <input
              id="server-remark"
              className="input"
              value={remark}
              placeholder="可选"
              onChange={(e) => setRemark(e.target.value)}
            />
          </div>
        </div>
      </div>
    </Modal>
  )
}
