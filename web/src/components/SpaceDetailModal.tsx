import { useEffect, useRef, useState } from 'react'
import {
  ArchiveRestore,
  Check,
  AlertCircle,
  Ban,
  CalendarClock,
  ChevronDown,
  Download,
  Forward,
  Inbox,
  Play,
  RefreshCw,
  Trash2,
} from 'lucide-react'
import type { BidirectionalPreview, SpaceDTO, SpaceLinkDTO } from '../types'
import { api } from '../lib/api'
import { formatBytes, formatExpiry, formatDateTime } from '../lib/format'
import { useI18n, type MessageKey } from '../lib/i18n'
import { translateError } from '../lib/i18n/errors'
import { fileCounts, getTaskLabel, statusOf } from '../lib/transferView'
import { useTransferStore } from '../lib/transferStore'
import { CopyLinkButton } from './CopyLinkButton'
import { DialogSheet } from './DialogSheet'
import { LinkHandoff, linkLabel } from './LinkHandoff'
import { Receipt } from './Receipt'
import { QRModal } from './QRModal'

interface SpaceDetailModalProps {
  spaceId: string | null
  initialSpace?: SpaceDTO
  freshTitle?: string
  newPasscode?: string
  maxExpirySec?: number
  onClose: () => void
  onChanged?: () => void
  onOpenFilesPage?: (spaceId: string) => void
  canSend?: boolean
}

type Decision =
  | { kind: 'rotate' | 'revoke'; link: SpaceLinkDTO }
  | { kind: 'switch'; preview: BidirectionalPreview }
  | { kind: 'trash' | 'purge' | 'all' | 'reopen' | 'renew' }

export function SpaceDetailModal(props: SpaceDetailModalProps) {
  if (!props.spaceId) return null
  return <TransferDetail key={props.spaceId} {...props} spaceId={props.spaceId} />
}

