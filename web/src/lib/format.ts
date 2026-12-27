import { createTranslator, getActiveLocale, type Locale } from './i18n'

const dtfCache = new Map<string, Intl.DateTimeFormat>()

function getDTF(locale: Locale, opts: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `${locale}:${JSON.stringify(opts)}`
  let fmt = dtfCache.get(key)
  if (!fmt) {
    fmt = new Intl.DateTimeFormat(locale, opts)
    dtfCache.set(key, fmt)
  }
  return fmt
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let idx = 0
  let v = bytes
  while (v >= 1024 && idx < units.length - 1) {
    v /= 1024
    idx++
  }
  if (idx === 0) return `${Math.round(v)} B`
  if (v >= 100) return `${v.toFixed(0)} ${units[idx]}`
  if (v >= 10) return `${v.toFixed(1)} ${units[idx]}`
  return `${v.toFixed(2)} ${units[idx]}`
}

export function formatSpeed(bps: number): string {
  if (!Number.isFinite(bps) || bps <= 0) return '0 B/s'
  return `${formatBytes(bps)}/s`
}

export function formatETA(seconds: number | null, locale: Locale = getActiveLocale()): string {
  const t = createTranslator(locale)
  if (seconds === null || !Number.isFinite(seconds) || seconds < 0) return t('format.etaEstimating')
  if (seconds < 1) return t('format.etaUnderSecond')
  const s = Math.ceil(seconds)
  if (s < 60) return t('format.etaSeconds', { s })
  const m = Math.floor(s / 60)
  const remS = s % 60
  if (m < 60) return remS > 0 ? t('format.etaMinSec', { m, s: remS }) : t('format.etaMinutes', { m })
  const h = Math.floor(m / 60)
  const remM = m % 60
  return remM > 0 ? t('format.etaHourMin', { h, m: remM }) : t('format.etaHours', { h })
}

export function formatRelativeExpiry(expiresAt?: number | null, locale: Locale = getActiveLocale()): string {
  const t = createTranslator(locale)
  if (!expiresAt) return t('format.expiryNever')
  const diff = expiresAt - Math.floor(Date.now() / 1000)
  if (diff <= 0) return t('format.expiryExpired')
  if (diff < 3600) return t('format.expiryMinutes', { n: Math.max(1, Math.ceil(diff / 60)) })
  if (diff < 86400) return t('format.expiryHours', { n: Math.ceil(diff / 3600) })
  return t('format.expiryDays', { n: Math.ceil(diff / 86400) })
}

export function formatDateTime(ts?: number | null, locale: Locale = getActiveLocale()): string {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  if (locale === 'zh-CN' || locale === 'zh-TW' || locale === 'ja') {
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
  }
  return getDTF(locale, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(d)
}

export function formatShortDateTime(ts?: number | null, locale: Locale = getActiveLocale()): string {
  if (!ts) return '—'
  const d = new Date(ts * 1000)
  if (locale === 'zh-CN' || locale === 'zh-TW' || locale === 'ja') {
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
  }
  return getDTF(locale, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(d)
}

export function splitFilenameForMiddleTruncate(filename: string): { head: string; tail: string } {
  const extMatch = filename.match(/(\.(tar\.(gz|bz2|xz|zst)|[a-zA-Z0-9]{1,8}))$/)
  const ext = extMatch ? extMatch[0] : ''
  const stem = ext ? filename.slice(0, -ext.length) : filename
  if (stem.length <= 8) return { head: stem, tail: ext }
  return { head: stem.slice(0, -6), tail: stem.slice(-6) + ext }
}

export function fileExtBadge(filename: string): string {
  const idx = filename.lastIndexOf('.')
  if (idx < 0 || idx === filename.length - 1) return 'FILE'
  return filename.slice(idx + 1, idx + 5).toUpperCase()
}

export function formatRelativeTime(ts?: number | null, locale: Locale = getActiveLocale()): string {
  if (!ts) return '—'
  const t = createTranslator(locale)
  const d = new Date(ts * 1000)
  const now = new Date()
  const diffSec = Math.floor((now.getTime() - d.getTime()) / 1000)
  if (diffSec < 60) return t('format.timeJustNow')
  const pad = (n: number) => String(n).padStart(2, '0')
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`
  const isSameDay = (a: Date, b: Date) =>
    a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
  if (isSameDay(d, now)) return t('format.timeToday', { hm })
  const yesterday = new Date(now.getTime() - 86400 * 1000)
  if (isSameDay(d, yesterday)) return t('format.timeYesterday', { hm })
  if (d.getFullYear() === now.getFullYear()) {
    return getDTF(locale, { month: 'short', day: 'numeric' }).format(d)
  }
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

export { copyToClipboard, copyToClipboard as copyText } from './clipboard'
export const formatExpiry = formatRelativeExpiry

export function randomPasscode(len = 4): string {
  const chars = '23456789ABCDEFGHJKLMNPQRSTUVWXYZ'
  const arr = new Uint8Array(len)
  if (window.crypto?.getRandomValues) {
    window.crypto.getRandomValues(arr)
  } else {
    for (let i = 0; i < len; i++) arr[i] = Math.floor(Math.random() * 256)
  }
  return Array.from(arr, (b) => chars[b % chars.length]).join('')
}
