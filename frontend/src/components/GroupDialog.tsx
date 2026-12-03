import { useState } from 'react'
import type { Group } from '../types'
import { IconCheck, IconFolder, IconLayers } from './Icon'
import Modal from './Modal'

export type GroupDialogMode = 'create' | 'rename' | 'move'

interface Props {
  mode: GroupDialogMode
  /** rename 模式下被重命名的分组。 */
  group?: Group
  /** move 模式下可选的目标分组。 */
  groups: Group[]
  onClose: () => void
  /** create/rename 传分组名；move 传目标分组名，'' 表示移出分组。 */
  onSubmit: (value: string) => void
}

export default function GroupDialog({ mode, group, groups, onClose, onSubmit }: Props) {
  const [name, setName] = useState(group?.name ?? '')

  if (mode === 'move') {
    return (
      <Modal title="移动到分组" sub={group?.name} onClose={onClose}>
        <div className="form">
          <div className="group-picker">
            <button
              className="group-pick"
              onClick={() => onSubmit('')}
              title="移出所有分组，直接显示在侧边栏根层"
            >
              <IconLayers size={14} />
              <span>不归入任何分组</span>
            </button>
            {groups.map((g) => (
              <button
                key={g.id || g.name}
                className={'group-pick' + (g.name === group?.name ? ' current' : '')}
                onClick={() => onSubmit(g.name)}
              >
                <IconFolder size={14} />
                <span>{g.name}</span>
                <span className="group-pick-count">{g.serverCount}</span>
              </button>
            ))}
          </div>
        </div>
      </Modal>
    )
  }

  const creating = mode === 'create'
  const submit = () => {
    const v = name.trim()
    if (!v) return
    onSubmit(v)
  }

  return (
    <Modal
      title={creating ? '新建分组' : '重命名分组'}
      sub={creating ? '分组相当于一个文件夹，用来归拢服务器' : group?.name}
      onClose={onClose}
      footer={
        <>
          <span className="spacer" />
          <button className="btn" onClick={onClose}>
            取消
          </button>
          <button className="btn btn-primary" onClick={submit} disabled={!name.trim()}>
            <IconCheck size={14} />
            {creating ? '创建' : '保存'}
          </button>
        </>
      }
    >
      <div className="form">
        <div className="form-grid">
          <div className="field span-2">
            <label>分组名称</label>
            <input
              className="input"
              value={name}
              autoFocus
              placeholder="例如：测试环境 / 生产环境"
              onChange={(e) => setName(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && submit()}
            />
            <span className="hint">
              {creating
                ? '创建后可以在侧边栏右键这个分组重命名或删除。'
                : '重命名后，分组下的服务器会一起跟着改名。'}
            </span>
          </div>
        </div>
      </div>
    </Modal>
  )
}
