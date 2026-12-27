import { useEffect, useState } from 'react'
import QRCode from 'qrcode'
import { useI18n } from '../lib/i18n'
import { CopyLinkButton } from './CopyLinkButton'
import { DialogSheet } from './DialogSheet'

interface QRModalProps {
  onCopy?: () => void
  open?: boolean
  url: string
  title: string
  expiresAt?: number | null
  onClose: () => void
}

export function QRModal({ open = true, onCopy, url, title, expiresAt, onClose }: QRModalProps) {
  const { t } = useI18n()
  const [dataUrl, setDataUrl] = useState('')
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    if (!open || !url) return
    setDataUrl('')
    setFailed(false)
    let active = true
    QRCode.toDataURL(url, {
      width: 240,
      margin: 2,
      color: { dark: '#14171E', light: '#FFFFFF' },
    })
      .then((res) => {
        if (active) setDataUrl(res)
      })
      .catch(() => {
        if (active) setFailed(true)
      })
    return () => {
      active = false
    }
  }, [open, url])

  return (
    <DialogSheet open={open} title={title} onClose={onClose}>
      <div
        style={{
          margin: '18px auto 0',
          width: 228,
          height: 228,
          borderRadius: 16,
          border: '1px solid var(--line)',
          background: '#FFFFFF',
          padding: 12,
          display: 'grid',
          placeItems: 'center',
        }}
      >
        {dataUrl ? (
          <img src={dataUrl} alt={t('qr.alt', { title })} style={{ width: '100%', height: '100%' }} />
        ) : (
          <small style={{ color: '#32394a' }}>{failed ? t('qr.failed') : t('qr.generating')}</small>
        )}
      </div>

      <div className="block">
        <small style={{ color: 'var(--ink)', fontSize: 13 }}>{url}</small>
      </div>

      <div className="acts">
        <CopyLinkButton onAttempt={onCopy} key={url} url={url} title={title} expiresAt={expiresAt} />
      </div>
    </DialogSheet>
  )
}
