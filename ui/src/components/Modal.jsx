import { useDialog } from '../hooks/useDialog.js'

// Modal is a generic popup shell: backdrop + centered panel with a header.
export default function Modal({ title, onClose, children, wide, className }) {
  const dialogRef = useDialog(true, onClose)

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div
        ref={dialogRef}
        className={'modal' + (wide ? ' modal-wide' : '') + (className ? ` ${className}` : '')}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="modal-head">
          <strong>{title}</strong>
          <button
            type="button"
            className="ghost small"
            onClick={onClose}
            style={{ marginLeft: 'auto' }}
            aria-label="Close dialog"
          >
            ✕
          </button>
        </div>
        <div className="modal-body">{children}</div>
      </div>
    </div>
  )
}