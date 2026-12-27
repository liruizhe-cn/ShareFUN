import type { LocalUploadTask, SpaceDTO } from '../types'
import { createTranslator, getActiveLocale, type Locale, type MessageKey } from './i18n'

// file_count includes reserved uploads. Only the server's gate (or the explicit
// state of individual files) tells us which files a recipient can actually use.
export function fileCounts(s: SpaceDTO) {
  const files = s.files?.filter((f) => !f.trashed_at)
  const ready = s.ready_count ?? files?.filter((f) => f.state === 'ready').length ?? 0
  const uploading = s.uploading_count ?? files?.filter((f) => f.state === 'uploading').length ?? 0
  const verifying = s.verifying_count ?? files?.filter((f) => f.state === 'verifying').length ?? 0
  const downloadable =
    s.downloadable_count ??
    files?.filter((f) => f.state === 'ready' && (s.max_downloads <= 0 || f.download_count < s.max_downloads))
      .length ??
    ready
  const downloads = s.download_count ?? files?.reduce((n, f) => n + f.download_count, 0) ?? 0
  return { ready, uploading, verifying, pending: uploading + verifying, downloadable, downloads }
}

export function statusOf(
  s: SpaceDTO,
  now = Date.now(),
  locale: Locale = getActiveLocale(),
): { text: string; cls: string } {
  const t = createTranslator(locale)
  const off = (key: MessageKey) => ({ text: t(key as never), cls: 'off' })
  const wait = (key: MessageKey) => ({ text: t(key as never), cls: 'wait' })
  const live = (key: MessageKey) => ({ text: t(key as never), cls: '' })
  if (s.trashed_at) return off('status.trashed')
  if (s.status === 'revoked') return off('status.revoked')
  if (s.status === 'expired' || (s.expires_at && s.expires_at * 1000 <= now)) return off('status.expired')
  if (s.one_time_consumed || s.batch_closed_at) return off('status.batchClosed')
  if (s.status === 'paused') return off('status.paused')

  const links = s.links?.filter((l) => !l.revoked) ?? []
  if (!links.length) return off(s.active_link_count ? 'status.viewDetail' : 'status.revoked')
  const only = (role: 'download' | 'upload') => links.some((l) => l.role === role && !l.paused)
  const allPaused = links.every((l) => l.paused)
  const split = s.mode === 'relay' && !s.bidirectional
  if (split) {
    const hasUpload = links.some((l) => l.role === 'upload')
    const hasDownload = links.some((l) => l.role === 'download')
    if (!hasDownload) return off('status.downloadClosed')
    if (!hasUpload || s.intake_state === 'closed') return off('status.uploadClosed')
    if (allPaused) return off('status.paused')
    if (!only('download')) return off('status.downloadPaused')
    if (!only('upload') || s.intake_state === 'paused') return off('status.uploadPaused')
  } else if (allPaused) return off('status.paused')
  if (s.mode === 'receive') {
    if (s.intake_state === 'closed') return off('status.closed')
    if (s.intake_state === 'paused') return off('status.paused')
  }
  if (s.bidirectional && s.intake_state !== 'open') {
    return off(s.intake_state === 'closed' ? 'status.uploadClosed' : 'status.uploadPaused')
  }

  const { ready, uploading, verifying, downloadable } = fileCounts(s)
  if (ready && (uploading || verifying)) return wait('status.partiallyReady')
  if (uploading) return wait('status.uploading')
  if (verifying) return wait('status.verifying')
  if (s.file_count && !ready) return wait('status.confirming')
  if (s.mode === 'receive') {
    if (s.claimed_by_session_id && s.receive_policy === 'one_time') return wait('status.receivingBatch')
    return ready ? live('status.received') : wait('status.receiving')
  }
  if (ready && !downloadable) return off('status.limitReached')
  if (ready > downloadable) return live('status.partiallyDownloadable')
  if (s.mode === 'relay')
    return ready ? live(s.bidirectional ? 'status.sharing' : 'status.downloadable') : wait('status.waitingUpload')
  return ready ? live('status.downloadable') : wait('status.waitingSend')
}

export function getTaskLabel(
  state: LocalUploadTask['state'],
  locale: Locale = getActiveLocale(),
): string {
  const t = createTranslator(locale)
  return t(`task.${state}` as MessageKey as never)
}

export const taskLabel: Record<LocalUploadTask['state'], string> = new Proxy(
  {} as Record<LocalUploadTask['state'], string>,
  {
    get(_target, prop: string) {
      return getTaskLabel(prop as LocalUploadTask['state'])
    },
  },
)

export const isApple = () => /Mac|iPhone|iPad|iPod/i.test(navigator.platform)
export const hasFolderPicker = () =>
  'webkitdirectory' in document.createElement('input') && !/MicroMessenger/i.test(navigator.userAgent)
export const fileItems = (files: File[]) =>
  files.map((file) => ({ file, relPath: file.webkitRelativePath || '' }))
