import { useEffect, useState } from 'react'
import { ChevronDown, ReceiptText } from 'lucide-react'
import { api } from '../lib/api'
import { formatDateTime, formatShortDateTime, formatBytes, formatSpeed } from '../lib/format'
import { useI18n } from '../lib/i18n'
import { translateActivityLabel } from '../lib/i18n/errors'
import { lastBatch } from '../lib/receipts'
import { fileCounts } from '../lib/transferView'
import type { SpaceDTO, ActivityEvent } from '../types'

export function Receipt({ space, revision }: { space: SpaceDTO; revision: number }) {
  const { locale, t } = useI18n()
  const [open, setOpen] = useState(false)
  const [rows, setRows] = useState<ActivityEvent[] | null>(null)
  const [error, fail] = useState(false)
  const [retry, bump] = useState(0)

  useEffect(() => {
    if (!open) return
    let live = true
    fail(false)
    api
      .adminActivity(space.id, 12)
      .then((r) => {
        if (live) setRows(r.events || [])
      })
      .catch(() => {
        if (live) fail(true)
      })
    return () => {
      live = false
    }
  }, [space.id, revision, retry, open])

  const batch = lastBatch(space.id)
  const { ready } = fileCounts(space)
  return (
    <details className="receipt" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        <ReceiptText size={17} />
        {t('receipt.title')}
        <span>{t('studio.readyCount', { count: ready })}</span>
        <ChevronDown size={16} />
      </summary>
      <div className="receipt-body">
        <dl>
          <div>
            <dt>{t('receipt.currentContent')}</dt>
            <dd>{t('receipt.filesSummary', { size: formatBytes(space.used_bytes), count: ready })}</dd>
          </div>
          <div>
            <dt>{t('receipt.createdAt')}</dt>
            <dd>{formatDateTime(space.created_at, locale)}</dd>
          </div>
          <div>
            <dt>{t('receipt.expiresAt')}</dt>
            <dd>{space.expires_at ? formatDateTime(space.expires_at, locale) : t('expiry.validForever')}</dd>
          </div>
          {batch && (
            <div>
              <dt>{t('receipt.lastBatch')}</dt>
              <dd>
                {t('receipt.batchItems', {
                  count: batch.count,
                  size: formatBytes(batch.bytes),
                  duration:
                    batch.seconds < 1
                      ? t('receipt.batchUnderSec')
                      : t('receipt.batchSeconds', { s: Math.round(batch.seconds) }),
                  speed:
                    batch.seconds >= 1
                      ? t('receipt.batchAvgSpeed', { speed: formatSpeed(batch.bytes / batch.seconds) })
                      : '',
                })}
              </dd>
            </div>
          )}
        </dl>
        <small>{t('receipt.footnote')}</small>
        {error ? (
          <button type="button" onClick={() => bump((n) => n + 1)}>
            {t('receipt.loadFailed')}
          </button>
        ) : !rows ? (
          <p>{t('receipt.reading')}</p>
        ) : !rows.length ? (
          <p>{t('receipt.empty')}</p>
        ) : (
          <ol>
            {rows.map((row) => (
              <li key={row.id}>
                <time title={formatDateTime(row.timestamp, locale)}>{formatShortDateTime(row.timestamp, locale)}</time>
                <span>
                  {translateActivityLabel(row, t)}
                  {row.filename ? ' · ' + row.filename : ''}
                </span>
              </li>
            ))}
          </ol>
        )}
      </div>
    </details>
  )
}
