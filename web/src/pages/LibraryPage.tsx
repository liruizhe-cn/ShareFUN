import { useCallback, useEffect, useRef, useState } from 'react'
import {
  AlertCircle,
  ArchiveRestore,
  Eye,
  FolderOpen,
  Pause,
  Play,
  RefreshCw,
  SearchX,
  X,
  ArrowDownLeft,
  ArrowLeft,
  ArrowUpRight,
  Download,
  Ellipsis,
  Forward,
  Link2,
  Package,
  Plus,
  Repeat2,
  Search,
  Trash2,
} from 'lucide-react'
import { IS_DEMO_MODE, triggerDemoBlobDownload } from '../lib/demoBackend'
import { fileItems, statusOf, fileCounts, getTaskLabel } from '../lib/transferView'
import type { AuthMe, SpaceDTO, FileDTO } from '../types'
import { api, ApiError } from '../lib/api'
import { ZIP_LIMIT } from '../lib/guestDownload'
import { formatBytes, formatExpiry, formatRelativeTime } from '../lib/format'
import { useI18n, type MessageKey } from '../lib/i18n'
import { translateError } from '../lib/i18n/errors'
import { useTransferStore } from '../lib/transferStore'
import { FileThumb, inferThumbKindForSpace, inferThumbKindFromName } from '../components/FileThumb'
import { SpaceDetailModal } from '../components/SpaceDetailModal'
import { QuickLinkButton } from '../components/CopyLinkButton'
import { DialogSheet } from '../components/DialogSheet'
import { FilePreview, canPreview } from '../components/FilePreview'
import { computeTransferPercentage } from '../lib/progress'
import './files.css'

function FetchError({ error, onRetry }: { error: string; onRetry: () => void }) {
  const { t } = useI18n()
  return (
    <div className="files-failed" role="alert">
      <AlertCircle size={18} />
      <span>{error}</span>
      <button className="muted" onClick={onRetry}>
        <RefreshCw />
        {t('common.retry')}
      </button>
    </div>
  )
}

function LoadingFiles() {
  const { t } = useI18n()
  return (
    <div className="files-pending" role="status">
      <span className="sr-only">{t('library.loadingSr')}</span>
      {[0, 1, 2].map((n) => (
        <div key={n} aria-hidden="true">
          <i />
          <i />
          <i />
        </div>
      ))}
    </div>
  )
}

function EmptyFiles({
  title,
  body,
  action,
  onAction,
  search = false,
}: {
  title: string
  body: string
  action?: string
  onAction?: () => void
  search?: boolean
}) {
  return (
    <div className="files-empty" role="status">
      {search ? <SearchX size={34} strokeWidth={1.3} /> : <FolderOpen size={38} strokeWidth={1.3} />}
      <strong>{title}</strong>
      <small>{body}</small>
      {action && onAction && (
        <button type="button" className="muted" onClick={onAction}>
          {action}
        </button>
      )}
    </div>
  )
}

type FilterKey = 'all' | 'send' | 'receive' | 'relay' | 'expiring' | 'trash'

