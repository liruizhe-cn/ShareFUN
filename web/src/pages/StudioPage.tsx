import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowDownLeft,
  Inbox,
  Pin,
  Archive,
  WandSparkles,
  ArrowRight,
  ArrowUpRight,
  ChevronDown,
  Ellipsis,
  Folder,
  Link2,
  Pause,
  Play,
  Plus,
  Repeat2,
  SlidersHorizontal,
  X,
} from 'lucide-react'
import type { AuthMe, ReceivePolicy, SpaceDTO, TransferMode } from '../types'
import { api } from '../lib/api'
import { fileCounts, getTaskLabel, hasFolderPicker, fileItems, isApple, statusOf } from '../lib/transferView'
import {
  randomPasscode,
  formatBytes,
  formatETA,
  formatRelativeTime,
  formatSpeed,
  formatDateTime,
  formatExpiry,
} from '../lib/format'
import { useI18n, type MessageKey, type TranslateFn } from '../lib/i18n'
import { translateError } from '../lib/i18n/errors'
import { extractFilesFromDataTransfer } from '../lib/mobile'
import { useTransferStore } from '../lib/transferStore'
import { TransferStage, getModeMeta } from '../components/TransferStage'
import { FileThumb, inferThumbKindForSpace } from '../components/FileThumb'
import { QuickLinkButton } from '../components/CopyLinkButton'
import { DialogSheet } from '../components/DialogSheet'
import { SpaceDetailModal } from '../components/SpaceDetailModal'

interface ModeDraft {
  title: string
  note: string
  expirySec: number
  policy: ReceivePolicy
  passcode: string
  limitGB: string
  maxDownloads: string
  bidirectional: boolean
}

function makeDefaultDrafts(maxExpirySec: number): Record<TransferMode, ModeDraft> {
  const clamp = (sec: number) => (maxExpirySec > 0 && (sec === 0 || sec > maxExpirySec) ? maxExpirySec : sec)
  return {
    send: {
      title: '',
      note: '',
      expirySec: clamp(7 * 86400),
      policy: 'multi',
      passcode: '',
      limitGB: '',
      maxDownloads: '',
      bidirectional: false,
    },
    receive: {
      title: '',
      note: '',
      expirySec: clamp(86400),
      policy: 'multi',
      passcode: '',
      limitGB: '',
      maxDownloads: '',
      bidirectional: false,
    },
    relay: {
      title: '',
      note: '',
      expirySec: clamp(7 * 86400),
      policy: 'multi',
      passcode: '',
      limitGB: '',
      maxDownloads: '',
      bidirectional: false,
    },
  }
}

function getExpiryOptions(t: TranslateFn): Array<{ label: string; seconds: number }> {
  return [
    { label: t('expiry.1h'), seconds: 3600 },
    { label: t('expiry.24h'), seconds: 86400 },
    { label: t('expiry.3d'), seconds: 3 * 86400 },
    { label: t('expiry.7d'), seconds: 7 * 86400 },
    { label: t('expiry.30d'), seconds: 30 * 86400 },
    { label: t('expiry.forever'), seconds: 0 },
  ]
}

function expiryLabel(sec: number, t: TranslateFn): string {
  if (sec <= 0) return t('expiry.validForever')
  const found = getExpiryOptions(t).find((x) => x.seconds === sec)
  if (found) return t('expiry.validLabel', { label: found.label })
  if (sec >= 86400) return t('expiry.validDays', { n: Math.round(sec / 86400) })
  return t('expiry.validHours', { n: Math.max(1, Math.round(sec / 3600)) })
}

