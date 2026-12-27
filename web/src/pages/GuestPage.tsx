import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { IS_DEMO_MODE } from '../lib/demoBackend'
import {
  CheckCircle2,
  CircleAlert,
  ArrowUpFromLine,
  ArrowDownToLine,
  Repeat2,
  Eye,
  LoaderCircle,
  Download,
  Folder,
  LockKeyhole,
  Package,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Trash2,
  X,
} from 'lucide-react'
import type { FileDTO, GuestMeta, LocalUploadTask, TokenRole } from '../types'
import { api, ApiError } from '../lib/api'
import { formatBytes, formatETA, formatExpiry, formatSpeed } from '../lib/format'
import { archiveParts, prepareGuestDownload, ZIP_LIMIT } from '../lib/guestDownload'
import { useI18n, type Locale, type MessageKey, type TranslateFn } from '../lib/i18n'
import { translateError, translateErrorCode } from '../lib/i18n/errors'
import { detectWeChatBrowser, extractFilesFromDataTransfer } from '../lib/mobile'
import { computeBatchProgress, computeTransferPercentage } from '../lib/progress'
import { fileItems, getTaskLabel, hasFolderPicker } from '../lib/transferView'
import { TusUploadController } from '../lib/uploader'
import { DialogSheet } from '../components/DialogSheet'
import { FileThumb, inferThumbKindFromName } from '../components/FileThumb'
import { TransferSilk } from '../components/TransferSilk'
import { WeChatOverlay } from '../components/WeChatOverlay'
import { FilePreview, canPreview } from '../components/FilePreview'
import './guest.css'

function sessionStorageKey(prefix: string, token: string): string {
  return `sf_gs_${prefix}_${token.slice(0, 14)}`
}

function describeGuest(
  meta: GuestMeta,
  role: TokenRole,
  closed: boolean,
  ready: FileDTO[],
  incoming: number,
  exhausted: number,
  t: TranslateFn,
) {
  if (closed || meta.one_time_state === 'closed') return t('guest.descClosed')
  if (meta.token_paused || meta.status === 'paused') return t('guest.descPaused')
  if (meta.master_mode === 'maintenance') return t('guest.descMaintenance')
  if (role === 'download') {
    if (ready.length) {
      const rest = incoming
        ? t('guest.descIncomingSuffix', { count: incoming })
        : meta.upload_closed
          ? t('guest.descUploadClosedSuffix')
          : meta.upload_paused
            ? t('guest.descUploadPausedSuffix')
            : ''
      return (
        t('guest.descReadySummary', {
          count: ready.length,
          size: formatBytes(ready.reduce((sum, f) => sum + f.size, 0)),
        }) + rest
      )
    }
    if (exhausted && !incoming) return t('guest.descExhausted')
    if (meta.upload_closed) return t('guest.descUploadClosedEmpty')
    if (meta.upload_paused) return t('guest.descUploadPausedEmpty')
    return incoming
      ? t('guest.descIncomingWaiting', { count: incoming })
      : t('guest.descWaitingSender')
  }
  if (meta.one_time_state === 'claimed_by_other') return t('guest.descOneTimeClaimed')
  if (meta.intake_state === 'closed') return t('guest.descIntakeClosed')
  if (meta.intake_state === 'paused' || meta.master_mode === 'pause_uploads') return t('guest.descIntakePaused')
  if (meta.capacity_state === 'full') return t('guest.descCapacityFull')
  if (role === 'both') return t('guest.descBoth')
  if (meta.mode === 'relay') return t('guest.descRelayUpload')
  if (meta.receive_policy === 'one_time') return t('guest.descOneTimeHint')
  return t('guest.descBlindReceive')
}

function taskSummary(task: LocalUploadTask, locale: Locale, t: TranslateFn) {
  if (task.state === 'error') {
    return task.errorCode
      ? t(task.errorCode as MessageKey as never)
      : task.errorMessage || t('guest.taskFailedFallback')
  }
  if (task.state === 'ready') return t('guest.taskDone', { size: formatBytes(task.size) })
  if (task.state === 'verifying' || task.state === 'queued') return getTaskLabel(task.state, locale)
  const detail =
    task.state === 'uploading'
      ? `${task.percentage}% · ${formatSpeed(task.speedBps)}${task.etaSeconds ? ' · ' + t('studio.etaLeft', { eta: formatETA(task.etaSeconds, locale) }) : ''}`
      : getTaskLabel(task.state, locale)
  return `${detail} · ${formatBytes(task.uploadedBytes)} / ${formatBytes(task.size)}`
}

