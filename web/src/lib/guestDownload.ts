import { api } from './api'
import { getDemoGuestDownloadUrl, IS_DEMO_MODE } from './demoBackend'
import { createTranslator, getActiveLocale, type Locale, type MessageKey } from './i18n'

export const ZIP_LIMIT = 5000

/** Freeze the selected IDs. Incoming files must not move between parts during download. */
export function archiveParts(ids: string[]): string[][] {
  const parts: string[][] = []
  for (let i = 0; i < ids.length; i += ZIP_LIMIT) parts.push(ids.slice(i, i + ZIP_LIMIT))
  return parts
}

const downloadErrorKeys: Record<number, MessageKey> = {
  401: 'guest.dlErr401',
  403: 'guest.dlErr403',
  404: 'guest.dlErr404',
  409: 'guest.dlErr409',
  410: 'guest.dlErr410',
  423: 'guest.dlErr423',
  429: 'guest.dlErr429',
  503: 'guest.dlErr503',
}

export async function prepareGuestDownload(
  spaceId: string,
  sessionToken: string,
  target: string | string[],
  locale: Locale = getActiveLocale(),
) {
  const t = createTranslator(locale)
  if (IS_DEMO_MODE) {
    return getDemoGuestDownloadUrl(spaceId, target)
  }
  const base = '/api/v1/g/' + encodeURIComponent(spaceId)
  let url: string
  if (Array.isArray(target)) {
    if (!target.length || target.length > ZIP_LIMIT) throw new Error(t('guest.dlErrRange'))
    const manifest = await api.guestCreateZipManifest(spaceId, sessionToken, target)
    if (manifest.count !== target.length) throw new Error(t('guest.dlErrChanged'))
    url = base + '/zip?manifest=' + encodeURIComponent(manifest.manifest_id)
  } else {
    url = base + '/files/' + encodeURIComponent(target) + '/download'
  }
  // HEAD must use exactly the same credentials as the subsequent navigation.
  // Streaming the GET directly to the browser keeps large files out of JS memory.
  const res = await fetch(url, { method: 'HEAD', credentials: 'same-origin', cache: 'no-store' })
  if (!res.ok) {
    const key = downloadErrorKeys[res.status] ?? 'guest.dlErrFallback'
    throw new Error(t(key as never))
  }
  return url
}