function TransferDetail({
  spaceId,
  initialSpace,
  freshTitle,
  newPasscode,
  onClose,
  onChanged,
  onOpenFilesPage,
  canSend = true,
  maxExpirySec = -1,
}: SpaceDetailModalProps & { spaceId: string }) {
  const { locale, t } = useI18n()
  const {
    showToast,
    refreshAdminState,
    recentSpaces,
    getTasksForSpace,
    resumeTask,
    cancelTask,
    syncError,
    revision,
  } = useTransferStore()
  const [outdated, setOutdated] = useState(false)
  const [space, setSpace] = useState<SpaceDTO | null>(initialSpace || null)
  const [loading, setLoading] = useState(!initialSpace)
  const [failure, setFailure] = useState('')
  const [retry, setRetry] = useState(0)
  const qrCopy = useRef<(() => void) | undefined>(undefined)
  const [qrURL, setQrURL] = useState('')
  const [decision, setDecision] = useState<Decision | null>(null)
  const [busy, setBusy] = useState(false)
  const [renewal, setRenewal] = useState(maxExpirySec > 0 ? Math.min(86400, maxExpirySec) : 86400)
  const [now, setNow] = useState(Date.now)
  const alive = useRef(true)
  const request = useRef(0)
  const initial = useRef(initialSpace)
  const tRef = useRef(t)
  tRef.current = t

  useEffect(() => {
    alive.current = true
    if (!initial.current) {
      const seq = ++request.current
      setLoading(true)
      setFailure('')
      api
        .adminGetSpace(spaceId)
        .then((s) => {
          if (seq === request.current) {
            frozen.current = latestSummary.current
            setSpace(s)
          }
        })
        .catch((e) => {
          if (seq === request.current)
            setFailure(translateError(e, tRef.current, 'detail.readFailed'))
        })
        .finally(() => {
          if (seq === request.current) setLoading(false)
        })
    }
    return () => {
      alive.current = false
      request.current++
    }
  }, [spaceId, retry])

  const frozen = useRef(recentSpaces)
  const latestSummary = useRef(recentSpaces)
  latestSummary.current = recentSpaces
  useEffect(() => {
    if (frozen.current === recentSpaces || !space || busy) return
    frozen.current = recentSpaces
    const fresh = recentSpaces.find((s) => s.id === space.id)
    if (!fresh || fresh.updated_at < space.updated_at) return
    setOutdated(false)
    setSpace(fresh)
    if (!fresh.links.some((l) => l.url === qrURL && !l.revoked && !l.paused)) setQrURL('')
  }, [recentSpaces, space, busy, qrURL])

  useEffect(() => {
    const expires = space?.expires_at
    if (!expires) return
    const tick = () => setNow(Date.now())
    const ms = expires * 1000 - Date.now()
    if (ms <= 0) {
      if (now < expires * 1000) tick()
      return
    }
    const id = window.setTimeout(tick, Math.min(ms + 20, 2147483647))
    document.addEventListener('visibilitychange', tick)
    return () => {
      window.clearTimeout(id)
      document.removeEventListener('visibilitychange', tick)
    }
  }, [space?.expires_at, now])

  const detailId = space?.id
  useEffect(() => {
    if (!detailId || busy || recentSpaces.some((s) => s.id === detailId)) return
    let live = true
    api
      .adminGetSpace(detailId)
      .then((s) => {
        if (!live) return
        setOutdated(false)
        setSpace(s)
      })
      .catch(() => {
        if (live) setOutdated(true)
      })
    return () => {
      live = false
    }
  }, [revision, busy, detailId, recentSpaces])

  const links = space?.links.filter((l) => !l.revoked) ?? []
  const qr =
    qrURL &&
    links.find(
      (l) =>
        l.url === qrURL &&
        !l.paused &&
        !(l.role === 'upload' && (space?.one_time_consumed || space?.intake_state !== 'open')),
    )
  const expired = space?.status === 'expired' || !!(space?.expires_at && space.expires_at * 1000 <= now)
  const revoked = space?.status === 'revoked' || !links.length
  const paused = space?.status === 'paused'
  const split = space?.mode === 'relay' && !space.bidirectional
  const claimed =
    space?.receive_policy === 'one_time' &&
    !!(space.one_time_consumed || space.batch_closed_at || space.claimed_by_session_id)
  const tasks = getTasksForSpace(space?.id ?? spaceId).filter(
    (t) => t.state !== 'ready' && t.state !== 'cancelled',
  )
  const isNew =
    !!space && space.id === spaceId && !!freshTitle && !revoked && !expired && !space.trashed_at && !paused
  const counts = space && fileCounts(space)
  const errors = tasks.filter((t) => t.state === 'error')
  const done =
    space?.mode === 'send' &&
    counts &&
    counts.ready > 0 &&
    !tasks.length &&
    !counts.pending &&
    counts.downloadable > 0
  const sendTitle = errors.length
    ? t('detail.sendHasErrors')
    : tasks.length
      ? t('detail.sendUploading')
      : done
        ? t('detail.sendReadyCount', { count: counts.downloadable })
        : counts?.pending
          ? t('detail.sendProcessing')
          : t('studio.linkCreatedTitle')
  const title =
    isNew &&
    (space?.mode !== 'relay' ||
      (initialSpace?.bidirectional === space.bidirectional && (!split || links.length === 2)))
      ? space.mode === 'send'
        ? sendTitle
        : freshTitle!
      : space?.title ||
        (space?.mode === 'receive'
          ? t('detail.defaultReceive')
          : space?.mode === 'relay'
            ? t('mode.relay.title')
            : t('mode.send.title'))
  const durations = [3600, 86400, 259200, 604800, 2592000].filter(
    (n) => maxExpirySec <= 0 || n <= maxExpirySec,
  )
  if (maxExpirySec > 0 && !durations.includes(maxExpirySec)) durations.push(maxExpirySec)
  const durationLabel = (n: number) =>
    n % 86400 === 0
      ? t('expiry.unitDays', { n: n / 86400 })
      : n % 3600 === 0
        ? t('expiry.unitHours', { n: n / 3600 })
        : t('expiry.unitMinutes', { n: Math.ceil(n / 60) })

  async function change(op: () => Promise<SpaceDTO>, message: string) {
    if (busy) return
    setBusy(true)
    try {
      const updated = await op()
      void refreshAdminState()
      if (!alive.current) return
      frozen.current = latestSummary.current
      setSpace(updated)
      setDecision(null)
      setQrURL('')
      onChanged?.()
      showToast(message)
    } catch (e) {
      if (alive.current)
        showToast(translateError(e, t, 'detail.actionFailed'), { tone: 'danger' })
    } finally {
      if (alive.current) setBusy(false)
    }
  }

  async function changeRoom(s: SpaceDTO) {
    setBusy(true)
    try {
      const preview = await api.adminBidirectionalPreview(s.id)
      setDecision({ kind: 'switch', preview })
    } catch (e) {
      if (alive.current) showToast(translateError(e, t, 'detail.bidirLoadFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  async function trash(s: SpaceDTO, permanent: boolean) {
    setBusy(true)
    try {
      await api.adminDeleteSpace(s.id, permanent)
      void refreshAdminState()
      if (!alive.current) return
      onChanged?.()
      onClose()
      if (permanent) showToast(t('detail.purgedToast'))
      else
        showToast(t('detail.trashedToast'), {
          actionLabel: t('common.undo'),
          onAction: async () => {
            try {
              await api.adminRestoreSpace(s.id)
              void refreshAdminState()
              onChanged?.()
              showToast(t('detail.restoredToast'))
            } catch (e) {
              showToast(translateError(e, t, 'detail.restoreFailed'), { tone: 'danger' })
            }
          },
        })
    } catch (e) {
      showToast(translateError(e, t, 'detail.deleteFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  function confirmation(s: SpaceDTO, d: Decision) {
    switch (d.kind) {
      case 'switch':
        return {
          title: t('detail.switchTitle'),
          text: d.preview.target_bidirectional
            ? t('detail.bidirEnableSummary')
            : t('detail.bidirDisableSummary'),
          label: t('detail.switchConfirm'),
          run: () =>
            change(
              () =>
                api.adminPatchSpace(s.id, {
                  bidirectional: d.preview.target_bidirectional,
                  confirm_bidirectional: true,
                }),
              t('detail.switchToast'),
            ),
        }
      case 'rotate': {
        const lbl = linkLabel(s, d.link, locale)
        return {
          title: t('detail.rotateTitle', { label: lbl }),
          text: t('detail.rotateText') + (split ? t('detail.rotateSplitNote') : ''),
          label: t('handoff.rotateLink'),
          run: () => change(() => api.adminRotateToken(s.id, d.link.id), t('detail.rotateToast')),
        }
      }
      case 'revoke': {
        const lbl = linkLabel(s, d.link, locale)
        return {
          title: t('detail.revokeTitle', { label: lbl }),
          text: t('detail.revokeText') + (split && links.length > 1 ? t('detail.revokeSplitNote') : ''),
          label: t('detail.revokeConfirm'),
          run: () => change(() => api.adminPatchToken(s.id, d.link.id, 'revoke'), t('detail.revokeToast')),
        }
      }
      case 'all':
        return {
          title: t('detail.revokeAllTitle'),
          text: t('detail.revokeAllText'),
          label: t('detail.revokeAllBtn'),
          run: () => change(() => api.adminPatchSpace(s.id, { status: 'revoked' }), t('detail.revokeAllToast')),
        }
      case 'trash':
        return {
          title: t('detail.trashTitle'),
          text: t('detail.trashText'),
          label: t('detail.trashBtn'),
          run: () => trash(s, false),
        }
      case 'purge':
        return {
          title: t('detail.purgeTitle'),
          text: t('detail.purgeText', { count: s.file_count, size: formatBytes(s.used_bytes) }),
          label: t('detail.purgeBtn'),
          run: () => trash(s, true),
        }
      case 'reopen':
        return {
          title: t('detail.reopenTitle'),
          text: t('detail.reopenText'),
          label: t('detail.reopenBtn'),
          run: () => change(() => api.adminReopenSpace(s.id), t('detail.reopenToast')),
        }
      case 'renew':
        return {
          title: expired ? t('detail.renewExpiredTitle') : t('detail.renewTitle'),
          text: expired ? t('detail.renewExpiredText') : t('detail.renewText'),
          label: t('detail.renewConfirm'),
          run: () =>
            change(() => api.adminPatchSpace(s.id, { expires_in_seconds: renewal }), t('detail.renewToast')),
        }
    }
  }

  const confirm = decision && space ? confirmation(space, decision) : null
  const danger = decision && ['revoke', 'all', 'trash', 'purge'].includes(decision.kind)
  const viewFiles = space && onOpenFilesPage && (
    <button
      type="button"
      className="wide"
      onClick={() => {
        onClose()
        onOpenFilesPage(space.id)
      }}
    >
      <Download />
      {t('detail.viewFiles', { count: space.file_count })}
    </button>
  )
  const forward = space && canSend && counts && counts.ready > 0 && (
    <button
      type="button"
      className="wide"
      disabled={busy}
      onClick={() => void change(() => api.adminForwardSpace(space.id), t('detail.forwardToast'))}
    >
      <Forward />
      {t('detail.createNewSendLink')}
    </button>
  )
  const renew =
    space?.expires_at && !revoked && space.retention_policy !== 'auto_purge' ? (
      <button type="button" className="wide" disabled={busy} onClick={() => setDecision({ kind: 'renew' })}>
        <CalendarClock />
        {expired ? t('detail.renewExpiredTitle') : t('detail.renewTitle')}
      </button>
    ) : null
  const remove = (
    <button type="button" className="wide neg" disabled={busy} onClick={() => setDecision({ kind: 'trash' })}>
      <Trash2 />
      {t('detail.trashBtn')}
    </button>
  )

  return (
    <>
      <DialogSheet
        open
        wide={!!split && !confirm}
        title={loading ? t('detail.loadingTitle') : confirm?.title || (failure ? t('detail.openFailedTitle') : title)}
        onClose={() => (decision ? setDecision(null) : onClose())}
      >
        {failure ? (
          <>
            <p>{failure}</p>
            <button className="wide" onClick={() => setRetry((n) => n + 1)}>
              <RefreshCw />
              {t('common.reload')}
            </button>
          </>
        ) : !space ? null : confirm ? (
          <>
            <p>{confirm.text}</p>
            {decision?.kind === 'renew' && (
              <label className="sf-label">
                {t('detail.validFromNow')}
                <select value={renewal} onChange={(e) => setRenewal(Number(e.target.value))}>
                  {durations.map((n) => (
                    <option key={n} value={n}>
                      {durationLabel(n)}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <div className="acts">
              <button className="alt" disabled={busy} onClick={() => setDecision(null)}>
                {t('common.cancel')}
              </button>
              <button
                className={danger ? 'danger' : 'primary'}
                disabled={busy}
                onClick={() => void confirm.run()}
              >
                {confirm.label}
              </button>
            </div>
          </>
        ) : (
          <>
            {(outdated || syncError) && (
              <div className="sync-banner" role="alert">
                {t('detail.syncOutdated')}{' '}
                <button onClick={() => void refreshAdminState()}>{t('common.retry')}</button>
              </div>
            )}
            {isNew && done && (
              <div className="sent-confirm">
                <Check size={18} />
                {t('detail.verifiedBanner')}
              </div>
            )}
            <p
              className="detail-info"
              title={
                space.expires_at
                  ? t('detail.expiresAtTooltip', { time: formatDateTime(space.expires_at, locale) })
                  : undefined
              }
            >
              {isNew && space.title && (
                <>
                  {space.title}
                  <br />
                </>
              )}
              {!isNew && <>{statusOf(space, now, locale).text} · </>}
              {counts?.pending
                ? t('studio.readyAndPending', { ready: counts.ready, pending: counts.pending })
                : t('studio.filesBadge', { count: space.file_count })}{' '}
              · {formatBytes(space.used_bytes)} · {formatExpiry(space.expires_at, locale)}
              {space.has_passcode ? ` · ${t('studio.hasPasscode')}` : ''}
              {space.max_total_bytes > 0 ? t('detail.limitMeta', { size: formatBytes(space.max_total_bytes) }) : ''}
            </p>
            {tasks.length > 0 && (
              <div className="handoff-tasks">
                {tasks
                  .filter((task) => task.state !== 'error')
                  .slice(0, 3)
                  .map((task) => (
                    <span key={task.localId}>
                      <small className="ellipsis" title={task.name}>
                        {task.name}
                      </small>
                      <strong>
                        {task.state === 'uploading'
                          ? Math.floor(task.percentage) + '%'
                          : getTaskLabel(task.state, locale)}
                      </strong>
                    </span>
                  ))}
                {tasks.length - errors.length > 3 && (
                  <small>{t('detail.moreTasks', { count: tasks.length - errors.length - 3 })}</small>
                )}
                {errors.map((task) => (
                  <div key={task.localId} className="failed-file">
                    <AlertCircle />
                    <div>
                      <b>{task.name}</b>
                      <small>
                        {task.errorCode
                          ? t(task.errorCode as MessageKey as never)
                          : task.errorMessage || t('detail.uploadFailedFallback')}
                      </small>
                    </div>
                    <button type="button" onClick={() => resumeTask(space.id, task.localId)}>
                      {t('common.retry')}
                    </button>
                    <button type="button" onClick={() => cancelTask(space.id, task.localId)}>
                      {t('common.remove')}
                    </button>
                  </div>
                ))}
                {tasks.length === 1 && tasks[0].state === 'uploading' && (
                  <progress max={100} value={tasks[0].percentage} aria-label={t('detail.uploadProgressAria')} />
                )}
              </div>
            )}
            {space.trashed_at ? (
              <>
                <p>{t('detail.trashedNote')}</p>
                <button
                  className="wide"
                  disabled={busy}
                  onClick={() =>
                    void change(() => api.adminRestoreSpace(space.id), t('detail.restoredToast'))
                  }
                >
                  <ArchiveRestore />
                  {t('detail.restoreFiles')}
                </button>
                <button className="wide neg" disabled={busy} onClick={() => setDecision({ kind: 'purge' })}>
                  <Trash2 />
                  {t('detail.purgeBtn')}
                </button>
              </>
            ) : revoked || expired ? (
              <>
                <p>{revoked ? t('detail.revokedNote') : t('detail.expiredNote')}</p>
                {renew}
                {forward}
                {viewFiles}
                {remove}
              </>
            ) : (
              <>
                {isNew && space.has_passcode && newPasscode && (
                  <div className="handoff-code">
                    <small>{t('detail.passcodeOnce')}</small>
                    <code>{newPasscode}</code>
                    <CopyLinkButton
                      url={newPasscode}
                      kind="passcode"
                      title={t('detail.copyPasscode')}
                      label={t('detail.copyPasscode')}
                      iconOnly
                    />
                  </div>
                )}
                {paused ? (
                  <button
                    className="wide"
                    disabled={busy}
                    onClick={() =>
                      void change(() => api.adminPatchSpace(space.id, { status: 'active' }), t('detail.resumedToast'))
                    }
                  >
                    <Play />
                    {t('detail.resumeTransfer')}
                  </button>
                ) : (
                  <LinkHandoff
                    space={space}
                    busy={busy || outdated}
                    passcode={isNew ? newPasscode : undefined}
                    onQR={(_, url, onCopy) => {
                      qrCopy.current = onCopy
                      setQrURL(url)
                    }}
                    onAction={(link, action) => {
                      if (action === 'rotate' || action === 'revoke') setDecision({ kind: action, link })
                      else
                        void change(
                          () => api.adminPatchToken(space.id, link.id, action),
                          action === 'pause' ? t('detail.linkPausedToast') : t('detail.linkResumedToast'),
                        )
                    }}
                  />
                )}
                {claimed && !paused && (
                  <button
                    type="button"
                    className="wide"
                    disabled={busy}
                    onClick={() => setDecision({ kind: 'reopen' })}
                  >
                    <Inbox />
                    {t('detail.reopenBatchBtn')}
                  </button>
                )}
                {split && links.length === 2 && <div className="handoff-message">{t('detail.splitHint')}</div>}
                {viewFiles}
                <Receipt space={space} revision={revision} />
                <details className="handoff-advanced">
                  <summary>
                    {t('detail.manageTransfer')}
                    <ChevronDown size={16} />
                  </summary>
                  {renew}
                  {space.mode === 'relay' && (
                    <button className="wide" disabled={busy} onClick={() => void changeRoom(space)}>
                      <RefreshCw />
                      {space.bidirectional ? t('detail.splitLinksBtn') : t('detail.switchToBidirBtn')}
                    </button>
                  )}
                  {space.mode !== 'send' && forward}
                  <button
                    type="button"
                    className="wide neg"
                    disabled={busy}
                    onClick={() => setDecision({ kind: 'all' })}
                  >
                    <Ban />
                    {links.length > 1 ? t('detail.revokeAllBtn') : t('handoff.revokeLink')}
                  </button>
                  {remove}
                </details>
              </>
            )}
          </>
        )}
      </DialogSheet>
      {qr && space && !expired && !paused && !revoked && (
        <QRModal
          onCopy={qrCopy.current}
          key={qr.id}
          expiresAt={space.expires_at}
          title={linkLabel(space, qr, locale)}
          url={qr.url}
          onClose={() => setQrURL('')}
        />
      )}
    </>
  )
}