export function GuestPage({
  prefix,
  token,
  dark,
}: {
  prefix: 's' | 'r' | 'u' | 'd' | 'x'
  token: string
  dark: boolean
}) {
  const { locale, t } = useI18n()
  const [loading, setLoading] = useState(true)
  const [needPasscode, setNeedPasscode] = useState(false)
  const [passcode, setPasscode] = useState('')
  const [passErr, setPassErr] = useState('')
  const [unlocking, setUnlocking] = useState(false)
  const [fatalErr, setFatalErr] = useState<{ code: string; status?: number; fallback?: string } | null>(null)
  const [loadError, setLoadError] = useState('')
  const [actionError, setActionError] = useState('')
  const [spaceId, setSpaceId] = useState('')
  const [sessionToken, setSessionToken] = useState('')
  const [role, setRole] = useState<TokenRole>('download')
  const [meta, setMeta] = useState<GuestMeta | null>(null)
  const [files, setFiles] = useState<FileDTO[]>([])
  const [myUploads, setMyUploads] = useState<FileDTO[]>([])
  const [localTasks, setLocalTasks] = useState<LocalUploadTask[]>([])
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set())
  const [downloadParts, setDownloadParts] = useState<string[][]>([])
  const [requestedParts, setRequestedParts] = useState<Set<number>>(new Set())
  const [downloading, setDownloading] = useState(false)
  const [previewId, setPreviewId] = useState('')
  const [removeTarget, setRemoveTarget] = useState<FileDTO | null>(null)
  const [removing, setRemoving] = useState(false)
  const [showNoteForm, setShowNoteForm] = useState(false)
  const [uploaderName, setUploaderName] = useState('')
  const [uploaderNote, setUploaderNote] = useState('')
  const [noteSaved, setNoteSaved] = useState(false)
  const [saving, setSaving] = useState(false)
  const [batchClosed, setBatchClosed] = useState(false)
  const [finishing, setFinishing] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [wechatPrompt, setWechatPrompt] = useState(false)
  const isWeChat = useMemo(() => detectWeChatBrowser(), [])
  const fileInputRef = useRef<HTMLInputElement>(null)
  const dirInputRef = useRef<HTMLInputElement>(null)
  const ctrlRef = useRef<TusUploadController | null>(null)
  const mounted = useRef(false)
  const closed = useRef(false)
  const finishingRef = useRef(false)
  const refreshSerial = useRef(0)
  const refreshing = useRef(false)
  const refreshQueued = useRef(false)
  const refreshTimer = useRef<number | null>(null)
  const tRef = useRef(t)
  tRef.current = t

  const endBatch = useCallback(() => {
    closed.current = true
    refreshSerial.current++
    setBatchClosed(true)
    setActionError('')
    setLoadError('')
    setDragging(false)
  }, [])

  const loadFilesAndMeta = useCallback(async function load(
    sid: string,
    st: string,
    r: TokenRole,
    initial?: GuestMeta,
  ): Promise<void> {
    if (closed.current || finishingRef.current || !mounted.current) return
    if (refreshing.current) {
      refreshQueued.current = true
      return
    }
    refreshing.current = true
    const serial = ++refreshSerial.current
    try {
      const info = initial || (await api.guestMeta(sid, st, r))
      if (serial !== refreshSerial.current) return
      setMeta(info)
      const [list, mine] = await Promise.all([
        r !== 'upload' && !info.token_paused && info.status === 'active' ? api.guestListFiles(sid, st) : null,
        r !== 'download' ? api.guestMyUploads(sid, st) : null,
      ])
      if (serial !== refreshSerial.current) return
      setFiles(list?.files || [])
      setPreviewId((id) =>
        id && list?.files?.some((f) => f.file_id === id && f.state === 'ready' && !f.download_exhausted)
          ? id
          : '',
      )
      setMyUploads(mine?.files || [])
      setLoadError('')
    } catch (e) {
      if (serial !== refreshSerial.current || closed.current) return
      if (e instanceof ApiError && [401, 403, 404, 410].includes(e.status)) {
        refreshSerial.current++
        setFatalErr({ code: e.code, status: e.status, fallback: e.message })
      } else {
        setLoadError(translateError(e, tRef.current, 'guest.listRefreshFailed'))
      }
    } finally {
      refreshing.current = false
      if (refreshQueued.current) {
        refreshQueued.current = false
        if (serial === refreshSerial.current) void load(sid, st, r)
      }
    }
  }, [])

  const doUnlock = useCallback(
    async (code?: string) => {
      setUnlocking(true)
      setPassErr('')
      setFatalErr(null)
      const key = sessionStorageKey(prefix, token)
      try {
        let saved = ''
        try {
          saved = sessionStorage.getItem(key) || ''
        } catch {
          /* private tab */
        }
        const res = await api.guestUnlock(token, code, saved)
        if (!mounted.current) return
        try {
          sessionStorage.setItem(key, res.session_token)
        } catch {
          /* keep this session in memory */
        }
        setSpaceId(res.space_id)
        setSessionToken(res.session_token)
        setRole(res.role)
        setMeta(res.meta)
        setNeedPasscode(false)
        setPasscode('')
        await loadFilesAndMeta(res.space_id, res.session_token, res.role, res.meta)
      } catch (e) {
        if (e instanceof ApiError) {
          if (['PASSCODE_REQUIRED', 'INVALID_PASSCODE', 'PASSCODE_LOCKED'].includes(e.code)) {
            setNeedPasscode(true)
            if (e.code !== 'PASSCODE_REQUIRED') setPassErr(translateError(e, tRef.current))
          } else {
            setFatalErr({ code: e.code, status: e.status, fallback: e.message })
          }
        } else {
          setFatalErr({ code: 'NETWORK_ERR' })
        }
      } finally {
        setLoading(false)
        setUnlocking(false)
      }
    },
    [prefix, token, loadFilesAndMeta],
  )

  useEffect(() => {
    mounted.current = true
    const timer = window.setTimeout(() => void doUnlock(), 0)
    return () => {
      mounted.current = false
      refreshSerial.current++
      window.clearTimeout(timer)
    }
  }, [doUnlock])

  const refresh = useCallback(() => {
    if (spaceId && sessionToken) void loadFilesAndMeta(spaceId, sessionToken, role)
  }, [spaceId, sessionToken, role, loadFilesAndMeta])

  const scheduleRefresh = useCallback(() => {
    if (refreshTimer.current !== null || closed.current || !mounted.current) return
    refreshTimer.current = window.setTimeout(() => {
      refreshTimer.current = null
      refresh()
    }, 200)
  }, [refresh])

  useEffect(() => {
    if (!spaceId || !sessionToken || role === 'download' || batchClosed || fatalErr) return
    const ctrl = new TusUploadController(
      { spaceId, isAdmin: false, guestSessionToken: sessionToken },
      setLocalTasks,
      scheduleRefresh,
    )
    ctrlRef.current = ctrl
    return () => {
      ctrl.destroy()
      ctrlRef.current = null
    }
  }, [spaceId, sessionToken, role, scheduleRefresh, batchClosed, fatalErr])

  useEffect(() => {
    if (IS_DEMO_MODE) return
    if (!spaceId || !sessionToken || batchClosed || fatalErr) return
    let es: EventSource | null = null
    try {
      es = new EventSource(`/api/v1/g/${encodeURIComponent(spaceId)}/events?role=${role}`)
      for (const name of [
        'file_started',
        'file_ready',
        'file_deleted',
        'space_updated',
        'token_paused',
        'token_resumed',
      ]) {
        es.addEventListener(name, scheduleRefresh)
      }
      es.addEventListener('file_progress', (e) => {
        if (role === 'upload') return
        try {
          const { file_id, uploaded_bytes } = JSON.parse((e as MessageEvent).data)
          if (!Number.isFinite(uploaded_bytes)) return
          setFiles((prev) =>
            prev.map((f) =>
              f.file_id === file_id && f.state === 'uploading'
                ? { ...f, uploaded_bytes: Math.max(0, Math.min(f.declared_size, uploaded_bytes)) }
                : f,
            ),
          )
        } catch {
          /* ignore malformed progress events */
        }
      })
      es.addEventListener('batch_closed', endBatch)
      const revoke = () => {
        refreshSerial.current++
        setFatalErr({ code: 'LINK_REVOKED' })
        es?.close()
      }
      es.addEventListener('revoked', revoke)
      es.addEventListener('token_revoked', revoke)
      es.addEventListener('error', scheduleRefresh)
    } catch {
      /* fallback timer below */
    }
    const visibleRefresh = () => {
      if (!document.hidden) scheduleRefresh()
    }
    const timer = window.setInterval(visibleRefresh, 15000)
    document.addEventListener('visibilitychange', visibleRefresh)
    window.addEventListener('online', scheduleRefresh)
    return () => {
      es?.close()
      window.clearInterval(timer)
      if (refreshTimer.current !== null) window.clearTimeout(refreshTimer.current)
      refreshTimer.current = null
      document.removeEventListener('visibilitychange', visibleRefresh)
      window.removeEventListener('online', scheduleRefresh)
    }
  }, [spaceId, sessionToken, role, scheduleRefresh, endBatch, batchClosed, fatalErr])

  const canUpload =
    role !== 'download' &&
    !!meta?.accepting_uploads &&
    !batchClosed &&
    !finishing &&
    !fatalErr &&
    !needPasscode &&
    !loading
  const canDownload =
    role !== 'upload' && !meta?.token_paused && meta?.status === 'active' && meta.master_mode !== 'maintenance'
  const canPick = canUpload && !removeTarget && !downloadParts.length && !wechatPrompt && !previewId
  const enqueue = useCallback(
    (items: Array<{ file: File; relPath: string }>, skipped = 0) => {
      if (!canPick || closed.current || finishingRef.current || !ctrlRef.current) return
      setActionError(
        skipped
          ? tRef.current('guest.skippedDrop', { count: skipped })
          : !items.length
            ? tRef.current('guest.noUploadable')
            : '',
      )
      if (items.length) ctrlRef.current.addFiles(items)
    },
    [canPick],
  )

  useEffect(() => {
    let depth = 0
    const onOver = (e: DragEvent) => {
      if (e.dataTransfer?.types.includes('Files')) e.preventDefault()
    }
    const onEnter = (e: DragEvent) => {
      if (!canPick || !e.dataTransfer?.types.includes('Files')) return
      e.preventDefault()
      if (++depth === 1) setDragging(true)
    }
    const onLeave = () => {
      depth = Math.max(0, depth - 1)
      if (!depth) setDragging(false)
    }
    const onDrop = async (e: DragEvent) => {
      if (!e.dataTransfer?.types.includes('Files')) return
      e.preventDefault()
      depth = 0
      setDragging(false)
      if (!canPick) return
      try {
        const result = await extractFilesFromDataTransfer(e.dataTransfer)
        enqueue(result.files, result.skipped)
      } catch {
        setActionError(tRef.current('guest.dropReadFailed'))
      }
    }
    const onPaste = (e: ClipboardEvent) => {
      if (!canPick || (e.target instanceof HTMLElement && e.target.closest('input,textarea,[contenteditable]')))
        return
      const files = Array.from(e.clipboardData?.files || [])
      if (!files.length) return
      e.preventDefault()
      enqueue(fileItems(files))
    }
    window.addEventListener('dragover', onOver)
    window.addEventListener('dragenter', onEnter)
    window.addEventListener('dragleave', onLeave)
    window.addEventListener('drop', onDrop)
    window.addEventListener('paste', onPaste)
    return () => {
      window.removeEventListener('dragover', onOver)
      window.removeEventListener('dragenter', onEnter)
      window.removeEventListener('dragleave', onLeave)
      window.removeEventListener('drop', onDrop)
      window.removeEventListener('paste', onPaste)
    }
  }, [canPick, enqueue])

  const readyFiles = useMemo(() => files.filter((f) => f.state === 'ready' && !f.download_exhausted), [files])
  const exhaustedFiles = useMemo(
    () => files.filter((f) => f.state === 'ready' && f.download_exhausted),
    [files],
  )
  const preview = canDownload ? readyFiles.find((f) => f.file_id === previewId) : null
  const incomingFiles = files.filter((f) => f.state === 'uploading' || f.state === 'verifying')
  const mine = useMemo(() => new Set(myUploads.map((f) => f.file_id)), [myUploads])
  const activeProgress = useMemo(() => computeBatchProgress(localTasks), [localTasks])
  const done = localTasks.filter((task) => task.state === 'ready')
  const failures = localTasks.filter((task) => task.state === 'error')
  const complete = localTasks.length > 0 && done.length === localTasks.length
  const canComplete =
    role === 'upload' &&
    meta?.receive_policy === 'one_time' &&
    !batchClosed &&
    meta.one_time_state !== 'claimed_by_other' &&
    !meta.token_paused &&
    meta.status === 'active' &&
    meta.master_mode === 'normal' &&
    !myUploads.some((f) => f.state === 'uploading' || f.state === 'verifying') &&
    localTasks.every((task) => task.state === 'ready') &&
    (localTasks.length > 0 ||
      (meta.one_time_state === 'claimed_by_you' && myUploads.some((f) => f.state === 'ready')))

  useEffect(() => {
    if (!selectedIds.size) return
    const remaining = new Set(readyFiles.filter((f) => selectedIds.has(f.file_id)).map((f) => f.file_id))
    if (remaining.size !== selectedIds.size) {
      setSelectedIds(remaining)
      setActionError(tRef.current('guest.selectionChanged'))
    }
  }, [readyFiles, selectedIds])

  const doSaveNote = async () => {
    if (saving) return
    setSaving(true)
    setActionError('')
    try {
      const res = await api.guestUpdateNote(spaceId, sessionToken, uploaderName.trim(), uploaderNote.trim())
      ctrlRef.current?.updateAuth({ uploaderName: res.uploader_name, uploaderNote: res.uploader_note })
      setNoteSaved(true)
    } catch (e) {
      setActionError(translateError(e, t, 'guest.saveNoteFailed'))
    } finally {
      setSaving(false)
    }
  }

  const doCompleteBatch = async () => {
    if (!canComplete || finishingRef.current || closed.current) return
    finishingRef.current = true
    refreshSerial.current++
    setFinishing(true)
    setActionError('')
    try {
      await api.guestCompleteBatch(spaceId, sessionToken)
      endBatch()
    } catch (e) {
      if (!closed.current) setActionError(translateError(e, t, 'guest.completeBatchFailed'))
    } finally {
      finishingRef.current = false
      setFinishing(false)
    }
  }

  const doRemove = async () => {
    if (!removeTarget || removing || !mine.has(removeTarget.file_id)) return
    setRemoving(true)
    setActionError('')
    try {
      await api.guestDeleteFile(spaceId, removeTarget.file_id, sessionToken)
      setRemoveTarget(null)
      setSelectedIds((prev) => {
        const next = new Set(prev)
        next.delete(removeTarget.file_id)
        return next
      })
      refresh()
    } catch (e) {
      setActionError(translateError(e, t, 'guest.removeFailed'))
    } finally {
      setRemoving(false)
    }
  }

  const download = async (target: string | string[], partIndex?: number) => {
    if (!canDownload || downloading) return
    if (isWeChat) {
      setWechatPrompt(true)
      return
    }
    setActionError('')
    if (Array.isArray(target) && target.length > ZIP_LIMIT) {
      setRequestedParts(new Set())
      setDownloadParts(archiveParts(target))
      return
    }
    setDownloading(true)
    try {
      const url = await prepareGuestDownload(spaceId, sessionToken, target, locale)
      if (!mounted.current) return
      window.location.assign(url)
      if (partIndex !== undefined) setRequestedParts((prev) => new Set([...prev, partIndex]))
    } catch (e) {
      setActionError(
        e instanceof Error && !(e instanceof TypeError) && !(e instanceof ApiError) && e.message
          ? e.message
          : translateError(e, t, 'guest.downloadPrepFailed'),
      )
      scheduleRefresh()
    } finally {
      setDownloading(false)
    }
  }

  const silkMode =
    prefix === 'x' || prefix === 'u' || prefix === 'd' ? 'relay' : prefix === 'r' ? 'receive' : 'send'
  const delivered = role === 'upload' && complete && !batchClosed
  const HeroIcon = role === 'upload' ? ArrowUpFromLine : role === 'both' ? Repeat2 : ArrowDownToLine
  const roleLabel =
    role === 'both'
      ? t('guest.roleBoth')
      : role === 'upload'
        ? meta?.mode === 'relay'
          ? t('guest.roleRelayUpload')
          : t('guest.roleReceiveUpload')
        : meta?.mode === 'relay'
          ? t('guest.roleRelayDownload')
          : t('guest.roleDownload')
  const activeView = !!meta && !loading && !fatalErr && !needPasscode
  const downloadIds = useMemo(
    () => readyFiles.filter((f) => !selectedIds.size || selectedIds.has(f.file_id)).map((f) => f.file_id),
    [readyFiles, selectedIds],
  )
  const downloadCount = downloadIds.length
  const oneFile = downloadCount === 1
  const actionAlert = actionError && (
    <div className="auth-err" role="alert">
      {actionError}
    </div>
  )
  const chooseFiles = (input: HTMLInputElement) => {
    const picked = Array.from(input.files || [])
    input.value = ''
    if (picked.length) enqueue(fileItems(picked))
  }

  return (
    <section
      className={
        'guest in guest-view' + (activeView ? ' guest-open' : '') + (dragging && canPick ? ' guest-hover' : '')
      }
    >
      <div className="guest-art">
        <TransferSilk mode={silkMode} dark={dark} dragging={dragging && canPick} progress={activeProgress} />
      </div>
      <input ref={fileInputRef} type="file" multiple hidden onChange={(e) => chooseFiles(e.currentTarget)} />
      <input
        ref={dirInputRef}
        type="file"
        multiple
        hidden
        {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
        onChange={(e) => chooseFiles(e.currentTarget)}
      />

      {loading ? (
        <div className="guest-connecting" role="status">
          <LoaderCircle size={20} />
          {t('guest.connecting')}
        </div>
      ) : fatalErr ? (
        <>
          <h1>
            {fatalErr.code === 'LINK_EXPIRED'
              ? t('guest.fatalExpired')
              : fatalErr.code === 'ONE_TIME_CONSUMED'
                ? t('guest.fatalOneTime')
                : fatalErr.code === 'LINK_REVOKED'
                  ? t('guest.fatalRevoked')
                  : fatalErr.code === 'NOT_FOUND'
                    ? t('guest.fatalNotFound')
                    : t('guest.fatalGeneric')}
          </h1>
          <p role="alert">
            {fatalErr.code === 'NETWORK_ERR'
              ? t('guest.networkFailed')
              : fatalErr.code === 'LINK_REVOKED' && !fatalErr.fallback
                ? t('guest.revokedByOwner')
                : translateErrorCode(fatalErr.code, t, fatalErr.fallback, fatalErr.status)}
          </p>
          {!['LINK_EXPIRED', 'LINK_REVOKED', 'ONE_TIME_CONSUMED', 'NOT_FOUND'].includes(fatalErr.code) && (
            <button type="button" className="alt" onClick={() => window.location.reload()}>
              <RefreshCw /> {t('app.reconnect')}
            </button>
          )}
        </>
      ) : needPasscode ? (
        <>
          <h1>{t('guest.passcodeTitle')}</h1>
          <p>{t('guest.passcodeLead')}</p>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              if (!unlocking) void doUnlock(passcode.trim())
            }}
            style={{ maxWidth: 340, margin: '0 auto', textAlign: 'left' }}
          >
            <label className="sf-label">
              {t('guest.passcodeLabel')}
              <input
                type="text"
                autoComplete="off"
                value={passcode}
                onChange={(e) => setPasscode(e.target.value)}
                required
                autoFocus
              />
            </label>
            {passErr && (
              <div className="auth-err" role="alert">
                {passErr}
              </div>
            )}
            <div className="acts" style={{ marginTop: 18 }}>
              <button
                type="submit"
                className="primary"
                disabled={unlocking || !passcode.trim()}
                style={{ width: '100%' }}
              >
                <LockKeyhole /> {unlocking ? t('auth.verifying') : t('guest.continue')}
              </button>
            </div>
          </form>
        </>
      ) : meta ? (
        <>
          <div className="guest-heading">
            <div className="guest-kicker">
              <HeroIcon size={16} />
              {roleLabel}
            </div>
            <h1>
              {dragging && canPick
                ? t('guest.dropTitle')
                : meta.title ||
                  (role === 'upload'
                    ? t('guest.defaultUploadTitle')
                    : role === 'both'
                      ? t('guest.defaultRoomTitle')
                      : t('guest.defaultDownloadTitle'))}
            </h1>
            {meta.note && <p style={{ overflowWrap: 'anywhere', whiteSpace: 'pre-wrap' }}>{meta.note}</p>}
            <p role="status" className="guest-caption">
              {describeGuest(meta, role, batchClosed, readyFiles, incomingFiles.length, exhaustedFiles.length, t)}
            </p>
            {(delivered || batchClosed) && (
              <div className="guest-delivered" role="status">
                <CheckCircle2 size={19} />
                <span>
                  {done.length > 0
                    ? t('guest.deliveredSummary', {
                        count: done.length,
                        size: formatBytes(done.reduce((n, task) => n + task.size, 0)),
                      })
                    : t('guest.batchDone')}
                </span>
              </div>
            )}
            {loadError && !batchClosed && (
              <div className="auth-err" role="alert">
                {loadError}{' '}
                <button type="button" onClick={refresh}>
                  {t('common.reload')}
                </button>
              </div>
            )}
            {!removeTarget && !downloadParts.length && actionAlert}
            <div className="acts">
              {canUpload && (
                <>
                  <button
                    type="button"
                    className={canComplete ? 'alt' : 'primary'}
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <Plus /> {delivered ? t('guest.addMore') : t('mode.send.primary')}
                  </button>
                  {hasFolderPicker() && (
                    <button type="button" className="alt" onClick={() => dirInputRef.current?.click()}>
                      <Folder /> {t('studio.pickFolder')}
                    </button>
                  )}
                </>
              )}
              {canDownload && readyFiles.length > 0 && (
                <button
                  type="button"
                  className={canUpload ? 'alt' : 'primary'}
                  disabled={downloading || !downloadCount}
                  onClick={() => void download(oneFile ? downloadIds[0] : downloadIds)}
                >
                  {oneFile ? <Download /> : <Package />}
                  {downloading
                    ? t('studio.preparing')
                    : oneFile
                      ? selectedIds.size
                        ? t('library.downloadSelectedFile')
                        : t('library.downloadFile')
                      : downloadCount > ZIP_LIMIT
                        ? t('guest.downloadInBatches')
                        : selectedIds.size
                          ? t('library.downloadSelectedZip', { count: downloadCount })
                          : t('guest.downloadAllZip')}
                </button>
              )}
              {!canUpload && !(canDownload && readyFiles.length) && !batchClosed && !meta.upload_closed && (
                <button type="button" className="alt" onClick={refresh}>
                  <RefreshCw /> {t('guest.refreshStatus')}
                </button>
              )}
            </div>

            {canUpload && (
              <div style={{ marginTop: 14 }}>
                <button
                  type="button"
                  className="muted"
                  aria-expanded={showNoteForm}
                  onClick={() => setShowNoteForm((v) => !v)}
                >
                  {showNoteForm ? t('guest.hideNote') : t('guest.addNote')}
                </button>
                {showNoteForm && (
                  <div className="block" style={{ textAlign: 'left', marginTop: 10 }}>
                    <label className="sf-label" style={{ marginTop: 0 }}>
                      {t('guest.fieldName')}
                      <input
                        type="text"
                        maxLength={80}
                        placeholder={t('guest.placeholderName')}
                        disabled={saving}
                        value={uploaderName}
                        onChange={(e) => {
                          setUploaderName(e.target.value)
                          setNoteSaved(false)
                        }}
                      />
                    </label>
                    <label className="sf-label">
                      {t('guest.fieldNote')}
                      <input
                        type="text"
                        maxLength={300}
                        placeholder={t('guest.placeholderNote')}
                        disabled={saving}
                        value={uploaderNote}
                        onChange={(e) => {
                          setUploaderNote(e.target.value)
                          setNoteSaved(false)
                        }}
                      />
                    </label>
                    <div className="acts" style={{ justifyContent: 'flex-end', marginTop: 12 }}>
                      <button
                        type="button"
                        className="alt"
                        disabled={saving || noteSaved}
                        onClick={() => void doSaveNote()}
                      >
                        {saving ? t('common.saving') : noteSaved ? t('guest.saved') : t('guest.saveNote')}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            )}

            {canComplete && (
              <div className="acts" style={{ marginTop: 18 }}>
                <button
                  type="button"
                  className="primary"
                  disabled={finishing}
                  onClick={() => void doCompleteBatch()}
                >
                  {finishing ? t('guest.finishing') : t('guest.completeBatchBtn')}
                </button>
              </div>
            )}

            <small className="foot-note">
              {batchClosed ? t('guest.batchCompletedFoot') : formatExpiry(meta.expires_at, locale)}
              {!batchClosed && meta.max_file_bytes > 0 && role !== 'download'
                ? t('guest.maxFileFoot', { size: formatBytes(meta.max_file_bytes) })
                : ''}
              {t('guest.noAccountFoot')}
            </small>
          </div>
          {localTasks.length > 0 && (
            <div className="guest-files">
              <div className="section between">
                <h2>{complete ? t('guest.thisDelivery') : t('guest.uploadProgress')}</h2>
                <small>
                  {t('guest.doneRatio', { done: done.length, total: localTasks.length })}
                  {activeProgress != null && ' · ' + Math.floor(activeProgress * 100) + '%'}
                </small>
              </div>
              {failures.length > 0 && !batchClosed && (
                <div className="guest-failures" role="alert">
                  <CircleAlert size={18} />
                  <span>{t('guest.failedCount', { count: failures.length })}</span>
                  <button
                    className="muted"
                    disabled={!canUpload}
                    onClick={() => failures.forEach((task) => ctrlRef.current?.resume(task.localId))}
                  >
                    <RefreshCw />
                    {t('guest.retryFailed')}
                  </button>
                </div>
              )}
              {localTasks.map((task) => (
                <div className="guest-file-row" key={task.localId}>
                  <div style={{ minWidth: 0 }}>
                    <b style={{ display: 'block', fontSize: 14 }} className="ellipsis" title={task.name}>
                      {task.name}
                    </b>
                    <small
                      style={{
                        overflowWrap: 'anywhere',
                        color: task.state === 'error' ? 'var(--bad)' : undefined,
                      }}
                    >
                      {taskSummary(task, locale, t)}
                    </small>
                    {task.state !== 'ready' && (
                      <progress
                        aria-label={t('library.fileProgressAria', { name: task.name })}
                        value={task.percentage}
                        max={100}
                      />
                    )}
                  </div>
                  <div className="line" style={{ gap: 4 }}>
                    {!batchClosed && (task.state === 'uploading' || task.state === 'queued') && (
                      <button
                        type="button"
                        className="icon"
                        aria-label={t('library.pauseFileAria', { name: task.name })}
                        onClick={() => ctrlRef.current?.pause(task.localId)}
                      >
                        <Pause />
                      </button>
                    )}
                    {!batchClosed &&
                      (task.state === 'paused' ||
                        task.state === 'paused_offline' ||
                        task.state === 'paused_background' ||
                        task.state === 'error') && (
                        <button
                          type="button"
                          className="icon"
                          disabled={
                            !!meta.token_paused || meta.status === 'paused' || meta.master_mode !== 'normal'
                          }
                          title={task.state === 'error' ? t('common.retry') : t('common.resume')}
                          aria-label={t('library.resumeFileAria', { name: task.name })}
                          onClick={() => ctrlRef.current?.resume(task.localId)}
                        >
                          {task.state === 'error' ? <RefreshCw /> : <Play />}
                        </button>
                      )}
                    {!batchClosed &&
                      task.state !== 'ready' &&
                      task.state !== 'cancelled' &&
                      task.state !== 'verifying' && (
                        <button
                          type="button"
                          className="icon"
                          aria-label={t('library.cancelFileAria', { name: task.name })}
                          onClick={() => ctrlRef.current?.cancel(task.localId)}
                        >
                          <X />
                        </button>
                      )}
                    {task.state === 'ready' && <CheckCircle2 size={18} style={{ color: 'var(--good)' }} />}
                  </div>
                </div>
              ))}
            </div>
          )}

          {role === 'upload' && myUploads.length > 0 && localTasks.length === 0 && (
            <div className="guest-files">
              <div className="section between">
                <h2>{t('guest.thisBatchFiles')}</h2>
                <small>{t('studio.filesBadge', { count: myUploads.length })}</small>
              </div>
              {myUploads.some((f) => f.state === 'uploading') && !batchClosed && (
                <small className="guest-preview-tip">{t('guest.reselectResumeTip')}</small>
              )}
              {myUploads.map((f) => (
                <div className="guest-file-row" key={f.file_id}>
                  <div className="cell">
                    <FileThumb kind={inferThumbKindFromName(f.name, f.mime_type)} />
                    <span>
                      <b>{f.name}</b>
                      <small>{formatBytes(f.size)}</small>
                    </span>
                  </div>
                  <span className={'status ' + (f.state === 'ready' ? '' : 'wait')}>
                    {f.state === 'ready'
                      ? t('guest.submitted')
                      : f.state === 'verifying'
                        ? t('status.verifying')
                        : t('guest.incomplete')}
                  </span>
                </div>
              ))}
            </div>
          )}

          {canDownload && (readyFiles.length > 0 || incomingFiles.length > 0 || exhaustedFiles.length > 0) && (
            <div className="guest-files">
              <div className="section between">
                <h2>{t('guest.fileList')}</h2>
                {selectedIds.size ? (
                  <button type="button" className="muted" onClick={() => setSelectedIds(new Set())}>
                    {t('library.clearSelection', { count: selectedIds.size })}
                  </button>
                ) : (
                  <small>{t('guest.downloadableCount', { count: readyFiles.length })}</small>
                )}
              </div>
              {selectedIds.size > 0 && downloadCount > 0 && (
                <div className="selection-dock">
                  <span aria-live="polite">
                    {t('guest.selectedDock', {
                      count: downloadCount,
                      size: formatBytes(
                        readyFiles.reduce((n, f) => n + (selectedIds.has(f.file_id) ? f.size : 0), 0),
                      ),
                    })}
                  </span>
                  <button
                    type="button"
                    className="primary"
                    disabled={downloading}
                    onClick={() => void download(oneFile ? downloadIds[0] : downloadIds)}
                  >
                    <Download size={17} />
                    {downloading ? t('guest.preparingShort') : t('guest.downloadSelectedBtn')}
                  </button>
                </div>
              )}
              {(meta.max_downloads ?? 0) > 0 && readyFiles.some(canPreview) && (
                <small className="guest-preview-tip">{t('guest.previewQuotaTip')}</small>
              )}
              {exhaustedFiles.map((f) => (
                <div className="guest-file-row" key={f.file_id}>
                  <div className="cell">
                    <FileThumb kind={inferThumbKindFromName(f.name, f.mime_type)} />
                    <span>
                      <b>{f.name}</b>
                      <small>{formatBytes(f.size)}</small>
                    </span>
                  </div>
                  <div className="line">
                    <span className="status off">{t('status.limitReached')}</span>
                    {role === 'both' && meta.bidirectional && mine.has(f.file_id) && (
                      <button
                        type="button"
                        className="icon neg"
                        aria-label={t('guest.removeFromRoomAria', { name: f.name })}
                        onClick={() => {
                          setActionError('')
                          setRemoveTarget(f)
                        }}
                      >
                        <Trash2 />
                      </button>
                    )}
                  </div>
                </div>
              ))}
              {incomingFiles.map((f) => (
                <div className="guest-file-row" key={f.file_id}>
                  <div className="cell">
                    <FileThumb kind={inferThumbKindFromName(f.name, f.mime_type)} />
                    <span>
                      <b>{f.name}</b>
                      <small>
                        {formatBytes(f.uploaded_bytes)} / {formatBytes(f.declared_size)}
                      </small>
                      <progress
                        max={100}
                        value={computeTransferPercentage(
                          f.uploaded_bytes,
                          f.declared_size,
                          f.state === 'verifying' ? 'verifying' : 'uploading',
                        )}
                        aria-label={t('library.fileProgressAria', { name: f.name })}
                      />
                    </span>
                  </div>
                  <span className="status wait">
                    {f.state === 'verifying' ? t('status.verifying') : t('library.transferring')}
                  </span>
                </div>
              ))}
              {readyFiles.map((f) => (
                <div className="guest-file-row" key={f.file_id}>
                  <label className="cell" title={f.rel_path ? f.rel_path + '/' + f.name : f.name}>
                    {readyFiles.length > 1 && (
                      <input
                        type="checkbox"
                        checked={selectedIds.has(f.file_id)}
                        aria-label={t('library.selectFileAria', { name: f.name })}
                        style={{ width: 18, height: 18, accentColor: 'var(--blue)', flexShrink: 0 }}
                        onChange={(e) => {
                          const checked = e.currentTarget.checked
                          setSelectedIds((prev) => {
                            const next = new Set(prev)
                            if (checked) next.add(f.file_id)
                            else next.delete(f.file_id)
                            return next
                          })
                        }}
                      />
                    )}
                    <FileThumb kind={inferThumbKindFromName(f.name, f.mime_type)} />
                    <span>
                      <b>{f.name}</b>
                      <small>
                        {f.rel_path ? f.rel_path + '/ · ' : ''}
                        {formatBytes(f.size)}
                      </small>
                    </span>
                  </label>
                  <div className="line" style={{ gap: 4 }}>
                    {canPreview(f) && (
                      <button
                        type="button"
                        className="icon"
                        title={t('common.preview')}
                        aria-label={t('library.previewFileAria', { name: f.name })}
                        onClick={() => setPreviewId(f.file_id)}
                      >
                        <Eye />
                      </button>
                    )}
                    <button
                      type="button"
                      className="icon"
                      title={t('common.download')}
                      aria-label={t('library.downloadFileAria', { name: f.name })}
                      disabled={downloading}
                      onClick={() => void download(f.file_id)}
                    >
                      <Download />
                    </button>
                    {role === 'both' && meta.bidirectional && mine.has(f.file_id) && (
                      <button
                        type="button"
                        className="icon neg"
                        aria-label={t('guest.removeFromRoomAria', { name: f.name })}
                        onClick={() => {
                          setActionError('')
                          setRemoveTarget(f)
                        }}
                      >
                        <Trash2 />
                      </button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}

          {preview && (
            <FilePreview
              key={preview.file_id}
              file={preview}
              guest={{ spaceId, session: sessionToken, limited: (meta.max_downloads ?? 0) > 0 }}
              onClose={() => setPreviewId('')}
              onDownload={() => void download(preview.file_id)}
            />
          )}

          <DialogSheet
            open={!!removeTarget}
            title={t('guest.removeDialogTitle')}
            onClose={() => {
              if (!removing) setRemoveTarget(null)
            }}
          >
            <p style={{ overflowWrap: 'anywhere' }}>
              {t('guest.removeDialogBody', { name: removeTarget?.name || '' })}
            </p>
            {actionAlert}
            <div className="acts">
              <button type="button" className="alt" disabled={removing} onClick={() => setRemoveTarget(null)}>
                {t('common.cancel')}
              </button>
              <button
                type="button"
                className="primary danger"
                disabled={removing}
                onClick={() => void doRemove()}
              >
                {removing ? t('guest.removing') : t('guest.confirmRemove')}
              </button>
            </div>
          </DialogSheet>
          <DialogSheet
            open={downloadParts.length > 0}
            title={t('guest.batchDownloadTitle')}
            onClose={() => setDownloadParts([])}
          >
            <p>{t('guest.batchDownloadDesc', { limit: ZIP_LIMIT })}</p>
            {actionAlert}
            {downloadParts.map((part, i) => (
              <button
                type="button"
                className="wide"
                key={i}
                disabled={downloading}
                onClick={() => void download(part, i)}
              >
                <Package /> {t('guest.batchPartLabel', { index: i + 1, count: part.length })}
                {requestedParts.has(i) ? t('guest.batchPartRequested') : ''} <Download />
              </button>
            ))}
          </DialogSheet>
        </>
      ) : null}
      {wechatPrompt && <WeChatOverlay onClose={() => setWechatPrompt(false)} />}
    </section>
  )
}
