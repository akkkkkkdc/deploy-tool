import { useEffect, useState } from 'react'
import { API } from '../api'
import { IconCopy } from './Icon'
import Markdown from './Markdown'
import Modal from './Modal'

interface Props {
  /** 当前选中的应用 id —— 用来把 Jar 名、远端目录替进模板。 */
  appId: number
  /** 当前选中的应用名，只做标题展示。 */
  appName: string
  onClose: () => void
}

/**
 * 启动脚本模板弹窗。
 *
 * 模板本体在后端（script_template.md），已知信息（Jar 包名、远端部署目录）
 * 也由后端替好；剩下 {{PORT}} / {{ACTIVE_PROFILE}} / {{OOM_NAME}} 留着，
 * 模板里自带对照表告诉用户填什么。
 */
export default function TemplateDialog({ appId, appName, onClose }: Props) {
  const [text, setText] = useState('')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    API.scriptTemplate(appId)
      .then(setText)
      .catch(() => setText('模板加载失败。'))
  }, [appId])

  useEffect(() => {
    if (!copied) return
    const t = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(t)
  }, [copied])

  const copy = async () => {
    try {
      await navigator.clipboard?.writeText(text)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }

  return (
    <Modal
      title="启动脚本模板"
      sub={appName}
      onClose={onClose}
      wide
      footer={
        <>
          <span className="hint" style={{ margin: 0 }}>
            把模板存成 .sh 传到远端部署目录，再在应用配置里填「启动脚本」的文件名
          </span>
          <span className="spacer" />
          <button className="btn" onClick={onClose}>
            关闭
          </button>
          <button className="btn btn-primary" onClick={copy} disabled={!text}>
            <IconCopy size={13} />
            {copied ? '已复制' : '复制模板'}
          </button>
        </>
      }
    >
      {text ? <Markdown source={text} /> : <div className="log-empty">加载中…</div>}
    </Modal>
  )
}
