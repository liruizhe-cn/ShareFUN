import { useEffect, useRef, useState } from 'react'
import {
  Bell,
  BellRing,
  Check,
  ChevronRight,
  Eye,
  ArrowDownLeft,
  ArrowUpRight,
  Link2,
  RefreshCw,
  X,
} from 'lucide-react'
import { api } from '../lib/api'
import { formatRelativeTime, formatDateTime } from '../lib/format'
import { useI18n } from '../lib/i18n'
import { translateActivityLabel } from '../lib/i18n/errors'
import { useTransferStore } from '../lib/transferStore'
import { DialogSheet } from './DialogSheet'
import type { ActivityEvent } from '../types'

const incoming = (e: ActivityEvent) => e.action === 'file_ready' && e.mode !== 'send'
const onDevice = (key: string) => {
  try {
    return localStorage.getItem(key) === '1'
  } catch {
    return false
  }
}

export function ActivityCenter({
  user,
  brandName = 'ShareFUN',
  go,
}: {
  user: string
  brandName?: string
  go: (id: string) => void
}) {
  const { locale, t } = useI18n()
  const { revision, announce } = useTransferStore()
  const [open, show] = useState(false),
    [error, fail] = useState(false)
  const [unread, count] = useState(0)
  const [inbox, setInbox] = useState(false)
  const [attempt, retry] = useState(0)
  const [events, set] = useState<ActivityEvent[] | null>(null)
  const [receipt, notify] = useState<{ id: string; quantity: number } | null>(null)
  const [messageKey, setMessageKey] = useState<
    '' | 'activity.permDenied' | 'activity.unsupported' | 'activity.notifyUnavailable'
  >('')
  const key = 'sf_arrivals_' + user
  const [system, optIn] = useState(
    () => onDevice(key) && 'Notification' in window && Notification.permission === 'granted',
  )
  const seen = useRef<Set<string> | null>(null)
  const seq = useRef(0)
  const opening = useRef(false)
  opening.current = open
  const enabled = useRef(system)
  enabled.current = system
  const tRef = useRef(t)
  tRef.current = t
  const brandRef = useRef(brandName)
  brandRef.current = brandName

  async function toggle() {
    if (!system) {
      try {
        if (!('Notification' in window) || !window.isSecureContext) throw Error()
        const access = await Notification.requestPermission()
        if (access !== 'granted') {
          setMessageKey('activity.permDenied')
          return
        }
      } catch {
        setMessageKey('activity.unsupported')
        return
      }
    }
    setMessageKey('')
    optIn(!system)
    try {
      localStorage.setItem(key, system ? '0' : '1')
    } catch {}
  }

  useEffect(() => {
    const id = ++seq.current
    if (!revision && !open) return
    let alive = true
    api
      .adminActivity()
      .then((response) => {
        if (!alive || seq.current !== id) return
        const list = response.events || []
        const firstSeen = list.findIndex((e) => seen.current?.has(e.id))
        const fresh = seen.current
          ? list.slice(0, firstSeen < 0 ? list.length : firstSeen).filter(incoming)
          : []
        const next = new Set([...list.map((e) => e.id), ...(seen.current || [])])
        seen.current = new Set(Array.from(next).slice(0, 240))
        set(list)
        fail(false)
        if (fresh.length && !opening.current) {
          count((n) => n + fresh.length)
          notify((old) => ({
            id: fresh[0].space_id,
            quantity: (old?.id === fresh[0].space_id ? old.quantity : 0) + fresh.length,
          }))
          announce(tRef.current('activity.announceNew'))
          if (
            document.hidden &&
            enabled.current &&
            'Notification' in window &&
            Notification.permission === 'granted'
          ) {
            try {
              const n = new Notification(tRef.current('activity.notifyTitle', { brand: brandRef.current }), {
                body: tRef.current('activity.notifyBody'),
                tag: 'sharefun-arrival-' + user,
              })
              n.onclick = () => {
                window.focus()
                show(true)
                n.close()
              }
            } catch {
              setMessageKey('activity.notifyUnavailable')
              optIn(false)
            }
          }
        }
      })
      .catch(() => {
        if (alive) fail(true)
      })
    return () => {
      alive = false
    }
  }, [revision, attempt, open, announce, user])

  useEffect(() => {
    if (open) {
      count(0)
      notify(null)
    }
    if (!receipt) return
    const timer = setTimeout(() => notify(null), 5600)
    return () => clearTimeout(timer)
  }, [receipt, open])

  const list = events?.filter((x) => !inbox || incoming(x)) ?? []
  return (
    <>
      <button
        className="icon act-trigger"
        title={t('activity.title')}
        aria-label={unread ? t('activity.triggerUnreadAria', { count: unread }) : t('activity.title')}
        onClick={() => show(true)}
      >
        {unread ? <BellRing /> : <Bell />}
        {unread > 0 && <i />}
      </button>
      {receipt && (
        <aside className="sf-receipt">
          <button
            onClick={() => {
              go(receipt.id)
              notify(null)
            }}
          >
            <Check />
            {t('activity.receiptToast', { count: receipt.quantity })} <span>{t('activity.receiptView')}</span>
          </button>
          <button className="icon" onClick={() => notify(null)} aria-label={t('activity.closeReceiptAria')}>
            <X />
          </button>
        </aside>
      )}
      <DialogSheet open={open} title={t('activity.title')} onClose={() => show(false)} wide>
        <div className="activity-top">
          <div>
            {[t('activity.tabAll'), t('activity.tabInbox')].map((label, i) => (
              <button key={i} aria-pressed={Boolean(i) === inbox} onClick={() => setInbox(!!i)}>
                {label}
              </button>
            ))}
          </div>
          <button aria-label={t('activity.refreshAria')} onClick={() => retry((n) => n + 1)}>
            <RefreshCw size={16} />
          </button>
        </div>
        {error && (
          <p role="alert">
            {t('activity.loadError')} <button onClick={() => retry((n) => n + 1)}>{t('common.retry')}</button>
          </p>
        )}
        <div className="activity-log">
          {!events && !error ? (
            <div className="sf-skeleton" aria-label={t('activity.loadingAria')} />
          ) : list.length === 0 ? (
            <div className="empty">{inbox ? t('activity.emptyInbox') : t('activity.emptyAll')}</div>
          ) : (
            list.map((e) => {
              const Glyph =
                e.action === 'preview'
                  ? Eye
                  : incoming(e)
                    ? ArrowDownLeft
                    : ['file_ready', 'download', 'download_zip'].includes(e.action)
                      ? ArrowUpRight
                      : Link2
              return (
                <button
                  key={e.id}
                  disabled={!e.space_id}
                  className={'activity-event' + (incoming(e) ? ' arrival' : '')}
                  onClick={() => {
                    show(false)
                    go(e.space_id)
                  }}
                >
                  <Glyph />
                  <span>
                    <b>{translateActivityLabel(e, t)}</b>
                    <small className="ellipsis" title={e.filename || e.title}>
                      {e.filename || e.title || t('common.unnamedTransfer')}
                    </small>
                  </span>
                  <time title={formatDateTime(e.timestamp, locale)}>{formatRelativeTime(e.timestamp, locale)}</time>
                  {e.space_id && <ChevronRight />}
                </button>
              )
            })
          )}
        </div>
        <button type="button" role="switch" aria-checked={system} className="alert-switch" onClick={toggle}>
          <Bell />
          <span>
            {t('activity.systemAlerts')}
            <small>{t('activity.systemAlertsHint')}</small>
          </span>
          <i />
        </button>
        {messageKey && <p role="status">{t(messageKey)}</p>}
      </DialogSheet>
    </>
  )
}