export function LibraryPage({
  auth,
  initialView,
  spaceId,
  onNavigateNew,
  onOpenSpace,
  onBackToList,
  onViewChange,
}: {
  auth: AuthMe
  initialView: 'all' | 'trash'
  spaceId?: string
  onNavigateNew: () => void
  onOpenSpace: (id: string) => void
  onBackToList: () => void
  onViewChange: (view: 'all' | 'trash') => void
}) {
  const { locale, t } = useI18n()
  const modeLabels = {
    send: t('mode.send.short'),
    receive: t('mode.receive.short'),
    relay: t('mode.relay.short'),
  }
  const {
    userUsage,
    quotaBytes,
    refreshAdminState,
    showToast,
    enqueueFilesToSpace,
    revision,
    tasksBySpace,
    resumeTask,
    cancelTask,
    pauseTask,
  } = useTransferStore()
  const [filter, setFilter] = useState<FilterKey>(initialView === 'trash' ? 'trash' : 'all')
  const [q, setQ] = useState('')
  const [spaces, setSpaces] = useState<SpaceDTO[]>([])
  const [nextCursor, setNextCursor] = useState('')
  const [failedList, setFailedList] = useState('')
  const [failedDetail, setFailedDetail] = useState('')
  const [previewId, setPreviewId] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [modalSpaceId, setModalSpaceId] = useState<string | null>(null)
  const [confirmEmptyTrash, setConfirmEmptyTrash] = useState(false)
  const [busy, setBusy] = useState(false)

  const [trashFiles, setTrashFiles] = useState<FileDTO[]>([])
  const [fileCursor, setFileCursor] = useState('')
  const [loadingMore, setLoadingMore] = useState(false)
  const listRequest = useRef(0)
  const detailRequest = useRef(0)
  const appendInput = useRef<HTMLInputElement>(null)
  const [fileQuery, setFileQuery] = useState('')

  const [detail, setDetail] = useState<SpaceDTO | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set())
  const tRef = useRef(t)
  tRef.current = t

  useEffect(() => {
    setFilter((current) => (initialView === 'trash' ? 'trash' : current === 'trash' ? 'all' : current))
  }, [initialView])

  const loadList = useCallback(
    async (cursor = '', append = false, quiet = false) => {
      const id = ++listRequest.current
      if (!quiet) {
        setFailedList('')
        if (!append) setLoading(true)
        else setLoadingMore(true)
      }
      try {
        const [res, files] = await Promise.all([
          api.adminListSpaces({
            mode: filter === 'send' || filter === 'receive' || filter === 'relay' ? filter : 'all',
            expiring: filter === 'expiring',
            trashed: filter === 'trash',
            q: q.trim() || undefined,
            limit: 50,
            cursor: cursor || undefined,
          }),
          filter === 'trash' && !append
            ? api.adminListFiles({ trashed: true, standalone: true, q: q.trim(), limit: 50 })
            : null,
        ])
        if (id !== listRequest.current) return
        setFailedList('')
        if (!append) {
          setTrashFiles(files?.files || [])
          setFileCursor(files?.has_more ? files.next_cursor : '')
        }
        setSpaces((prev) => (append ? [...prev, ...(res.spaces || [])] : res.spaces || []))
        setNextCursor(res.next_cursor || '')
        setHasMore(Boolean(res.has_more))
      } catch (e) {
        if (id !== listRequest.current) return
        if (!append && !quiet) {
          setSpaces([])
          setTrashFiles([])
          setFileCursor('')
          setHasMore(false)
        }
        if (append) showToast(tRef.current('library.loadMoreFailed'), { tone: 'danger' })
        else
          setFailedList(
            translateError(
              e,
              tRef.current,
              quiet ? 'library.refreshListFailed' : 'library.loadListFailed',
            ),
          )
      } finally {
        if (id === listRequest.current) {
          setLoading(false)
          setLoadingMore(false)
        }
      }
    },
    [filter, q, showToast],
  )

  useEffect(() => {
    if (spaceId) return
    setLoading(true)
    const timer = setTimeout(() => void loadList(), q ? 160 : 0)
    return () => {
      clearTimeout(timer)
      listRequest.current++
    }
  }, [spaceId, loadList, q])

  const loadMoreTrash = async () => {
    const id = ++listRequest.current
    setLoadingMore(true)
    try {
      const res = await api.adminListFiles({
        trashed: true,
        standalone: true,
        q: q.trim(),
        cursor: fileCursor,
        limit: 50,
      })
      if (id !== listRequest.current) return
      setTrashFiles((prev) => [...prev, ...(res.files || [])])
      setFileCursor(res.has_more ? res.next_cursor : '')
    } catch {
      showToast(t('library.loadFilesFailed'), { tone: 'danger' })
    } finally {
      if (id === listRequest.current) setLoadingMore(false)
    }
  }

  const restore = async (sid: string, fid?: string) => {
    try {
      if (fid) await api.adminRestoreFile(sid, fid)
      else await api.adminRestoreSpace(sid)
      void refreshAdminState()
      if (spaceId === sid) void loadDetail()
      else if (!spaceId) void loadList()
      showToast(fid ? t('library.fileRestoredToast') : t('library.spaceRestoredToast'))
    } catch (e) {
      showToast(translateError(e, t, 'detail.restoreFailed'), { tone: 'danger' })
    }
  }

  const loadDetail = useCallback(
    async (quiet = false) => {
      const id = ++detailRequest.current
      if (!spaceId) {
        setDetail(null)
        return
      }
      if (!quiet) {
        setDetailLoading(true)
        setFailedDetail('')
      }
      try {
        const sp = await api.adminGetSpace(spaceId)
        if (id !== detailRequest.current) return
        setFailedDetail('')
        setDetail(sp)
        setSelectedIds(
          (prev) =>
            new Set(
              [...prev].filter((fid) =>
                sp.files?.some((f) => f.file_id === fid && f.state === 'ready' && !f.trashed_at),
              ),
            ),
        )
      } catch (e) {
        if (id !== detailRequest.current) return
        if (!quiet || (e instanceof ApiError && [401, 403, 404, 410].includes(e.status))) setDetail(null)
        setFailedDetail(
          translateError(
            e,
            tRef.current,
            quiet ? 'library.refreshDetailFailed' : 'library.loadDetailFailed',
          ),
        )
      } finally {
        if (id === detailRequest.current) setDetailLoading(false)
      }
    },
    [spaceId],
  )

  useEffect(() => {
    setPreviewId('')
    setFileQuery('')
    setSelectedIds(new Set())
    setDetail(null)
    if (spaceId) void loadDetail()
    return () => {
      detailRequest.current++
    }
  }, [spaceId, loadDetail])

  useEffect(() => {
    if (!revision) return
    if (spaceId) {
      if (detail?.id === spaceId && !detailLoading) void loadDetail(true)
    } else if (!loading && !loadingMore && spaces.length <= 50 && trashFiles.length <= 50 && !failedList) {
      void loadList('', false, true)
    }
  }, [revision])

  const [forwarding, setForwarding] = useState(false)

  const doEmptyTrash = async () => {
    setBusy(true)
    try {
      const res = await api.adminEmptyTrash()
      setConfirmEmptyTrash(false)
      void refreshAdminState()
      void loadList('', false)
      showToast(t('library.emptyTrashToast', { count: res.purged_files }))
    } catch (e) {
      showToast(translateError(e, t, 'library.emptyTrashFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const downloadFiles = async (ids: string[]) => {
    if (!detail || !ids.length) return
    if (IS_DEMO_MODE) {
      if (ids.length === 1) {
        triggerDemoBlobDownload(ids[0])
      } else {
        ids.slice(0, 5).forEach((id) => triggerDemoBlobDownload(id))
      }
      return
    }
    if (ids.length === 1) {
      window.location.assign(`/api/v1/admin/files/${encodeURIComponent(ids[0])}/download`)
      return
    }
    if (ids.length > ZIP_LIMIT && !selectedIds.size && !fileQuery.trim()) {
      window.location.assign(`/api/v1/admin/spaces/${encodeURIComponent(detail.id)}/zip`)
      return
    }
    if (ids.length > ZIP_LIMIT) {
      showToast(t('library.zipLimitToast'))
      return
    }
    try {
      const res = await api.adminCreateZipManifest(detail.id, ids)
      if (res.count !== ids.length) throw Error(t('library.manifestChanged'))
      window.location.href = `/api/v1/admin/spaces/${encodeURIComponent(detail.id)}/zip?manifest=${encodeURIComponent(res.manifest_id)}`
    } catch (e) {
      showToast(translateError(e, t, 'library.zipManifestFailed'), { tone: 'danger' })
    }
  }

  const doDeleteSingleFile = async (fid: string, permanent = false) => {
    if (!detail) return
    try {
      await api.adminDeleteFile(detail.id, fid, permanent)
      void loadDetail()
      void refreshAdminState()
      if (permanent) showToast(t('library.filePurgedToast'))
      else
        showToast(t('library.fileTrashedToast'), {
          actionLabel: t('common.undo'),
          onAction: () => void restore(detail.id, fid),
        })
    } catch (e) {
      showToast(translateError(e, t, 'detail.deleteFailed'), { tone: 'danger' })
    }
  }

  const doForwardDetail = async () => {
    if (!detail || forwarding) return
    setForwarding(true)
    try {
      const created = await api.adminForwardSpace(detail.id)
      void refreshAdminState()
      setModalSpaceId(created.id)
      showToast(t('library.forwardedToast'))
    } catch (e) {
      showToast(translateError(e, t, 'library.forwardFailed'), { tone: 'danger' })
    } finally {
      setForwarding(false)
    }
  }

  const canSend = auth.capabilities?.can_send ?? true

  if (spaceId) {
    const allFiles = (detail?.files || []).filter((f) => f.state === 'ready' && !f.trashed_at)
    const readyFiles = allFiles.filter((f) =>
      [f.name, f.rel_path, f.uploader_name, f.uploader_note]
        .join(' ')
        .toLowerCase()
        .includes(fileQuery.trim().toLowerCase()),
    )
    const preview = allFiles.find((f) => f.file_id === previewId)
    const tasks = (tasksBySpace[spaceId] || []).filter((task) => task.state !== 'ready' && task.state !== 'cancelled')
    const pending = (detail?.files || []).filter(
      (f) => !f.trashed_at && (f.state === 'uploading' || f.state === 'verifying'),
    )
    const status = detail ? statusOf(detail, Date.now(), locale) : null
    const downloadIds = selectedIds.size ? [...selectedIds] : readyFiles.map((f) => f.file_id)
    const single = downloadIds.length === 1
    const canAppend =
      canSend &&
      detail?.mode === 'send' &&
      detail.status === 'active' &&
      !detail.trashed_at &&
      (!detail.expires_at || detail.expires_at * 1000 > Date.now()) &&
      detail.links?.some((l) => !l.revoked)
    const allChecked = readyFiles.length > 0 && readyFiles.every((f) => selectedIds.has(f.file_id))

    return (
      <section className="page in detail-view files-view">
        <button type="button" className="muted" onClick={onBackToList} style={{ marginBottom: 12 }}>
          <ArrowLeft /> {t('library.backToFiles')}
        </button>

        {failedDetail && <FetchError error={failedDetail} onRetry={() => void loadDetail()} />}
        {detailLoading || (!failedDetail && detail?.id !== spaceId) ? (
          <LoadingFiles />
        ) : !detail || detail.id !== spaceId ? null : (
          <>
            <div className="between files-overview">
              <div>
                {status && (
                  <div className="files-eyebrow">
                    <span>{modeLabels[detail.mode]}</span>
                    <span className={'status ' + status.cls}>{status.text}</span>
                  </div>
                )}
                <h1>{detail.title || modeLabels[detail.mode]}</h1>
                <p className="note" style={{ marginTop: 6 }}>
                  {t('library.readySummary', { count: allFiles.length, size: formatBytes(detail.used_bytes) })}
                  {!!pending.length && t('library.pendingSummary', { count: pending.length })}
                  {detail.status !== 'revoked' && <> · {formatExpiry(detail.expires_at, locale)}</>}
                </p>
              </div>
              <div className="acts" style={{ flexWrap: 'wrap' }}>
                <button type="button" className="alt" onClick={() => setModalSpaceId(detail.id)}>
                  <Link2 /> {t('copy.manageLinks')}
                </button>
                {canAppend && (
                  <>
                    <input
                      type="file"
                      hidden
                      multiple
                      ref={appendInput}
                      onChange={(e) => {
                        const files = Array.from(e.target.files || [])
                        e.target.value = ''
                        if (files.length > 0) {
                          enqueueFilesToSpace(detail.id, fileItems(files))
                          showToast(t('library.appendQueuedToast'))
                        }
                      }}
                    />
                    <button className="alt" onClick={() => appendInput.current?.click()}>
                      <Plus />
                      {t('library.appendFiles')}
                    </button>
                  </>
                )}
                {allFiles.length > 0 && canSend && detail.mode !== 'send' && (
                  <button
                    type="button"
                    className="alt"
                    disabled={forwarding}
                    onClick={() => void doForwardDetail()}
                  >
                    <Forward /> {forwarding ? t('library.forwarding') : t('library.forwardAll')}
                  </button>
                )}
                {downloadIds.length > 0 && (
                  <button type="button" className="primary" onClick={() => void downloadFiles(downloadIds)}>
                    {single ? <Download /> : <Package />}
                    {single
                      ? selectedIds.size
                        ? t('library.downloadSelectedFile')
                        : t('library.downloadFile')
                      : selectedIds.size || fileQuery.trim()
                        ? t('library.downloadSelectedZip', { count: downloadIds.length })
                        : t('library.downloadAllZip')}
                  </button>
                )}
              </div>
            </div>

            {(tasks.length > 0 || pending.length > 0) && (
              <section className="file-processing" aria-label={t('library.progressAria')}>
                <div className="section between">
                  <h2>{tasks.length ? t('library.localUploads') : t('library.processing')}</h2>
                  <button className="muted" onClick={() => void loadDetail(true)}>
                    <RefreshCw />
                    {t('common.refresh')}
                  </button>
                </div>
                {tasks.length
                  ? tasks.map((task) => (
                      <div className="file-process" key={task.localId}>
                        <div>
                          <b className="ellipsis" title={task.name}>
                            {task.name}
                          </b>
                          <small className={task.state === 'error' ? 'neg' : ''}>
                            {task.state === 'error'
                              ? task.errorCode
                                ? t(task.errorCode as MessageKey as never)
                                : task.errorMessage || getTaskLabel(task.state, locale)
                              : getTaskLabel(task.state, locale)}{' '}
                            · {formatBytes(task.uploadedBytes)} / {formatBytes(task.size)}
                          </small>
                          <progress
                            max={100}
                            value={task.percentage}
                            aria-label={t('library.fileProgressAria', { name: task.name })}
                          />
                        </div>
                        {task.state !== 'verifying' && (
                          <div className="line">
                            {task.state === 'uploading' || task.state === 'queued' ? (
                              <button
                                className="icon"
                                aria-label={t('library.pauseFileAria', { name: task.name })}
                                onClick={() => pauseTask(spaceId, task.localId)}
                              >
                                <Pause />
                              </button>
                            ) : (
                              <button
                                className="muted"
                                aria-label={t('library.resumeFileAria', { name: task.name })}
                                onClick={() => resumeTask(spaceId, task.localId)}
                              >
                                {task.state === 'error' ? <RefreshCw /> : <Play />}
                                {task.state === 'error' ? t('common.retry') : t('common.resume')}
                              </button>
                            )}
                            <button
                              className="icon"
                              aria-label={t('library.cancelFileAria', { name: task.name })}
                              onClick={() => cancelTask(spaceId, task.localId)}
                            >
                              <X />
                            </button>
                          </div>
                        )}
                      </div>
                    ))
                  : pending.map((f) => (
                      <div className="file-process" key={f.file_id}>
                        <div>
                          <b className="ellipsis" title={f.name}>
                            {f.name}
                          </b>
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
                        </div>
                        <span className="status wait">
                          {f.state === 'verifying' ? t('status.verifying') : t('library.transferring')}
                        </span>
                      </div>
                    ))}
              </section>
            )}
            {(allFiles.length > 1 || fileQuery) && (
              <div className="search">
                <Search />
                <input
                  type="search"
                  placeholder={t('library.searchInSpacePlaceholder')}
                  aria-label={t('library.searchInSpaceAria')}
                  value={fileQuery}
                  onChange={(e) => {
                    setFileQuery(e.target.value)
                    setSelectedIds(new Set())
                  }}
                />
              </div>
            )}
            <div className="section between">
              <h2>{t('library.fileListTitle')}</h2>
              <div className="line">
                {selectedIds.size > 0 && (
                  <button className="muted" onClick={() => setSelectedIds(new Set())}>
                    {t('library.clearSelection', { count: selectedIds.size })}
                  </button>
                )}
                {readyFiles.length > 0 && (
                  <button
                    className="muted"
                    onClick={() =>
                      setSelectedIds((prev) => {
                        const next = new Set(prev)
                        readyFiles.forEach((f) => (allChecked ? next.delete(f.file_id) : next.add(f.file_id)))
                        return next
                      })
                    }
                  >
                    {t('library.selectAllCount', {
                      action: allChecked ? t('library.deselectAll') : t('library.selectAll'),
                      count: readyFiles.length,
                    })}
                  </button>
                )}
              </div>
            </div>

            <div className="rows">
              {readyFiles.length === 0 ? (
                fileQuery ? (
                  <EmptyFiles
                    search
                    title={t('library.noMatchFileTitle')}
                    body={t('library.noMatchFileBody')}
                    action={t('studio.viewAll')}
                    onAction={() => setFileQuery('')}
                  />
                ) : tasks.length || pending.length ? (
                  <small className="files-ready-tip">{t('library.readyTip')}</small>
                ) : (
                  <EmptyFiles
                    title={t('library.noReadyTitle')}
                    body={
                      detail.mode === 'receive'
                        ? t('library.noReadyReceive')
                        : detail.mode === 'relay'
                          ? t('library.noReadyRelay')
                          : t('library.noReadySend')
                    }
                    action={t('copy.manageLinks')}
                    onAction={() => setModalSpaceId(detail.id)}
                  />
                )
              ) : (
                readyFiles.map((f) => {
                  const checked = selectedIds.has(f.file_id)
                  return (
                    <div className="row file-item-pro" key={f.file_id} data-selected={checked}>
                      <div className="cell">
                        <input
                          type="checkbox"
                          checked={checked}
                          aria-label={t('library.selectFileAria', { name: f.name })}
                          style={{ width: 18, height: 18, accentColor: 'var(--blue)', flexShrink: 0 }}
                          onChange={(e) => {
                            setSelectedIds((prev) => {
                              const next = new Set(prev)
                              if (e.target.checked) next.add(f.file_id)
                              else next.delete(f.file_id)
                              return next
                            })
                          }}
                        />
                        <FileThumb kind={inferThumbKindFromName(f.name, f.mime_type)} />
                        <span title={f.name}>
                          <b>{f.name}</b>
                          <small>
                            {f.rel_path ? `${f.rel_path}/ · ` : ''}
                            {formatBytes(f.size)}
                            {f.uploader_name ? ` · ${f.uploader_name}` : ''}
                            {f.uploader_note ? ` · ${f.uploader_note}` : ''}
                          </small>
                        </span>
                      </div>
                      <span className="tag" title={t('library.accessCountTitle')}>
                        {t('library.accessCount', { count: f.download_count })}
                      </span>
                      <time className="muted">{formatRelativeTime(f.committed_at || f.created_at, locale)}</time>
                      <span className="status">{t('library.fileDone')}</span>
                      <div className="end">
                        {canPreview(f) && (
                          <button
                            className="icon"
                            title={t('common.preview')}
                            aria-label={t('library.previewFileAria', { name: f.name })}
                            onClick={() => setPreviewId(f.file_id)}
                          >
                            <Eye />
                          </button>
                        )}
                        <a
                          href={
                            IS_DEMO_MODE
                              ? '#download'
                              : `/api/v1/admin/files/${encodeURIComponent(f.file_id)}/download`
                          }
                          onClick={
                            IS_DEMO_MODE
                              ? (e) => {
                                  e.preventDefault()
                                  triggerDemoBlobDownload(f.file_id)
                                }
                              : undefined
                          }
                          className="icon"
                          aria-label={t('library.downloadFileAria', { name: f.name })}
                          title={t('common.download')}
                          style={{ display: 'inline-flex', alignItems: 'center', justifyContent: 'center' }}
                        >
                          <Download size={18} />
                        </a>
                        <button
                          type="button"
                          className="icon neg"
                          aria-label={t('library.deleteFileAria', { name: f.name })}
                          title={t('library.moveToTrashTitle')}
                          onClick={() => void doDeleteSingleFile(f.file_id, false)}
                        >
                          <Trash2 />
                        </button>
                      </div>
                    </div>
                  )
                })
              )}
            </div>
          </>
        )}

        {preview && (
          <FilePreview
            key={preview.file_id}
            file={preview}
            onClose={() => setPreviewId('')}
            onDownload={() => void downloadFiles([preview.file_id])}
          />
        )}
        <SpaceDetailModal
          spaceId={modalSpaceId}
          canSend={canSend}
          maxExpirySec={auth.limits?.effective_max_expiry_seconds}
          onClose={() => setModalSpaceId(null)}
          onChanged={() => {
            void loadDetail(true)
          }}
        />
      </section>
    )
  }

  const usedBytes = userUsage?.logical_used_bytes ?? 0
  const quotaPct = quotaBytes > 0 ? Math.min(100, Math.round((usedBytes / quotaBytes) * 100)) : 0
  const hasTrash = spaces.length > 0 || trashFiles.length > 0

  return (
    <section className="page in files-view">
      <div className="between files-heading">
        <h1>{t('library.title')}</h1>
        <div className="line">
          <button
            className="icon"
            title={t('library.refreshListAria')}
            aria-label={t('library.refreshListAria')}
            disabled={loading || loadingMore}
            onClick={() => void loadList()}
          >
            <RefreshCw />
          </button>
          {(!auth.capabilities ||
            auth.capabilities.can_send ||
            auth.capabilities.can_receive ||
            auth.capabilities.can_relay) && (
            <button type="button" className="primary" onClick={onNavigateNew}>
              <Plus /> {t('library.newTransfer')}
            </button>
          )}
        </div>
      </div>

      {userUsage && (
        <div className="files-quota">
          <small>
            {t('library.personalUsed', { used: formatBytes(usedBytes) })}
            {quotaBytes >= 0 ? t('nav.personalQuotaCap', { cap: formatBytes(quotaBytes) }) : t('nav.personalQuotaUnlimited')}
            {userUsage.trashed_bytes > 0 ? t('library.trashedIncluded', { size: formatBytes(userUsage.trashed_bytes) }) : ''}
            {userUsage.over_quota ? t('library.overQuotaWarning') : ''}
          </small>
          {quotaBytes > 0 && (
            <div className={`usage ${userUsage.over_quota ? 'over' : ''}`} style={{ marginTop: 0 }}>
              <i style={{ width: `${quotaPct}%` }} />
            </div>
          )}
        </div>
      )}

      <div className="search">
        <Search size={18} />
        <input
          type="search"
          aria-label={t('library.searchPlaceholder')}
          placeholder={t('library.searchPlaceholder')}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      </div>

      <div className="between" style={{ borderBottom: '1px solid var(--line)' }}>
        <div className="filters" style={{ borderBottom: 0 }}>
          {(
            [
              ['all', t('library.filter.all')],
              ['send', modeLabels.send],
              ['receive', modeLabels.receive],
              ['relay', modeLabels.relay],
              ['expiring', t('library.filter.expiring')],
              ['trash', t('library.filter.trash')],
            ] as const
          ).map(([k, label]) => (
            <button
              key={k}
              type="button"
              className={filter === k ? 'active' : ''}
              aria-pressed={filter === k}
              onClick={() => {
                if ((k === 'trash') !== (filter === 'trash')) onViewChange(k === 'trash' ? 'trash' : 'all')
                setFilter(k)
              }}
            >
              {label}
            </button>
          ))}
        </div>
        {filter === 'trash' && hasTrash && !loading && (
          <button
            type="button"
            className="muted neg"
            style={{ whiteSpace: 'nowrap' }}
            onClick={() => setConfirmEmptyTrash(true)}
          >
            <Trash2 /> {t('library.emptyTrashBtn')}
          </button>
        )}
      </div>

      {failedList && <FetchError error={failedList} onRetry={() => void loadList()} />}
      <div className="rows" aria-busy={loading}>
        {loading ? (
          <LoadingFiles />
        ) : spaces.length === 0 && (filter !== 'trash' || !trashFiles.length) ? (
          failedList ? null : q.trim() ? (
            <EmptyFiles
              search
              title={t('library.noMatchSpaceTitle')}
              body={t('library.noMatchSpaceBody')}
              action={t('library.clearSearch')}
              onAction={() => setQ('')}
            />
          ) : filter === 'trash' ? (
            <EmptyFiles title={t('library.trashEmptyTitle')} body={t('library.trashEmptyBody')} />
          ) : filter === 'expiring' ? (
            <EmptyFiles title={t('library.expiringEmptyTitle')} body={t('library.expiringEmptyBody')} />
          ) : (
            <EmptyFiles
              title={
                filter === 'all'
                  ? t('library.noTransfersTitle')
                  : t('library.noModeTransfersTitle', { mode: modeLabels[filter] })
              }
              body={t('library.noTransfersBody')}
            />
          )
        ) : (
          spaces.map((s) => {
            const st = statusOf(s, Date.now(), locale)
            const counts = fileCounts(s)
            const ModeIcon = s.mode === 'send' ? ArrowUpRight : s.mode === 'receive' ? ArrowDownLeft : Repeat2
            return (
              <div className="row" key={s.id}>
                <button
                  type="button"
                  className="cell"
                  onClick={() => (filter === 'trash' ? setModalSpaceId(s.id) : onOpenSpace(s.id))}
                >
                  <FileThumb kind={inferThumbKindForSpace(s)} />
                  <span title={s.title || modeLabels[s.mode]}>
                    <b>{s.title || modeLabels[s.mode]}</b>
                    <small>
                      <span className="mobile">{modeLabels[s.mode]} · </span>
                      {filter === 'trash'
                        ? t('studio.filesBadge', { count: s.file_count })
                        : counts.pending
                          ? t('studio.readyAndPending', { ready: counts.ready, pending: counts.pending })
                          : t('studio.filesBadge', { count: counts.ready })}{' '}
                      · {formatBytes(s.used_bytes)}
                    </small>
                  </span>
                </button>
                <span className="tag">
                  <ModeIcon />
                  {s.mode === 'relay' && s.bidirectional ? t('mode.bidirectional') : modeLabels[s.mode]}
                </span>
                <time className="muted">{formatRelativeTime(s.created_at, locale)}</time>
                <span className={`status ${st.cls}`}>{st.text}</span>
                <div className="end">
                  {filter === 'trash' ? (
                    <button
                      type="button"
                      className="icon"
                      aria-label={t('common.restore')}
                      title={t('common.restore')}
                      onClick={() => void restore(s.id)}
                    >
                      <ArchiveRestore />
                    </button>
                  ) : (
                    <QuickLinkButton space={s} onManage={() => setModalSpaceId(s.id)} />
                  )}
                  <button
                    type="button"
                    className="icon"
                    aria-label={t('studio.manageAria', { title: s.title || modeLabels[s.mode] })}
                    onClick={() => setModalSpaceId(s.id)}
                  >
                    <Ellipsis />
                  </button>
                </div>
              </div>
            )
          })
        )}
      </div>

      {filter === 'trash' && !loading && trashFiles.length > 0 && (
        <>
          <div className="section between">
            <h2>{t('library.standaloneTrashedTitle')}</h2>
          </div>
          <div className="rows">
            {trashFiles.map((f) => (
              <div className="row trash-file" key={f.file_id}>
                <div className="cell">
                  <FileThumb kind={inferThumbKindFromName(f.name, f.mime_type)} />
                  <span>
                    <b>{f.name}</b>
                    <small>
                      {f.space_title} · {formatBytes(f.size)}
                    </small>
                  </span>
                </div>
                <time className="muted">{formatRelativeTime(f.trashed_at, locale)}</time>
                <button className="muted" onClick={() => void restore(f.space_id, f.file_id)}>
                  <ArchiveRestore />
                  {t('common.restore')}
                </button>
              </div>
            ))}
          </div>
          {fileCursor && (
            <button className="wide" disabled={loadingMore} onClick={() => void loadMoreTrash()}>
              {t('library.loadMoreFiles')}
            </button>
          )}
        </>
      )}
      {hasMore && !loading && (
        <div className="acts" style={{ justifyContent: 'center', marginTop: 22 }}>
          <button
            type="button"
            className="alt"
            disabled={loadingMore}
            onClick={() => void loadList(nextCursor, true)}
          >
            {t('library.loadMore')}
          </button>
        </div>
      )}

      <DialogSheet
        open={confirmEmptyTrash}
        title={t('library.confirmEmptyTrashTitle')}
        onClose={() => setConfirmEmptyTrash(false)}
      >
        <p>
          {t('library.confirmEmptyTrashBody')}
          {userUsage &&
            t('library.confirmEmptyTrashCount', {
              count: userUsage.trashed_file_count,
              size: formatBytes(userUsage.trashed_bytes),
            })}
          {t('library.irreversible')}
        </p>
        <div className="acts">
          <button type="button" className="alt" onClick={() => setConfirmEmptyTrash(false)}>
            {t('common.cancel')}
          </button>
          <button type="button" className="danger" disabled={busy} onClick={() => void doEmptyTrash()}>
            {t('library.confirmEmptyTrashBtn')}
          </button>
        </div>
      </DialogSheet>

      <SpaceDetailModal
        spaceId={modalSpaceId}
        canSend={canSend}
        maxExpirySec={auth.limits?.effective_max_expiry_seconds}
        onClose={() => setModalSpaceId(null)}
        onChanged={() => {
          void loadList('', false)
        }}
        onOpenFilesPage={(sid) => onOpenSpace(sid)}
      />
    </section>
  )
}
