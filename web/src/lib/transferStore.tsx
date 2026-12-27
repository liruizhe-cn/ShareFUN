import {rememberBatch,clearBatches} from './receipts'
import React, { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import type {
  DiskStats,
  StorageByMode,
  LiveTransfer,
  LocalUploadTask,
  RuntimeSettings,
  SpaceDTO,
  TransferMode,
  UserUsage,
} from '../types'
import { api, ApiError } from './api'
import { IS_DEMO_MODE } from './demoBackend'
import { translateActive } from './i18n'
import { TusUploadController } from './uploader'
import { computeBatchProgress } from './progress'

export interface ToastNotice {
  id: string
  message: string
  tone?: 'default' | 'success' | 'danger'
  actionLabel?: string
  onAction?: () => void
}

interface TransferStoreValue {
  activeSendSpace: SpaceDTO | null
  setActiveSendSpace: (s: SpaceDTO | null) => void
  activeReceiveSpace: SpaceDTO | null
  setActiveReceiveSpace: (s: SpaceDTO | null) => void
  activeRelaySpace: SpaceDTO | null
  setActiveRelaySpace: (s: SpaceDTO | null) => void

  tasksBySpace: Record<string, LocalUploadTask[]>
  getTasksForSpace: (spaceId: string) => LocalUploadTask[]
  enqueueSendFiles: (
    items: Array<{ file: File; relPath: string }>,
    createOpts: {
      title?: string
      note?: string
      passcode?: string
      expires_in_seconds?: number
      max_downloads?: number
    },
  ) => Promise<SpaceDTO>
  enqueueFilesToSpace: (spaceId: string, items: Array<{ file: File; relPath: string }>) => void
  pauseTask: (spaceId: string, localId: string) => void
  resumeTask: (spaceId: string, localId: string) => void
  cancelTask: (spaceId: string, localId: string) => void
  resetSendSession: () => void

  recentSpaces: SpaceDTO[]
  storageByMode: StorageByMode | null
  syncError: string
  loaded: boolean
  revision: number
  diskStats: DiskStats | null
  userUsage: UserUsage | null
  quotaBytes: number
  settings: RuntimeSettings | null
  serverTransfers: LiveTransfer[]
  trashedCount: number
  refreshAdminState: () => Promise<void>
  refreshSpaceById: (spaceId: string) => Promise<SpaceDTO | null>
  totalActiveLocalUploads: number
  overallUploadProgress: number | undefined

  toast: ToastNotice | null
  showToast: (
    message: string,
    opts?: {
      tone?: 'default' | 'success' | 'danger'
      actionLabel?: string
      onAction?: () => void
      durationMs?: number
    },
  ) => void
  dismissToast: () => void
  announce: (text: string) => void
}

const TransferStoreContext = createContext<TransferStoreValue | null>(null)

export function TransferStoreProvider({
  authenticated,
  userId,
  onSessionRevoked,
  announce,
  children,
}: {
  authenticated: boolean
  userId?: string
  onSessionRevoked?: () => void
  announce: (text: string) => void
  children: React.ReactNode
}) {
  const [activeSendSpace, setActiveSendSpace] = useState<SpaceDTO | null>(null)
  const [activeReceiveSpace, setActiveReceiveSpace] = useState<SpaceDTO | null>(null)
  const [activeRelaySpace, setActiveRelaySpace] = useState<SpaceDTO | null>(null)
  const [tasksBySpace, setTasksBySpace] = useState<Record<string, LocalUploadTask[]>>({})
  const [storageByMode, setStorageByMode] = useState<StorageByMode | null>(null)
  const [syncError, setSyncError] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [revision, setRevision] = useState(0)
  const [recentSpaces, setRecentSpaces] = useState<SpaceDTO[]>([])
  const [diskStats, setDiskStats] = useState<DiskStats | null>(null)
  const [userUsage, setUserUsage] = useState<UserUsage | null>(null)
  const [quotaBytes, setQuotaBytes] = useState<number>(-1)
  const [settings, setSettings] = useState<RuntimeSettings | null>(null)
  const [serverTransfers, setServerTransfers] = useState<LiveTransfer[]>([])
  const [trashedCount, setTrashedCount] = useState(0)
  const [toast, setToast] = useState<ToastNotice | null>(null)

  // Session identity also changes on unmount. A late space creation must never
  // start an upload after logout, even when the next login has the same user ID.
  const sessionRef = useRef<symbol | null>(null)
  const refreshTimerRef = useRef<number | null>(null)
  const refreshSerial = useRef(0)
  const appliedSerial = useRef(0)
  const controllersRef = useRef<Map<string, TusUploadController>>(new Map())
  const pendingSendSpacePromiseRef = useRef<Promise<SpaceDTO> | null>(null)
  const activeSendSpaceRef = useRef<SpaceDTO | null>(null)
  activeSendSpaceRef.current = activeSendSpace
  const toastTimerRef = useRef<number | null>(null)
  const onRevokedRef = useRef(onSessionRevoked)
  onRevokedRef.current = onSessionRevoked

  const showToast = useCallback(
    (
      message: string,
      opts?: {
        tone?: 'default' | 'success' | 'danger'
        actionLabel?: string
        onAction?: () => void
        durationMs?: number
      },
    ) => {
      if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current)
      const id = `t-${Date.now()}`
      setToast({
        id,
        message,
        tone: opts?.tone || 'default',
        actionLabel: opts?.actionLabel,
        onAction: opts?.onAction,
      })
      toastTimerRef.current = window.setTimeout(
        () => {
          setToast((cur) => (cur?.id === id ? null : cur))
        },
        opts?.durationMs ?? (opts?.actionLabel ? 6500 : 2800),
      )
    },
    [],
  )

  const dismissToast = useCallback(() => {
    if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current)
    setToast(null)
  }, [])

  const refreshAdminState = useCallback(async () => {
    const session = sessionRef.current
    if (!session || !authenticated || !userId) return
    const serial = ++refreshSerial.current
    try {
      const [stats, spacesRes, transfersRes] = await Promise.allSettled([
        api.adminStats(),
        api.adminListSpaces({ limit: 30 }),
        api.adminTransfers(),
      ])
      if (sessionRef.current !== session || serial < appliedSerial.current) return
      appliedSerial.current = serial
      const failures = [stats, spacesRes, transfersRes].filter((x) => x.status === 'rejected')
      if (
        failures.some((x) => x.status === 'rejected' && x.reason instanceof ApiError && x.reason.status === 401)
      ) {
        onRevokedRef.current?.()
        return
      }
      setSyncError(failures.length ? translateActive('app.syncPartialError') : '')
      if (stats.status === 'fulfilled') {
        const data = stats.value
        setStorageByMode(data.storage_by_mode ?? null)
        setDiskStats(data.disk || null)
        setSettings(data.settings || null)
        setUserUsage(data.usage || null)
        setQuotaBytes(typeof data.quota_bytes === 'number' ? data.quota_bytes : -1)
        setTrashedCount((data.trashed_spaces || 0) + (data.trashed_files || 0))
      }
      if (spacesRes.status === 'fulfilled') {
        setLoaded(true)
        setRevision(serial)
        const list = spacesRes.value.spaces || []
        setRecentSpaces(list)
        setActiveSendSpace((cur) => (cur ? list.find((x) => x.id === cur.id) || cur : cur))
        setActiveReceiveSpace((cur) => (cur ? list.find((x) => x.id === cur.id) || cur : cur))
        setActiveRelaySpace((cur) => (cur ? list.find((x) => x.id === cur.id) || cur : cur))
      }
      if (transfersRes.status === 'fulfilled') setServerTransfers(transfersRes.value.transfers || [])
    } catch {
      if (sessionRef.current === session && serial >= appliedSerial.current)
        setSyncError(translateActive('app.syncFailed'))
    }
  }, [authenticated, userId])

  // One file can report both a local completion and several SSE events. Avoid
  // refetching the entire workspace for every event in a large folder upload.
  const scheduleRefresh = useCallback(() => {
    if (!sessionRef.current || refreshTimerRef.current !== null) return
    refreshTimerRef.current = window.setTimeout(() => {
      refreshTimerRef.current = null
      void refreshAdminState()
    }, 200)
  }, [refreshAdminState])

  const refreshSpaceById = useCallback(async (spaceId: string): Promise<SpaceDTO | null> => {
    const session = sessionRef.current
    if (!session) return null
    try {
      const sp = await api.adminGetSpace(spaceId)
      if (sessionRef.current !== session) return null
      setActiveSendSpace((cur) => (cur?.id === spaceId ? sp : cur))
      setActiveReceiveSpace((cur) => (cur?.id === spaceId ? sp : cur))
      setActiveRelaySpace((cur) => (cur?.id === spaceId ? sp : cur))
      setRecentSpaces((prev) => {
        const idx = prev.findIndex((x) => x.id === spaceId)
        if (idx < 0) return [sp, ...prev]
        const next = [...prev]
        next[idx] = sp
        return next
      })
      return sp
    } catch {
      return null
    }
  }, [])

  const getOrCreateController = useCallback(
    (spaceId: string): TusUploadController => {
      if (!sessionRef.current) throw new Error('SESSION_CLOSED')
      let ctrl = controllersRef.current.get(spaceId)
      if (!ctrl) {
        const started=performance.now()
        ctrl = new TusUploadController(
          { spaceId, isAdmin: true },
          (tasks) => {
            const finished = tasks.every((t) => t.state === 'ready')
            if (finished) {
              rememberBatch(spaceId,tasks.reduce((n,t)=>n+t.size,0),tasks.length,(performance.now()-started)/1000)
              controllersRef.current.delete(spaceId)
              ctrl?.destroy()
            }
            setTasksBySpace((prev) => {
              const next = { ...prev, [spaceId]: tasks }
              if (!finished) return next
              // Retain finished bytes while other spaces in the batch are active.
              // Once idle, release File references before starting a new batch.
              return Object.values(next).some((list) => list.some((t) => t.state !== 'ready')) ? next : {}
            })
          },
          () => {
            scheduleRefresh()
            announce(translateActive('app.announceFileCommitted'))
          },
        )
        controllersRef.current.set(spaceId, ctrl)
      }
      return ctrl
    },
    [scheduleRefresh, announce],
  )

  const enqueueSendFiles = useCallback(
    async (
      items: Array<{ file: File; relPath: string }>,
      createOpts: {
        title?: string
        note?: string
        passcode?: string
        expires_in_seconds?: number
        max_downloads?: number
      },
    ): Promise<SpaceDTO> => {
      const session = sessionRef.current
      if (!session) throw new Error('SESSION_CLOSED')
      if (!items.length) throw new Error('EMPTY_UPLOAD')
      let space = activeSendSpaceRef.current
      if (!space || space.status === 'revoked' || space.status === 'expired') {
        if (!pendingSendSpacePromiseRef.current) {
          const defaultTitle =
            createOpts.title?.trim() ||
            (items.length === 1
              ? items[0].file.name
              : translateActive('studio.defaultSendTitle', {
                  name: items[0].file.name,
                  count: items.length,
                }))
          const pending = api
            .adminCreateSpace({
              mode: 'send' as TransferMode,
              title: defaultTitle,
              note: createOpts.note,
              passcode: createOpts.passcode,
              expires_in_seconds: createOpts.expires_in_seconds,
              max_downloads: createOpts.max_downloads,
            })
            .then((created) => {
              if (session !== sessionRef.current) throw new Error('SESSION_CLOSED')
              if (pendingSendSpacePromiseRef.current === pending) {
                activeSendSpaceRef.current = created
                setActiveSendSpace(created)
              }
              void refreshAdminState()
              return created
            })
            .finally(() => {
              if (pendingSendSpacePromiseRef.current === pending) pendingSendSpacePromiseRef.current = null
            })
          pendingSendSpacePromiseRef.current = pending
        }
        space = await pendingSendSpacePromiseRef.current
      }
      if (session !== sessionRef.current) throw new Error('SESSION_CLOSED')
      const ctrl = getOrCreateController(space.id)
      ctrl.addFiles(items)
      announce(translateActive('app.announceStartedUploads', { count: items.length }))
      return space
    },
    [getOrCreateController, refreshAdminState, announce],
  )

  const enqueueFilesToSpace = useCallback(
    (spaceId: string, items: Array<{ file: File; relPath: string }>) => {
      const ctrl = getOrCreateController(spaceId)
      ctrl.addFiles(items)
    },
    [getOrCreateController],
  )

  const pauseTask = useCallback((spaceId: string, localId: string) => {
    controllersRef.current.get(spaceId)?.pause(localId)
  }, [])

  const resumeTask = useCallback((spaceId: string, localId: string) => {
    controllersRef.current.get(spaceId)?.resume(localId)
  }, [])

  const cancelTask = useCallback((spaceId: string, localId: string) => {
    controllersRef.current.get(spaceId)?.cancel(localId)
  }, [])

  const resetSendSession = useCallback(() => {
    pendingSendSpacePromiseRef.current = null
    activeSendSpaceRef.current = null
    setActiveSendSpace(null)
  }, [])

  const getTasksForSpace = useCallback(
    (spaceId: string): LocalUploadTask[] => tasksBySpace[spaceId] || [],
    [tasksBySpace],
  )

  const { totalActiveLocalUploads, overallUploadProgress } = useMemo(() => {
    const tasks = Object.values(tasksBySpace).flat()
    return {
      totalActiveLocalUploads: tasks.filter(
        (t) => t.state === 'queued' || t.state === 'uploading' || t.state === 'verifying',
      ).length,
      overallUploadProgress: computeBatchProgress(tasks),
    }
  }, [tasksBySpace])

  // Clean up on unmount as well as account changes.
  useEffect(() => {
    setToast(null)
    clearBatches()
    setTasksBySpace({})
    setActiveSendSpace(null)
    setActiveReceiveSpace(null)
    setActiveRelaySpace(null)
    setRecentSpaces([])
    setStorageByMode(null)
    setLoaded(false)
    setSyncError('')
    setRevision(0)
    setDiskStats(null)
    setUserUsage(null)
    setQuotaBytes(-1)
    setSettings(null)
    setServerTransfers([])
    setTrashedCount(0)

    if (!authenticated || !userId) return

    sessionRef.current = Symbol(userId)
    void refreshAdminState()
    let es: EventSource | null = null
    let closed = false

    const stopTransfers = () => {
      sessionRef.current = null
      pendingSendSpacePromiseRef.current = null
      activeSendSpaceRef.current = null
      for (const ctrl of controllersRef.current.values()) ctrl.destroy()
      controllersRef.current.clear()
      if (toastTimerRef.current !== null) window.clearTimeout(toastTimerRef.current)
      if (refreshTimerRef.current !== null) window.clearTimeout(refreshTimerRef.current)
      refreshTimerRef.current = null
    }

    const connect = () => {
      if (closed || IS_DEMO_MODE) return
      es = new EventSource('/api/v1/admin/events')
      es.addEventListener('snapshot', (e) => {
        try {
          const data = JSON.parse((e as MessageEvent).data)
          if (data.disk) setDiskStats(data.disk)
          if (data.usage) setUserUsage(data.usage)
          if (Array.isArray(data.transfers)) setServerTransfers(data.transfers)
        } catch {
          // ignore
        }
      })
      es.addEventListener('session_revoked', () => {
        es?.close()
        stopTransfers()
        onRevokedRef.current?.()
      })
      es.addEventListener('file_started', scheduleRefresh)
      es.addEventListener('file_ready', scheduleRefresh)
      es.addEventListener('file_deleted', scheduleRefresh)
      es.addEventListener('space_updated', scheduleRefresh)
      es.addEventListener('revoked', scheduleRefresh)
      es.addEventListener('batch_closed', scheduleRefresh)
      es.addEventListener('download_started', scheduleRefresh)
      es.addEventListener('open', scheduleRefresh)
    }
    connect()

    const onVisibility = () => {
      if (!document.hidden) scheduleRefresh()
    }
    const offline = () => setSyncError(translateActive('app.networkOffline'))
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('online', scheduleRefresh)
    window.addEventListener('offline', offline)
    const pollTimer = window.setInterval(() => {
      if (!document.hidden) void refreshAdminState()
    }, 15000)

    return () => {
      closed = true
      es?.close()
      window.clearInterval(pollTimer)
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('online', scheduleRefresh)
      window.removeEventListener('offline', offline)
      stopTransfers()
    }
  }, [authenticated, userId, refreshAdminState, scheduleRefresh])

  const value = useMemo<TransferStoreValue>(
    () => ({
      activeSendSpace,
      setActiveSendSpace,
      activeReceiveSpace,
      setActiveReceiveSpace,
      activeRelaySpace,
      setActiveRelaySpace,
      tasksBySpace,
      getTasksForSpace,
      enqueueSendFiles,
      enqueueFilesToSpace,
      pauseTask,
      resumeTask,
      cancelTask,
      resetSendSession,
      recentSpaces,
      storageByMode,
      syncError,
      loaded,
      revision,
      diskStats,
      userUsage,
      quotaBytes,
      settings,
      serverTransfers,
      trashedCount,
      refreshAdminState,
      refreshSpaceById,
      totalActiveLocalUploads,
      overallUploadProgress,
      toast,
      showToast,
      dismissToast,
      announce,
    }),
    [
      activeSendSpace,
      activeReceiveSpace,
      activeRelaySpace,
      tasksBySpace,
      getTasksForSpace,
      enqueueSendFiles,
      enqueueFilesToSpace,
      pauseTask,
      resumeTask,
      cancelTask,
      resetSendSession,
      recentSpaces,
      storageByMode,
      syncError,
      loaded,
      revision,
      diskStats,
      userUsage,
      quotaBytes,
      settings,
      serverTransfers,
      trashedCount,
      refreshAdminState,
      refreshSpaceById,
      totalActiveLocalUploads,
      overallUploadProgress,
      toast,
      showToast,
      dismissToast,
      announce,
    ],
  )

  return <TransferStoreContext.Provider value={value}>{children}</TransferStoreContext.Provider>
}

export function useTransferStore(): TransferStoreValue {
  const ctx = useContext(TransferStoreContext)
  if (!ctx) throw new Error('useTransferStore must be used inside TransferStoreProvider')
  return ctx
}
