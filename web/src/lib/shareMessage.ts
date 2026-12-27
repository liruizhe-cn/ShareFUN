import type { SpaceDTO, SpaceLinkDTO } from '../types'
import { formatDateTime } from './format'
import { fileCounts } from './transferView'
import { canShareLink } from './clipboard'
import { createTranslator, getActiveLocale, type Locale } from './i18n'

export function roomDescription(space: SpaceDTO, locale: Locale = getActiveLocale()) {
  const t = createTranslator(locale)
  if (space.intake_state !== 'open') {
    const state = space.intake_state === 'paused' ? t('share.roomPaused') : t('share.roomClosed')
    const tail = fileCounts(space).downloadable
      ? t('share.roomDownloadableTail')
      : t('share.roomNoDownloadTail')
    return t('share.roomRestricted', { state, tail })
  }
  return t('share.roomOpen')
}

export function shareMessage(
  space: SpaceDTO,
  link: SpaceLinkDTO,
  passcode?: string,
  locale: Locale = getActiveLocale(),
) {
  if (!canShareLink(space, link)) return ''
  const t = createTranslator(locale)
  const { ready, downloadable } = fileCounts(space)
  const verb =
    link.role === 'both'
      ? space.intake_state === 'open'
        ? t('share.verbBothOpen')
        : t('share.verbBothClosed')
      : link.role === 'upload'
        ? t('share.verbUpload')
        : t('share.verbDownload')
  const description =
    link.role === 'both'
      ? roomDescription(space, locale)
      : link.role === 'upload'
        ? space.mode === 'relay'
          ? t('share.descRelayUpload')
          : space.receive_policy === 'one_time'
            ? t('share.descOneTime')
            : t('share.descReceive')
        : !ready
          ? t('share.descWaitReady')
          : downloadable
            ? t('share.descReadyCount', { count: downloadable })
            : t('share.descMaxDownloads')
  const expiry = space.expires_at
    ? t('share.validUntil', {
        time: formatDateTime(space.expires_at, locale),
        tz: Intl.DateTimeFormat().resolvedOptions().timeZone,
      })
    : t('share.validForever')
  return [
    `${verb} · ${space.title.replace(/[\r\n]+/g, ' ').trim()}`,
    link.url,
    description,
    expiry,
    space.has_passcode
      ? passcode
        ? t('share.passcodeValue', { code: passcode })
        : t('share.passcodeSeparate')
      : '',
  ]
    .filter(Boolean)
    .join('\n')
}
