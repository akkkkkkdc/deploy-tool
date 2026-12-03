import { IconAlert } from './Icon'
import Modal from './Modal'

interface Props {
  title: string
  message: string
  danger?: boolean
  confirmText?: string
  onConfirm: () => void
  onClose: () => void
}

export default function ConfirmDialog(p: Props) {
  return (
    <Modal
      title={p.title}
      onClose={p.onClose}
      footer={
        <>
          <span className="spacer" />
          <button className="btn" onClick={p.onClose}>
            取消
          </button>
          <button
            className={'btn ' + (p.danger ? 'btn-danger' : 'btn-primary')}
            onClick={() => {
              p.onConfirm()
              p.onClose()
            }}
          >
            {p.confirmText ?? '确定'}
          </button>
        </>
      }
    >
      <div className={'notice ' + (p.danger ? 'notice-err' : 'notice-info')}>
        <IconAlert size={15} />
        <span>{p.message}</span>
      </div>
    </Modal>
  )
}
