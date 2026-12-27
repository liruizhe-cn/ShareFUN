import { useI18n } from '../lib/i18n'
import { CopyLinkButton } from './CopyLinkButton'
import { DialogSheet } from './DialogSheet'

interface WeChatOverlayProps {
  open?: boolean
  mode?: 'download' | 'upload'
  onClose: () => void
}

export function WeChatOverlay({ open = true, mode = 'download', onClose }: WeChatOverlayProps) {
  const { t } = useI18n()
  const currentUrl = typeof window !== 'undefined' ? window.location.href : ''

  return (
    <DialogSheet open={open} title={t('wechat.title')} onClose={onClose}>
      <p>{mode === 'download' ? t('wechat.downloadDesc') : t('wechat.uploadDesc')}</p>
      <div className="block">
        <small>{t('wechat.sessionNote')}</small>
      </div>
      <div className="acts">
        <button type="button" className="alt" onClick={onClose}>
          {t('wechat.stayHere')}
        </button>
        <CopyLinkButton url={currentUrl} label={t('wechat.copyCurrentUrl')} />
      </div>
    </DialogSheet>
  )
}
