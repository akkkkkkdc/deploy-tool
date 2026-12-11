import { useState } from 'react'
import type { BuildDiag } from '../types'
import { IconCopy, IconCheck, IconX } from './Icon'

/**
 * 构建失败诊断卡片。
 *
 * Maven 打包失败时，几千行输出里真正的错误就那么几行 ——
 * 光在日志里翻要好几分钟（用户 12-11）。这张卡片把后端提炼好的
 * 「哪一阶段 / 哪个文件第几行 / 这属于哪类问题 / 怎么改」直接摆在眼前。
 *
 * 日志里也留了一份同样的内容（方便复制、导出、搜索），
 * 但卡片是「一眼看完」的那一份。
 */
export default function BuildDiagCard({ diag, onClose }: { diag: BuildDiag; onClose: () => void }) {
  const [copied, setCopied] = useState(false)

  const copyText = () => {
    const lines: string[] = ['构建失败诊断', `阶段：${diag.stageText}`]
    if (diag.errorCount > 0) lines.push(`错误：${diag.errorCount} 个`)
    for (const it of diag.items) {
      const loc = it.line > 0 ? `${it.file}:${it.line}` : it.file
      lines.push(`- ${loc} ${it.msg}`)
      for (const d of it.detail ?? []) lines.push(`    ${d}`)
    }
    for (const f of diag.files) lines.push(`文件：${f.path}（${f.count} 处）`)
    for (const kb of diag.knowledge) {
      lines.push(`知识点：${kb.title}`)
      if (kb.why) lines.push(`    ${kb.why}`)
      for (const h of kb.how ?? []) lines.push(`    - ${h}`)
    }
    for (const h of diag.hints) lines.push(`建议：${h}`)
    navigator.clipboard?.writeText(lines.join('\n'))
    setCopied(true)
    setTimeout(() => setCopied(false), 1500)
  }

  return (
    <div className="diag-card" role="alert">
      <div className="diag-head">
        <span className="diag-title">构建失败诊断</span>
        <span className="diag-stage">{diag.stageText}</span>
        <span className="spacer" />
        <button className="btn btn-sm btn-ghost" onClick={copyText} title="复制整份诊断">
          {copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
          {copied ? '已复制' : '复制诊断'}
        </button>
        <button className="btn btn-sm btn-ghost" onClick={onClose} title="收起这张卡片">
          <IconX size={13} />
        </button>
      </div>

      <div className="diag-body">
        {diag.errorCount > 0 && (
          <div className="diag-stats">
            {diag.errorCount} 个错误
            {diag.files.length > 0 && ` · 集中在 ${diag.files.length} 个文件`}
          </div>
        )}

        {diag.items.length > 0 && (
          <section className="diag-sec">
            <h4>关键错误</h4>
            <ol className="diag-items">
              {diag.items.slice(0, 8).map((it, i) => (
                <li key={i}>
                  <div className="diag-item-head">
                    <span className="diag-item-loc">{it.line > 0 ? `${it.file}:${it.line}` : it.file}</span>
                    <span className="diag-item-msg">{it.msg}</span>
                  </div>
                  {(it.detail ?? []).length > 0 && (
                    <ul className="diag-detail">
                      {(it.detail ?? []).map((d, j) => (
                        <li key={j}>{d}</li>
                      ))}
                    </ul>
                  )}
                </li>
              ))}
            </ol>
            {diag.items.length > 8 && <div className="diag-more">…… 还有 {diag.items.length - 8} 条</div>}
          </section>
        )}

        {diag.files.length > 0 && (
          <section className="diag-sec">
            <h4>涉及文件</h4>
            <ul className="diag-files">
              {diag.files.slice(0, 6).map((f) => (
                <li key={f.path}>
                  <span className="diag-file-name">{f.path.split(/[\\/]/).pop()}</span>
                  <span className="diag-file-path">{f.path}</span>
                  <span className="diag-file-count">{f.count} 处</span>
                </li>
              ))}
            </ul>
          </section>
        )}

        {diag.knowledge.length > 0 && (
          <section className="diag-sec">
            <h4>这是什么毛病 · 怎么办</h4>
            {diag.knowledge.map((kb, i) => (
              <div className="diag-kb" key={i}>
                <div className="diag-kb-title">{kb.title}</div>
                {kb.why && <div className="diag-kb-why">{kb.why}</div>}
                {(kb.how ?? []).length > 0 && (
                  <ul className="diag-kb-how">
                    {(kb.how ?? []).map((h, j) => (
                      <li key={j}>{h}</li>
                    ))}
                  </ul>
                )}
              </div>
            ))}
          </section>
        )}

        {diag.hints.length > 0 && (
          <section className="diag-sec">
            <h4>建议</h4>
            <ul className="diag-hints">
              {diag.hints.map((h, i) => (
                <li key={i}>{h}</li>
              ))}
            </ul>
          </section>
        )}
      </div>
    </div>
  )
}
