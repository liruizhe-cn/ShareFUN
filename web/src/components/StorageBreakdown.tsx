import { useState } from 'react'
import { HardDrive, RefreshCw } from 'lucide-react'
import type { DiskStats, StorageByMode } from '../types'
import { formatBytes } from '../lib/format'
import { useI18n } from '../lib/i18n'
import { useTransferStore } from '../lib/transferStore'

function percent(share: number) {
  if (share === 0) return '0%'
  if (share === 1) return '100%'
  if (share < 0.001) return '< 0.1%'
  if (share > 0.999) return '> 99.9%'
  return Math.round(share * 1000) / 10 + '%'
}

export function StorageBreakdown() {
  const { t } = useI18n()
  const {
    storageByMode: breakdown,
    userUsage: usage,
    quotaBytes,
    syncError,
    refreshAdminState,
  } = useTransferStore()
  const [highlight, setHighlight] = useState<keyof StorageByMode | null>(null)
  if (!usage || !breakdown)
    return (
      <div className="capacity-fallback" role="status">
        {syncError || t('storage.loading')}
        {syncError && (
          <button type="button" className="muted" onClick={() => void refreshAdminState()}>
            <RefreshCw />
            {t('common.reload')}
          </button>
        )}
      </div>
    )
  const categories = [
    ['send', t('storage.cat.send'), t('storage.cat.sendHint')],
    ['receive', t('storage.cat.receive'), t('storage.cat.receiveHint')],
    ['relay', t('storage.cat.relay'), t('storage.cat.relayHint')],
    ['trash', t('storage.cat.trash'), t('storage.cat.trashHint')],
  ] as const
  const total = usage.logical_used_bytes
  const parts = categories.map(([key, label, hint]) => ({
    key,
    label,
    hint,
    amount: breakdown[key],
    ratio: total ? breakdown[key] / total : 0,
  }))
  const selected = parts.find((p) => p.key === highlight)
  const available = Math.max(0, quotaBytes - total - usage.reserved_bytes)
  return (
    <section aria-label={t('storage.sectionAria')} className="capacity">
      <div className="capacity-figure">
        <div className="capacity-wheel">
          <svg viewBox="0 0 160 160" fill="none" aria-hidden="true">
            <circle
              cx="80"
              cy="80"
              r="76"
              stroke="var(--line)"
              pathLength="100"
              strokeDasharray="0.15 0.85"
              strokeWidth="4"
            />
            <circle cx="80" cy="80" r="64" stroke="var(--soft)" strokeWidth="12" />
            {parts.map(({ key, ratio }, i) => {
              const offset = parts.slice(0, i).reduce((sum, p) => sum + p.ratio, 0)
              return (
                ratio > 0 && (
                  <circle
                    key={key}
                    cx="80"
                    cy="80"
                    r="64"
                    pathLength="1"
                    transform="rotate(-90 80 80)"
                    stroke={'var(--segment-' + key + ')'}
                    strokeWidth={key === selected?.key ? 15 : 12}
                    strokeDasharray={ratio + ' 1'}
                    strokeDashoffset={-offset}
                    opacity={!selected || key === selected.key ? 1 : 0.26}
                  />
                )
              )
            })}
          </svg>
          <span role="status" aria-atomic="true">
            <small>{selected?.label || t('storage.usedLabel')}</small>
            <strong>{formatBytes(selected?.amount ?? total)}</strong>
          </span>
        </div>
        <div className="capacity-legend" role="group" aria-label={t('storage.legendAria')}>
          {parts.map(({ key, ratio, label, amount }) => (
            <button
              type="button"
              key={key}
              aria-pressed={key === selected?.key}
              onClick={() => setHighlight((prev) => (prev === key ? null : key))}
            >
              <i style={{ background: 'var(--segment-' + key + ')' }} />
              <span>{label}</span>
              <span>{formatBytes(amount)}</span>
              <small>{percent(ratio)}</small>
            </button>
          ))}
        </div>
      </div>
      <div className="capacity-total">
        {quotaBytes < 0 ? (
          <span>{t('storage.unlimitedPersonal')}</span>
        ) : (
          <>
            <span>{t('storage.quotaLabel', { size: formatBytes(quotaBytes) })}</span>
            <span>
              {usage.over_quota
                ? t('storage.overBy', { size: formatBytes(total - quotaBytes) })
                : t('storage.remaining', { size: formatBytes(available) })}
            </span>
          </>
        )}
        {!!usage.reserved_bytes && <span>{t('storage.reserved', { size: formatBytes(usage.reserved_bytes) })}</span>}
      </div>
      {quotaBytes > 0 && (
        <div className="capacity-meter" aria-hidden="true">
          <i
            style={{
              width: Math.min(100, (100 * total) / quotaBytes) + '%',
              background: usage.over_quota ? 'var(--bad)' : 'var(--blue)',
            }}
          />
          <i style={{ width: (100 * usage.reserved_bytes) / quotaBytes + '%' }} />
        </div>
      )}
      <small className="capacity-caption" role="status">
        {selected
          ? t('storage.selectedCaption', { hint: selected.hint, pct: percent(selected.ratio) })
          : t('storage.defaultCaption')}
      </small>
    </section>
  )
}

export function HostStorage({ disk }: { disk: DiskStats }) {
  const { t } = useI18n()
  const { total_bytes: total, avail_bytes: available, used_by_sharefun_bytes: used } = disk
  const occupied = Math.max(total - available, 0)
  const ratio = (bytes: number) => (total ? Math.min(100, (100 * bytes) / total) + '%' : '0%')
  return (
    <section className="host-storage" aria-label={t('storage.hostAria')}>
      <div className="host-head">
        <HardDrive aria-hidden="true" />
        <strong>{formatBytes(available)}</strong>
        {t('storage.hostAvail', { total: formatBytes(total) })}
      </div>
      <div className="capacity-meter" aria-hidden="true">
        <i style={{ width: ratio(Math.min(occupied, used)) }} />
        <i style={{ width: ratio(Math.max(0, occupied - used)) }} />
      </div>
      <div className="capacity-total">
        <span>{t('storage.hostSharefunFiles', { size: formatBytes(used) })}</span>
        <span>{t('storage.hostOther', { size: formatBytes(Math.max(0, occupied - used)) })}</span>
      </div>
      <small className="capacity-caption">
        {t('storage.hostDetail', {
          logical: formatBytes(disk.logical_bytes),
          trashed: formatBytes(disk.trashed_bytes),
          effective: formatBytes(disk.effective_avail_bytes),
          floor: formatBytes(disk.safety_floor_bytes),
        })}
      </small>
      {(disk.low_disk_warning || disk.hard_watermark_hit) && (
        <div role="status" className="auth-err">
          {disk.hard_watermark_hit ? t('storage.hardWatermark') : t('storage.lowDiskWarning')}
        </div>
      )}
    </section>
  )
}