export function StudioPage({
  auth,
  mode,
  dark,
  onModeChange,
  onOpenLibrary,
  onOpenSpaceDetail,
}: {
  auth: AuthMe
  mode: TransferMode
  dark: boolean
  onModeChange: (m: TransferMode, replace?: boolean) => void
  onOpenLibrary: () => void
  onOpenSpaceDetail: (spaceId: string) => void
}) {
  const { locale, t } = useI18n()
  const modeMeta = getModeMeta(t)
  const {
    activeSendSpace,
    loaded,
    syncError,
    revision,
    enqueueSendFiles,
    tasksBySpace,
    pauseTask,
    resumeTask,
    cancelTask,
    resetSendSession,
    recentSpaces,
    refreshAdminState,
    overallUploadProgress,
    showToast,
  } = useTransferStore()

  const caps = auth.capabilities || {
    can_send: true,
    can_receive: true,
    can_relay: true,
    can_permanent_receive: true,
  }
  const maxExpirySec = auth.limits?.effective_max_expiry_seconds ?? -1

  const allowedModes = useMemo<TransferMode[]>(() => {
    const list: TransferMode[] = []
    if (caps.can_send) list.push('send')
    if (caps.can_receive) list.push('receive')
    if (caps.can_relay) list.push('relay')
    return list
  }, [caps.can_send, caps.can_receive, caps.can_relay])

  useEffect(() => {
    if (allowedModes.length > 0 && !allowedModes.includes(mode)) {
      onModeChange(allowedModes[0], true)
    }
  }, [allowedModes, mode, onModeChange])

  const [drafts, setDrafts] = useState<Record<TransferMode, ModeDraft>>(() => makeDefaultDrafts(maxExpirySec))
  const [presetNote, setPresetNote] = useState('')
  const presetKey = 'sf.preferences.2:' + auth.user_id + ':' + mode
  const expiryOptions = getExpiryOptions(t)
  const availableExpiryOpts = expiryOptions.filter(
    (o) =>
      (maxExpirySec <= 0 || (o.seconds > 0 && o.seconds <= maxExpirySec)) &&
      !(mode === 'receive' && !caps.can_permanent_receive && o.seconds === 0),
  )
  if (maxExpirySec > 0 && !availableExpiryOpts.some((o) => o.seconds === maxExpirySec)) {
    availableExpiryOpts.push({
      seconds: maxExpirySec,
      label: t('expiry.capSuffix', { label: expiryLabel(maxExpirySec, t) }),
    })
  }

  function preset(action: 'save' | 'load' | 'clear') {
    try {
      if (!auth.user_id) throw Error()
      if (action === 'clear') {
        localStorage.removeItem(presetKey)
        setPresetNote(t('studio.presetCleared'))
        return
      }
      if (action === 'save') {
        const { policy, expirySec, limitGB, maxDownloads, bidirectional } = curDraft
        localStorage.setItem(
          presetKey,
          JSON.stringify({ policy, expirySec, limitGB, maxDownloads, bidirectional }),
        )
        setPresetNote(t('studio.presetSaved'))
        return
      }
      const v = JSON.parse(localStorage.getItem(presetKey) || 'null')
      if (!v) {
        setPresetNote(t('studio.presetNone'))
        return
      }
      if (
        !availableExpiryOpts.some((o) => o.seconds === v.expirySec) ||
        !['multi', 'one_time', 'permanent'].includes(v.policy) ||
        (v.policy === 'permanent' && !caps.can_permanent_receive) ||
        !/^([0-9]+(\.[0-9]+)?)?$/.test(v.limitGB) ||
        !/^\d*$/.test(v.maxDownloads)
      ) {
        setPresetNote(t('studio.presetChanged'))
        return
      }
      updateDraft({
        policy: v.policy,
        expirySec: v.expirySec,
        limitGB: String(v.limitGB),
        maxDownloads: String(v.maxDownloads),
        bidirectional: v.bidirectional === true,
      })
      setPresetNote(t('studio.presetApplied'))
    } catch {
      setPresetNote(t('studio.presetStorageError'))
    }
  }

  const [newInbox, setNewInbox] = useState(false)
  const [backup, setBackup] = useState<ModeDraft | null>(null)
  const [optionsOpen, setOptionsOpen] = useState(false)
  useEffect(() => {
    setPresetNote('')
  }, [mode, optionsOpen])
  const [detailModal, setDetailModal] = useState<{
    id: string
    freshTitle?: string
    initial?: SpaceDTO
    passcode?: string
  } | null>(null)
  const [pending, setPending] = useState<{ id: string; count: number; filename: string } | null>(null)
  const [delivered, finish] = useState<SpaceDTO | null>(null)
  const [fixed, setFixed] = useState<SpaceDTO[]>([])
  const [fixedError, setFixedError] = useState(false)
  const [fixedLoading, setFixedLoading] = useState(true)
  const [moreInboxes, setMoreInboxes] = useState(false)

  useEffect(() => {
    if (mode !== 'receive' || !caps.can_receive || !revision) return
    let live = true
    api
      .adminListSpaces({ fixed_inbox: true, limit: 50 })
      .then((res) => {
        if (live) {
          setFixed(res.spaces || [])
          setFixedError(false)
        }
      })
      .catch(() => {
        if (live) setFixedError(true)
      })
      .finally(() => {
        if (live) setFixedLoading(false)
      })
    return () => {
      live = false
    }
  }, [mode, revision, caps.can_receive])

  const [dragging, setDragging] = useState(false)
  const [creating, setCreating] = useState(false)

  useEffect(() => {
    if (!pending || mode !== 'send' || optionsOpen || detailModal) return
    const current = recentSpaces.find((s) => s.id === pending.id)
    if (!current || current.status !== 'active') return
    const { ready } = fileCounts(current)
    const batch = tasksBySpace[pending.id] || []
    if (
      !batch.some((task) => task.state === 'error') &&
      (ready !== pending.count || batch.some((task) => task.state !== 'ready'))
    )
      return
    if (document.querySelector('dialog[open]') || document.hidden) return
    if (batch.some((task) => task.state === 'error')) {
      setPending(null)
      setDetailModal({ id: current.id, initial: current, freshTitle: t('mode.send.title') })
    } else finish((old) => (old?.id === current.id ? old : current))
  }, [pending, mode, recentSpaces, tasksBySpace, optionsOpen, detailModal, t])

  useEffect(() => {
    if (!delivered) return
    if (
      !pending ||
      pending.id !== delivered.id ||
      mode !== 'send' ||
      optionsOpen ||
      detailModal ||
      dragging
    ) {
      finish(null)
      return
    }
    const timer = window.setTimeout(
      () => {
        finish(null)
        setPending(null)
        if (!document.querySelector('dialog[open]') && !document.hidden)
          setDetailModal({ id: delivered.id, initial: delivered, freshTitle: t('mode.send.title') })
      },
      window.matchMedia('(prefers-reduced-motion:reduce)').matches ? 0 : 360,
    )
    return () => window.clearTimeout(timer)
  }, [delivered, mode, pending, detailModal, optionsOpen, dragging, t])

  const openDetail = (id: string) => {
    setPending((old) => (old?.id === id ? null : old))
    setDetailModal({ id })
  }
  const dropped = useRef(0)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const dirInputRef = useRef<HTMLInputElement>(null)
  const dragDepthRef = useRef(0)

  const editingMode = useRef(mode)
  useEffect(() => {
    const changed = editingMode.current
    editingMode.current = mode
    if (mode !== changed && optionsOpen && backup) {
      setDrafts((prev) => ({ ...prev, [changed]: backup }))
      setOptionsOpen(false)
      setBackup(null)
    }
  }, [mode, optionsOpen, backup])

  const curDraft = drafts[mode]
  const updateDraft = (patch: Partial<ModeDraft>) => {
    setDrafts((prev) => ({ ...prev, [mode]: { ...prev[mode], ...patch } }))
  }

  const handleSendFiles = useCallback(
    async (items: Array<{ file: File; relPath: string }>) => {
      if (items.length === 0) return
      if (!caps.can_send) {
        showToast(t('studio.sendDisabledToast'), { tone: 'danger' })
        return
      }
      const d = drafts.send
      setPending(null)
      try {
        setCreating(true)
        resetSendSession()
        const created = await enqueueSendFiles(items, {
          title: d.title.trim() || undefined,
          note: d.note.trim() || undefined,
          passcode: d.passcode.trim() || undefined,
          expires_in_seconds: d.expirySec,
          max_downloads: d.maxDownloads.trim() ? Number(d.maxDownloads) : undefined,
        })
        setDrafts((prev) => ({ ...prev, send: makeDefaultDrafts(maxExpirySec).send }))
        if (!d.passcode.trim())
          setPending({ id: created.id, count: items.length, filename: items[0].file.name })
        else
          setDetailModal({
            id: created.id,
            initial: created,
            passcode: d.passcode.trim(),
            freshTitle: t('studio.linkCreatedTitle'),
          })
      } catch (e) {
        showToast(translateError(e, t, 'studio.createSendFailed'), { tone: 'danger' })
      } finally {
        setCreating(false)
      }
    },
    [caps.can_send, drafts.send, enqueueSendFiles, maxExpirySec, resetSendSession, showToast, t],
  )

  const handleCreateSpace = async () => {
    if (mode === 'send') {
      fileInputRef.current?.click()
      return
    }
    if (creating || !allowedModes.includes(mode)) return
    const d = drafts[mode]
    const limitBytes = d.limitGB.trim() ? Math.round(Number(d.limitGB) * 1024 * 1024 * 1024) : undefined
    if (d.limitGB.trim() && (!Number.isSafeInteger(limitBytes) || (limitBytes ?? 0) <= 0)) {
      showToast(t('studio.invalidLimitGB'), { tone: 'danger' })
      return
    }
    setCreating(true)
    try {
      const created = await api.adminCreateSpace({
        mode,
        title: d.title.trim() || (mode === 'receive' ? t('detail.defaultReceive') : t('mode.relay.title')),
        note: d.note.trim() || undefined,
        receive_policy: mode === 'receive' ? d.policy : 'multi',
        bidirectional: mode === 'relay' ? d.bidirectional : false,
        passcode: d.passcode.trim() || undefined,
        expires_in_seconds: mode === 'receive' && d.policy === 'permanent' ? 0 : d.expirySec,
        max_total_bytes: limitBytes,
      })
      setDrafts((prev) => ({ ...prev, [mode]: makeDefaultDrafts(maxExpirySec)[mode] }))
      void refreshAdminState()
      setDetailModal({
        id: created.id,
        initial: created,
        passcode: d.passcode.trim(),
        freshTitle:
          mode === 'receive'
            ? t('studio.receiveReadyTitle')
            : d.bidirectional
              ? t('studio.roomReadyTitle')
              : t('studio.relayReadyTitle'),
      })
    } catch (e) {
      showToast(translateError(e, t, 'studio.createFailed'), { tone: 'danger' })
    } finally {
      setCreating(false)
    }
  }

  useEffect(() => {
    setDragging(false)
    setPending(null)
    setNewInbox(false)
    dragDepthRef.current = 0
    setCreating(false)
    return () => {
      dropped.current++
    }
  }, [mode])

  useEffect(() => {
    const canDrop = () =>
      mode === 'send' && caps.can_send && !creating && !document.querySelector('dialog[open]')
    const isFiles = (e: DragEvent) => e.dataTransfer?.types.includes('Files')
    const onDragOver = (e: DragEvent) => {
      if (!isFiles(e)) return
      e.preventDefault()
      if (!canDrop()) return
    }
    const onDragEnter = (e: DragEvent) => {
      if (!isFiles(e)) return
      e.preventDefault()
      if (!canDrop()) return
      dragDepthRef.current++
      if (dragDepthRef.current === 1) setDragging(true)
    }
    const onDragLeave = () => {
      dragDepthRef.current = Math.max(0, dragDepthRef.current - 1)
      if (dragDepthRef.current === 0) setDragging(false)
    }
    const onDrop = (e: DragEvent) => {
      if (!isFiles(e)) return
      e.preventDefault()
      dragDepthRef.current = 0
      setDragging(false)
      if (!canDrop()) return
      if (e.dataTransfer) {
        const generation = ++dropped.current
        setCreating(true)
        void extractFilesFromDataTransfer(e.dataTransfer)
          .then(async (res) => {
            if (generation !== dropped.current) return
            if (res.skipped) showToast(t('studio.skippedFiles', { count: res.skipped }), { tone: 'danger' })
            if (res.files.length > 0) await handleSendFiles(res.files)
            else if (!res.skipped) showToast(t('studio.noUploadableFiles'))
          })
          .catch(() => showToast(t('studio.folderReadFailed'), { tone: 'danger' }))
          .finally(() => {
            if (generation === dropped.current) setCreating(false)
          })
      }
    }
    const onPaste = (e: ClipboardEvent) => {
      if (!canDrop()) return
      const target = e.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return
      const files = Array.from(e.clipboardData?.files || [])
      if (files.length > 0) {
        e.preventDefault()
        void handleSendFiles(fileItems(files))
      }
    }
    window.addEventListener('dragover', onDragOver)
    window.addEventListener('dragenter', onDragEnter)
    window.addEventListener('dragleave', onDragLeave)
    window.addEventListener('drop', onDrop)
    window.addEventListener('paste', onPaste)
    return () => {
      window.removeEventListener('dragover', onDragOver)
      window.removeEventListener('dragenter', onDragEnter)
      window.removeEventListener('dragleave', onDragLeave)
      window.removeEventListener('drop', onDrop)
      window.removeEventListener('paste', onPaste)
    }
  }, [mode, caps.can_send, creating, handleSendFiles, showToast, t])

  const activeUploadEntries = useMemo(() => {
    const out: Array<{ spaceId: string; task: (typeof tasksBySpace)[string][number] }> = []
    for (const [sid, list] of Object.entries(tasksBySpace)) {
      for (const task of list) {
        if (task.state !== 'ready' && task.state !== 'cancelled') {
          out.push({ spaceId: sid, task })
        }
      }
    }
    return out
  }, [tasksBySpace])

  const metaSummary = [
    mode === 'receive'
      ? curDraft.policy === 'one_time'
        ? t('studio.policyOneTime')
        : curDraft.policy === 'permanent'
          ? t('studio.policyPermanent')
          : t('studio.policyMulti')
      : mode === 'relay' && curDraft.bidirectional
        ? t('studio.bidirRoom')
        : '',
    mode === 'receive' && curDraft.policy === 'permanent'
      ? t('expiry.validForever')
      : expiryLabel(curDraft.expirySec, t),
    curDraft.passcode.trim() ? t('studio.hasPasscode') : t('studio.noPasscode'),
    mode === 'send' && curDraft.maxDownloads ? t('studio.maxDownloadsMeta', { count: curDraft.maxDownloads }) : '',
  ]
    .filter(Boolean)
    .join(' · ')

  const recent = recentSpaces.slice(0, 5)
  const running = activeUploadEntries.find((e) => e.task.state === 'uploading') || activeUploadEntries[0]
  const activeLink = running?.spaceId || activeSendSpace?.id
  const showFolder = hasFolderPicker()
  const cancelOptions = () => {
    if (backup) updateDraft(backup)
    setBackup(null)
    setNewInbox(false)
    setOptionsOpen(false)
  }

  return (
    <>
      <input
        ref={fileInputRef}
        type="file"
        multiple
        hidden
        onChange={(e) => {
          const files = Array.from(e.target.files || [])
          e.target.value = ''
          if (files.length > 0) void handleSendFiles(fileItems(files))
        }}
      />
      <input
        ref={dirInputRef}
        type="file"
        hidden
        {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
        onChange={(e) => {
          const files = Array.from(e.target.files || [])
          e.target.value = ''
          if (files.length > 0) void handleSendFiles(fileItems(files))
        }}
      />

      <TransferStage
        mode={mode}
        dark={dark}
        dragging={dragging}
        overallUploadProgress={mode === 'send' ? (delivered ? 1 : overallUploadProgress) : undefined}
        activePercent={running?.task.percentage}
        activeName={
          mode === 'send'
            ? delivered
              ? (pending?.count ?? 0) > 1
                ? t('studio.filesBadge', { count: pending?.count ?? 0 })
                : pending?.filename
              : running?.task.name
            : undefined
        }
        activeState={mode === 'send' ? (delivered ? 'ready' : running?.task.state) : undefined}
        allowedModes={allowedModes}
        onModeChange={onModeChange}
      >
        <div className="copy">
          {allowedModes.length === 0 ? (
            <div className="in">
              <h1>{t('studio.noCapTitle')}</h1>
              <p className="lead">{t('studio.noCapLead')}</p>
            </div>
          ) : (
            <>
              <div className="in" key={mode}>
                <h1 className={curDraft.title.trim() ? 'ellipsis' : ''}>
                  {dragging && mode === 'send'
                    ? t('studio.dropReleaseTitle')
                    : curDraft.title.trim() || modeMeta[mode].title}
                </h1>
                <p className="lead">
                  {mode === 'send' ? (
                    <>
                      <span className="desk">
                        {t('studio.sendLeadDeskBefore')}
                        <kbd>{isApple() ? '⌘ V' : 'Ctrl V'}</kbd>
                        {t('studio.sendLeadDeskAfter')}
                      </span>
                      <span className="mobile">{t('studio.sendLeadMobile')}</span>
                    </>
                  ) : mode === 'receive' ? (
                    t('studio.receiveLead')
                  ) : curDraft.bidirectional ? (
                    t('studio.relayBidirLead')
                  ) : (
                    t('studio.relaySplitLead')
                  )}
                </p>
              </div>

              <div className="acts">
                <button
                  type="button"
                  className="primary"
                  disabled={creating}
                  onClick={() => void handleCreateSpace()}
                >
                  {mode === 'send' ? <Plus /> : <Link2 />}
                  {creating
                    ? t('studio.preparing')
                    : mode === 'relay' && curDraft.bidirectional
                      ? t('studio.createSharedRoom')
                      : mode === 'receive' && curDraft.policy === 'permanent'
                        ? t('studio.createFixedInbox')
                        : modeMeta[mode].primary}
                </button>
                {mode === 'send' && showFolder && (
                  <button
                    type="button"
                    className="alt"
                    disabled={creating}
                    onClick={() => dirInputRef.current?.click()}
                  >
                    <Folder /> {t('studio.pickFolder')}
                  </button>
                )}
              </div>

              <button
                type="button"
                className="meta"
                onClick={() => {
                  setNewInbox(false)
                  setBackup(curDraft)
                  setOptionsOpen(true)
                }}
              >
                <SlidersHorizontal />
                <span>{metaSummary}</span>
                <ChevronDown />
              </button>
            </>
          )}
        </div>
      </TransferStage>

      {activeUploadEntries.length > 0 && (
        <section className="live-strip" aria-live="polite">
          <div className="live-strip-head">
            <strong>
              {t('studio.queueHeading', { count: activeUploadEntries.length })}
              {overallUploadProgress !== undefined ? ` · ${Math.round(overallUploadProgress * 100)}%` : ''}
            </strong>
            {activeLink && (
              <button type="button" className="muted" onClick={() => openDetail(activeLink)}>
                {t('studio.viewShareLink')} <ArrowRight />
              </button>
            )}
          </div>
          {overallUploadProgress !== undefined && (
            <div className="live-strip-bar">
              <i style={{ width: `${Math.round(overallUploadProgress * 100)}%` }} />
            </div>
          )}
          {activeUploadEntries.map(({ spaceId, task }) => (
            <div className="live-task-row" key={task.localId}>
              <button
                type="button"
                className="queue-item"
                title={task.name}
                onClick={() => openDetail(spaceId)}
              >
                <span className="ellipsis">
                  {task.name} ·{' '}
                  {task.state === 'queued'
                    ? t('task.queued')
                    : task.state === 'verifying'
                      ? t('studio.verifyingLabel')
                      : task.state === 'error'
                        ? task.errorCode
                          ? t(task.errorCode as MessageKey as never)
                          : task.errorMessage || t('task.error')
                        : task.state === 'paused' ||
                            task.state === 'paused_offline' ||
                            task.state === 'paused_background'
                          ? `${getTaskLabel(task.state, locale)} · ${formatBytes(task.uploadedBytes)} / ${formatBytes(task.size)}`
                          : `${Math.min(99, Math.floor(task.percentage))}% · ${formatBytes(task.uploadedBytes)} / ${formatBytes(task.size)} · ${formatSpeed(task.speedBps)}${task.etaSeconds ? ` · ${t('studio.etaLeft', { eta: formatETA(task.etaSeconds, locale) })}` : ''}`}
                </span>
              </button>
              <span className="line" style={{ gap: 4 }}>
                {task.state === 'uploading' ? (
                  <button
                    type="button"
                    className="icon"
                    aria-label={t('common.pause')}
                    onClick={() => pauseTask(spaceId, task.localId)}
                  >
                    <Pause />
                  </button>
                ) : task.state === 'paused' ||
                  task.state === 'paused_offline' ||
                  task.state === 'paused_background' ||
                  task.state === 'error' ? (
                  <button
                    type="button"
                    className="icon"
                    aria-label={t('common.resume')}
                    onClick={() => resumeTask(spaceId, task.localId)}
                  >
                    <Play />
                  </button>
                ) : null}
                <button
                  type="button"
                  className="icon"
                  aria-label={t('common.cancel')}
                  disabled={task.state === 'verifying'}
                  onClick={() => cancelTask(spaceId, task.localId)}
                >
                  <X />
                </button>
              </span>
            </div>
          ))}
        </section>
      )}

      {mode === 'receive' && caps.can_receive && (caps.can_permanent_receive || fixed.length > 0) && (
        <section className="inboxes">
          <div className="between section">
            <h2>
              <Pin size={16} /> {t('studio.fixedInboxesTitle')}
            </h2>
            {caps.can_permanent_receive && (
              <button
                className="muted"
                disabled={creating}
                onClick={() => {
                  setNewInbox(true)
                  setBackup(curDraft)
                  updateDraft({ policy: 'permanent' })
                  setOptionsOpen(true)
                }}
              >
                <Plus size={16} />
                {t('studio.newInboxBtn')}
              </button>
            )}
          </div>
          {fixedError ? (
            <div role="alert" className="sync-banner">
              {t('studio.fixedInboxesError')}{' '}
              <button onClick={() => void refreshAdminState()}>{t('common.retry')}</button>
            </div>
          ) : fixedLoading && !syncError ? (
            <div className="sf-skeleton" />
          ) : fixed.length === 0 ? (
            <p>{t('studio.fixedInboxesEmpty')}</p>
          ) : (
            fixed.slice(0, moreInboxes ? fixed.length : 2).map((box) => (
              <div className="inbox-entry" key={box.id}>
                <button type="button" onClick={() => openDetail(box.id)}>
                  <Inbox />
                  <b className="ellipsis">{box.title}</b>
                </button>
                <span>
                  {statusOf(box, Date.now(), locale).text} · {t('studio.readyCount', { count: fileCounts(box).ready })}
                </span>
                <QuickLinkButton space={box} onManage={() => openDetail(box.id)} />
              </div>
            ))
          )}
          {fixed.length > 2 && (
            <button type="button" className="muted" onClick={() => setMoreInboxes(!moreInboxes)}>
              {moreInboxes ? t('studio.collapse') : t('studio.expandInboxes', { count: fixed.length })}
            </button>
          )}
        </section>
      )}

      <section className="recents">
        <div className="between section">
          <h2>{t('studio.recentTransfers')}</h2>
          <button type="button" className="muted" onClick={onOpenLibrary}>
            {t('studio.viewAll')} <ArrowRight />
          </button>
        </div>

        <div className="rows">
          {!loaded && !syncError ? (
            <div className="sf-skeleton" aria-label={t('studio.loadingRecentsAria')} />
          ) : recent.length === 0 ? (
            <div className="empty studio-empty">
              <Archive size={26} />
              <b>{syncError ? t('studio.cannotLoadRecents') : t('studio.noRecentsTitle')}</b>
              <span>{syncError ? t('studio.recentsOfflineHint') : t('studio.noRecentsHint')}</span>
            </div>
          ) : (
            recent.map((s) => {
              const uploads = tasksBySpace[s.id]?.filter(
                (task) => task.state !== 'ready' && task.state !== 'cancelled',
              )
              const st =
                uploads?.length && s.status === 'active'
                  ? { text: getTaskLabel(uploads[0].state, locale), cls: uploads[0].state === 'error' ? 'bad' : 'wait' }
                  : statusOf(s, Date.now(), locale)
              const ModeIcon =
                s.mode === 'send' ? ArrowUpRight : s.mode === 'receive' ? ArrowDownLeft : Repeat2
              const counts = fileCounts(s)
              return (
                <div className="row" key={s.id}>
                  <button type="button" className="cell" onClick={() => openDetail(s.id)}>
                    <FileThumb kind={inferThumbKindForSpace(s)} />
                    <span>
                      <b>{s.title || modeMeta[s.mode].title}</b>
                      <small>
                        <span className="mobile">{modeMeta[s.mode].short} · </span>
                        {counts.pending
                          ? t('studio.readyAndPending', { ready: counts.ready, pending: counts.pending })
                          : t('studio.filesAndSize', { count: counts.ready, size: formatBytes(s.used_bytes) })}
                      </small>
                    </span>
                  </button>
                  <span className="tag">
                    <ModeIcon />
                    {modeMeta[s.mode].short}
                  </span>
                  <time
                    className="muted"
                    title={
                      t('studio.createdAtTitle', { created: formatDateTime(s.created_at, locale) }) +
                      (s.expires_at ? t('studio.expiresAtSuffix', { expires: formatDateTime(s.expires_at, locale) }) : '')
                    }
                  >
                    {s.status === 'active'
                      ? formatExpiry(s.expires_at, locale)
                      : formatRelativeTime(s.created_at, locale)}
                  </time>
                  <span className={`status ${st.cls}`}>{st.text}</span>
                  <div className="end">
                    <QuickLinkButton space={s} onManage={() => openDetail(s.id)} />
                    <button
                      type="button"
                      className="icon"
                      aria-label={t('studio.manageAria', { title: s.title || modeMeta[s.mode].title })}
                      onClick={() => openDetail(s.id)}
                    >
                      <Ellipsis />
                    </button>
                  </div>
                </div>
              )
            })
          )}
        </div>
      </section>

      <DialogSheet
        open={optionsOpen}
        title={
          newInbox && mode === 'receive'
            ? t('studio.newInboxDialogTitle')
            : t('studio.optionsDialogTitle', { mode: modeMeta[mode].short })
        }
        onClose={cancelOptions}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault()
            if (newInbox && mode === 'receive') {
              setNewInbox(false)
              void handleCreateSpace()
            }
            setOptionsOpen(false)
            setBackup(null)
          }}
        >
          <div className="quick-preset">
            <button type="button" onClick={() => preset('load')}>
              <Pin size={15} />
              {t('studio.presetApply')}
            </button>
            <button
              type="button"
              onClick={(e) => {
                if (e.currentTarget.form?.reportValidity()) preset('save')
              }}
            >
              {t('studio.presetSave')}
            </button>
            <button type="button" onClick={() => preset('clear')}>
              {t('common.clear')}
            </button>
          </div>
          {presetNote && <small role="status">{presetNote}</small>}
          <label className="sf-label">
            {t('studio.fieldTitle')}
            <input
              type="text"
              maxLength={80}
              placeholder={
                mode === 'send'
                  ? t('studio.placeholderSendTitle')
                  : mode === 'receive'
                    ? t('studio.placeholderReceiveTitle')
                    : t('studio.placeholderRelayTitle')
              }
              value={curDraft.title}
              onChange={(e) => updateDraft({ title: e.target.value })}
            />
          </label>

          {mode === 'receive' && (
            <>
              <label className="sf-label">
                {t('studio.fieldPolicy')}
                <select
                  value={curDraft.policy}
                  onChange={(e) => updateDraft({ policy: e.target.value as ReceivePolicy })}
                >
                  <option value="multi">{t('studio.policyMulti')}</option>
                  <option value="one_time">{t('studio.policyOneTime')}</option>
                  {caps.can_permanent_receive && <option value="permanent">{t('studio.policyPermanentOpt')}</option>}
                </select>
              </label>
              <small>{t('studio.policyHint')}</small>
            </>
          )}

          {mode === 'relay' && (
            <label className="check" style={{ marginTop: 12 }}>
              <input
                type="checkbox"
                checked={curDraft.bidirectional}
                onChange={(e) => updateDraft({ bidirectional: e.target.checked })}
              />
              {t('studio.bidirCheckbox')}
            </label>
          )}

          {!(mode === 'receive' && curDraft.policy === 'permanent') && (
            <label className="sf-label">
              {t('studio.fieldExpiry')}
              <select
                value={curDraft.expirySec}
                onChange={(e) => updateDraft({ expirySec: Number(e.target.value) })}
              >
                {availableExpiryOpts.map((o) => (
                  <option key={o.seconds} value={o.seconds}>
                    {o.label}
                  </option>
                ))}
              </select>
            </label>
          )}

          <label className="sf-label">
            {t('studio.fieldPasscode')}
            <span className="with-generate">
              <input
                type="text"
                maxLength={32}
                autoComplete="off"
                placeholder={t('studio.placeholderPasscode')}
                value={curDraft.passcode}
                onChange={(e) => updateDraft({ passcode: e.target.value })}
              />
              <button
                type="button"
                className="muted"
                onClick={() => updateDraft({ passcode: randomPasscode(6) })}
              >
                <WandSparkles />
                {t('studio.generatePasscode')}
              </button>
            </span>
          </label>

          {mode === 'send' ? (
            <label className="sf-label">
              {t('studio.fieldMaxDownloads')}
              <input
                type="number"
                min={1}
                step={1}
                placeholder={t('studio.placeholderMaxDownloads')}
                value={curDraft.maxDownloads}
                onChange={(e) => updateDraft({ maxDownloads: e.target.value })}
              />
            </label>
          ) : (
            <label className="sf-label">
              {t('studio.fieldLimitGB')}
              <input
                type="number"
                min={0.01}
                step={0.01}
                placeholder={t('studio.placeholderLimitGB')}
                value={curDraft.limitGB}
                onChange={(e) => updateDraft({ limitGB: e.target.value })}
              />
            </label>
          )}

          <label className="sf-label">
            {t('studio.fieldNote')}
            <input
              type="text"
              maxLength={200}
              placeholder={t('studio.placeholderNote')}
              value={curDraft.note}
              onChange={(e) => updateDraft({ note: e.target.value })}
            />
          </label>

          <div className="acts">
            <button type="button" className="alt" onClick={cancelOptions}>
              {t('common.cancel')}
            </button>
            <button type="submit" className="primary">
              {newInbox && mode === 'receive'
                ? curDraft.policy === 'permanent'
                  ? t('studio.createFixedInboxBtn')
                  : t('mode.receive.primary')
                : t('common.done')}
            </button>
          </div>
        </form>
      </DialogSheet>

      <SpaceDetailModal
        spaceId={detailModal?.id || null}
        freshTitle={detailModal?.freshTitle}
        initialSpace={detailModal?.initial}
        newPasscode={detailModal?.passcode}
        maxExpirySec={maxExpirySec}
        canSend={caps.can_send}
        onClose={() => setDetailModal(null)}
        onOpenFilesPage={(sid) => onOpenSpaceDetail(sid)}
      />
    </>
  )
}
