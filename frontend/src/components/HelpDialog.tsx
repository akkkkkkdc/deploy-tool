import { useEffect, useState } from 'react'
import { API } from '../api'
import Markdown from './Markdown'
import Modal from './Modal'

export default function HelpDialog({ onClose }: { onClose: () => void }) {
  const [text, setText] = useState('')

  useEffect(() => {
    API.helpText().then(setText).catch(() => setText('帮助文档加载失败。'))
  }, [])

  return (
    <Modal title="使用说明" onClose={onClose} wide>
      {text ? <Markdown source={text} /> : <div className="log-empty">加载中…</div>}
    </Modal>
  )
}
