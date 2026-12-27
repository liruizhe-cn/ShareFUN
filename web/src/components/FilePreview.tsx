import { useEffect, useState } from 'react'
import { AlertCircle, ArrowDownToLine, Eye, LoaderCircle, RefreshCw } from 'lucide-react'
import { getDemoFileBlob, IS_DEMO_MODE } from '../lib/demoBackend'
import { formatBytes } from '../lib/format'
import { useI18n, type TranslateFn } from '../lib/i18n'
import { translateErrorCode } from '../lib/i18n/errors'
import type { FileDTO } from '../types'
import { DialogSheet } from './DialogSheet'
import './file-preview.css'

const MiB = 1024 * 1024
const supported = [
  { kind: 'text', names: /\.(txt|md|csv|log|json)$/i, limit: MiB, types: ['text/plain'] },
  {
    kind: 'image',
    names: /\.(png|jpe?g|webp)$/i,
    limit: 12 * MiB,
    types: ['image/jpeg', 'image/png', 'image/webp'],
  },
  { kind: 'audio', names: /\.mp3$/i, limit: 32 * MiB, types: ['audio/mpeg'] },
  { kind: 'video', names: /\.(mp4|webm)$/i, limit: 32 * MiB, types: ['video/mp4', 'video/webm'] },
]
const formatOf = (f: FileDTO) => supported.find((x) => x.names.test(f.name) && f.size <= x.limit)
export const canPreview = (file: FileDTO) => !!(file.state === 'ready' && !file.trashed_at && formatOf(file))
type Guest = { spaceId: string; session: string; limited: boolean }

async function loadPreview(file: FileDTO, guest: Guest | undefined, signal: AbortSignal, t: TranslateFn) {
  const format = formatOf(file)
  if (!format) throw Error(t('preview.unsupported'))
  if (IS_DEMO_MODE) {
    const entry = getDemoFileBlob(file.file_id)
    if (!entry) throw Error(t('preview.loadFailed'))
    if (format.kind === 'text') return { kind: format.kind, data: await entry.blob.text() }
    return { kind: format.kind, data: URL.createObjectURL(entry.blob) }
  }
  const base = guest ? '/api/v1/g/' + encodeURIComponent(guest.spaceId) : '/api/v1/admin'
  const response = await fetch(base + '/files/' + encodeURIComponent(file.file_id) + '/preview', {
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    headers: guest ? { 'X-ShareFun-Guest-Session': guest.session } : {},
    signal,
  })
  if (!response.ok) {
    const error = await response.json().catch(() => null)
    throw Error(translateErrorCode(error?.error, t, t('preview.loadFailed'), response.status))
  }
  const mime = response.headers.get('Content-Type')?.split(';')[0].toLowerCase() || ''
  if (!format.types.includes(mime) || Number(response.headers.get('Content-Length')) > format.limit)
    throw Error(t('preview.invalidTypeOrSize'))
  const blob = await response.blob()
  if (blob.size > format.limit || blob.size !== file.size) throw Error(t('preview.sizeChanged'))
  if (format.kind === 'text') return { kind: format.kind, data: await blob.text() }
  return { kind: format.kind, data: URL.createObjectURL(blob) }
}

export function FilePreview({
  file,
  guest,
  onClose,
  onDownload,
}: {
  file: FileDTO
  guest?: Guest
  onClose: () => void
  onDownload: () => void
}) {
  const { t } = useI18n()
  const [approved, setApproved] = useState(!guest?.limited)
  const [media, setMedia] = useState<{ kind: string; data: string } | null>(null)
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const session = guest?.session
  const spaceId = guest?.spaceId
  const id = file.file_id
  useEffect(() => {
    if (!approved) return
    setError('')
    setMedia(null)
    const abort = new AbortController()
    let objectURL = ''
    const timer = setTimeout(() => {
      void loadPreview(file, guest, abort.signal, t)
        .then((result) => {
          if (result.kind !== 'text') {
            if (abort.signal.aborted) return URL.revokeObjectURL(result.data)
            objectURL = result.data
          }
          if (!abort.signal.aborted) setMedia(result)
        })
        .catch((e) => {
          if (!abort.signal.aborted)
            setError(e instanceof TypeError ? t('preview.networkFailed') : e.message)
        })
    }, 0)
    return () => {
      clearTimeout(timer)
      abort.abort()
      if (objectURL) URL.revokeObjectURL(objectURL)
    }
  }, [approved, id, session, spaceId, retry, t])

  const failed = () => setError(t('preview.renderFailed'))
  return (
    <DialogSheet open title={t('preview.title')} wide onClose={onClose}>
      <div className="sf-preview">
        <div className="sf-preview-title">
          <strong title={file.name} dir="auto">
            {file.name}
          </strong>
          <small>{formatBytes(file.size)}</small>
        </div>
        {!approved ? (
          <div className="sf-preview-message">
            <Eye />
            <strong>{t('preview.limitHeading')}</strong>
            <span>{t('preview.limitBody')}</span>
            <button className="primary" onClick={() => setApproved(true)}>
              {t('preview.continue')}
            </button>
          </div>
        ) : error ? (
          <div className="sf-preview-message" role="alert">
            <AlertCircle />
            <span>{error}</span>
            <button className="alt" onClick={() => setRetry((n) => n + 1)}>
              <RefreshCw />
              {t('common.reload')}
            </button>
          </div>
        ) : !media ? (
          <div className="sf-preview-message" role="status">
            <LoaderCircle className="sf-preview-spin" />
            {t('preview.reading')}
          </div>
        ) : (
          <div className="sf-preview-content">
            {media.kind === 'text' ? (
              <pre tabIndex={0} dir="auto">
                {media.data || t('preview.emptyFile')}
              </pre>
            ) : media.kind === 'image' ? (
              <img src={media.data} alt={file.name} onError={failed} />
            ) : media.kind === 'video' ? (
              <video playsInline controls src={media.data} onError={failed} />
            ) : (
              <audio controls src={media.data} onError={failed} />
            )}
          </div>
        )}
        <div className="sf-preview-footer">
          <button className="muted" onClick={onClose}>
            {t('preview.backToList')}
          </button>
          <button
            className="alt"
            onClick={() => {
              onClose()
              onDownload()
            }}
          >
            <ArrowDownToLine />
            {t('preview.downloadOriginal')}
          </button>
        </div>
      </div>
    </DialogSheet>
  )
}
