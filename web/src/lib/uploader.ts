import * as tus from 'tus-js-client'
import type { LocalUploadTask } from '../types'
import { createDemoUploadAdapter, IS_DEMO_MODE } from './demoBackend'
import { getCSRFToken } from './api'
import { createTranslator, getActiveLocale, type Locale, type MessageKey } from './i18n'
import { detectMobileEnv } from './mobile'
import { computeTransferPercentage } from './progress'

export interface UploadAuthContext {
  spaceId: string
  isAdmin: boolean
  guestSessionToken?: string
  guestBearerToken?: string
  uploaderName?: string
  uploaderNote?: string
}

export interface ResumableHint {
  spaceId: string
  name: string
  size: number
  lastModified: number
  uploadedBytes: number
  updatedAt: number
}

export interface UploadAdapter {
  url: string | null
  start: () => void
  abort: (shouldTerminate?: boolean) => Promise<void> | void
  findPreviousUploads: () => Promise<tus.PreviousUpload[]>
  resumeFromPreviousUpload: (prev: tus.PreviousUpload) => void
}

export type UploadFactory = (file: File, options: tus.UploadOptions) => UploadAdapter

export interface ControllerOptions {
  uploadFactory?: UploadFactory
  verifyRemoteOffset?: typeof defaultVerifyRemoteOffset
}

const HINT_STORAGE_KEY = 'sharefun_interrupted_uploads_v2'
const RESUME_TTL_MS = 72 * 3600 * 1000 // Aligned with backend 72h StagingTTL & renewable_until

/**
 * Guarantees every HTTP header value sent to XHR / fetch is strictly ISO-8859-1 (ByteString).
 * Prevents browser InvalidCharacterError when user metadata contains Chinese/Emoji/newlines!
 */
export function assertByteStringHeaders(headers: Record<string, string>): Record<string, string> {
  const safe: Record<string, string> = {}
  for (const [key, val] of Object.entries(headers)) {
    for (let i = 0; i < val.length; i++) {
      if (val.charCodeAt(i) > 0xff || /[\r\n\0]/.test(val[i])) {
        throw new Error(`Non-ByteString header value detected for ${key}`)
      }
    }
    safe[key] = val
  }
  return safe
}

export function loadInterruptedHints(spaceId: string): ResumableHint[] {
  try {
    if (typeof localStorage === 'undefined') return []
    const raw = localStorage.getItem(HINT_STORAGE_KEY)
    if (!raw) return []
    const all = JSON.parse(raw) as ResumableHint[]
    const cutoff = Date.now() - RESUME_TTL_MS
    return all.filter((h) => h.spaceId === spaceId && h.updatedAt > cutoff && h.uploadedBytes > 0 && h.uploadedBytes < h.size)
  } catch {
    return []
  }
}

function saveInterruptedHint(hint: ResumableHint) {
  try {
    if (typeof localStorage === 'undefined') return
    const raw = localStorage.getItem(HINT_STORAGE_KEY)
    const all: ResumableHint[] = raw ? JSON.parse(raw) : []
    const next = all.filter(
      (h) => !(h.spaceId === hint.spaceId && h.name === hint.name && h.size === hint.size && h.lastModified === hint.lastModified),
    )
    next.unshift(hint)
    localStorage.setItem(HINT_STORAGE_KEY, JSON.stringify(next.slice(0, 30)))
  } catch {
    // ignore quota errors
  }
}

function removeInterruptedHint(spaceId: string, name: string, size: number, lastModified: number) {
  try {
    if (typeof localStorage === 'undefined') return
    const raw = localStorage.getItem(HINT_STORAGE_KEY)
    if (!raw) return
    const all: ResumableHint[] = JSON.parse(raw)
    const next = all.filter(
      (h) => !(h.spaceId === spaceId && h.name === name && h.size === size && h.lastModified === lastModified),
    )
    localStorage.setItem(HINT_STORAGE_KEY, JSON.stringify(next))
  } catch {
    // ignore
  }
}

// 3-point content-anchored fingerprint (head 64KB + middle 64KB + tail 64KB via file.slice, <3ms, zero full-file RAM!)
export async function buildContentFingerprint(file: File, spaceId: string, relPath: string): Promise<string> {
  const base = `sf10|${spaceId}|${relPath}|${file.name}|${file.size}|${file.lastModified}`
  const subtle = typeof globalThis !== 'undefined' ? globalThis.crypto?.subtle : undefined
  const secure = typeof window === 'undefined' ? true : window.isSecureContext
  if (!subtle || !secure || file.size === 0 || typeof file.slice !== 'function') {
    return base
  }
  try {
    const sampleSize = Math.min(65536, file.size)
    const headBuf = await file.slice(0, sampleSize).arrayBuffer()
    const midStart = Math.max(0, Math.floor((file.size - sampleSize) / 2))
    const midBuf = await file.slice(midStart, midStart + sampleSize).arrayBuffer()
    const tailStart = Math.max(0, file.size - sampleSize)
    const tailBuf = await file.slice(tailStart, file.size).arrayBuffer()

    const combined = new Uint8Array(headBuf.byteLength + midBuf.byteLength + tailBuf.byteLength)
    combined.set(new Uint8Array(headBuf), 0)
    combined.set(new Uint8Array(midBuf), headBuf.byteLength)
    combined.set(new Uint8Array(tailBuf), headBuf.byteLength + midBuf.byteLength)
    const digest = await subtle.digest('SHA-256', combined)
    const hex = Array.from(new Uint8Array(digest))
      .slice(0, 12)
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('')
    return `${base}|${hex}`
  } catch {
    return base
  }
}

// A missing upload may be recreated. A temporary HEAD failure must not create a
// duplicate upload or consume a second reservation while the first still exists.
async function defaultVerifyRemoteOffset(
  url: string,
  headers: Record<string, string>,
  signal: AbortSignal,
): Promise<number | null> {
  const res = await fetch(url, {
    method: 'HEAD',
    signal,
    mode: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    headers: { ...headers, 'Tus-Resumable': '1.0.0' },
  })
  if ([403, 404, 410].includes(res.status)) return null
  if (!res.ok) throw new Error(`response code: ${res.status}`)
  const raw = res.headers.get('Upload-Offset')
  if (!raw || !/^\d+$/.test(raw) || !Number.isSafeInteger(Number(raw))) throw new Error('INVALID_OFFSET')
  return Number(raw)
}

function isLocalUploadUrl(url: string): boolean {
  if (typeof window === 'undefined' || !window.location) return true
  try {
    const parsed = new URL(url, window.location.href)
    return parsed.origin === window.location.origin && /^\/api\/v1\/tus\/[a-zA-Z0-9_-]+$/.test(parsed.pathname)
  } catch {
    return false
  }
}

function isOffline() {
  return typeof navigator !== 'undefined' && navigator.onLine === false
}

async function stopUpload(upload: UploadAdapter | undefined, terminate: boolean) {
  try {
    await upload?.abort(terminate)
  } catch {
    // A completed upload may already have released its temporary server session.
  }
}

interface InternalTaskMeta {
  generation: number
  opChain: Promise<void>
  probe?: AbortController
}

export class TusUploadController {
  private tasks = new Map<string, LocalUploadTask>()
  private meta = new Map<string, InternalTaskMeta>()
  private instances = new Map<string, UploadAdapter>()
  private ewmaState = new Map<string, { lastBytes: number; lastTime: number; speed: number; startTime: number }>()
  private auth: UploadAuthContext
  private onChange: (tasks: LocalUploadTask[]) => void
  private onFileCommitted?: () => void
  private speedTimer: ReturnType<typeof setInterval> | null = null
  private hiddenTimer: ReturnType<typeof setTimeout> | null = null
  private maxConcurrent: number
  private chunkSizeBytes: number
  private destroyed = false
  private uploadFactory: UploadFactory
  private verifyRemoteOffset: typeof defaultVerifyRemoteOffset

  constructor(
    auth: UploadAuthContext,
    onChange: (tasks: LocalUploadTask[]) => void,
    onFileCommitted?: () => void,
    options?: ControllerOptions,
  ) {
    this.auth = auth
    this.onChange = onChange
    this.onFileCommitted = onFileCommitted
    this.uploadFactory =
      options?.uploadFactory ??
      (IS_DEMO_MODE
        ? createDemoUploadAdapter()
        : (file, opts) => new tus.Upload(file, opts))
    this.verifyRemoteOffset = options?.verifyRemoteOffset ?? defaultVerifyRemoteOffset

    const env = detectMobileEnv()
    this.maxConcurrent = env.isMobile ? 2 : 3
    this.chunkSizeBytes = env.isWeChat ? 4 * 1024 * 1024 : env.isMobile ? 5 * 1024 * 1024 : 16 * 1024 * 1024

    this.bindLifecycleListeners()
  }

  public updateAuth(next: Partial<UploadAuthContext>) {
    this.auth = { ...this.auth, ...next }
  }

  public getTasks(): LocalUploadTask[] {
    return Array.from(this.tasks.values()).map((t) => ({ ...t }))
  }

  public addFiles(items: Array<{ file: File; relPath: string }>): string[] {
    if (this.destroyed) return []
    const ids: string[] = []
    for (const item of items) {
      const localId = `u-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
      this.tasks.set(localId, {
        localId,
        file: item.file,
        name: item.file.name,
        // The server splits a full path into directory + filename. Never send a directory alone.
        relPath: item.file.webkitRelativePath || item.relPath,
        size: item.file.size,
        uploadedBytes: 0,
        percentage: 0,
        speedBps: 0,
        etaSeconds: null,
        speedHistory: [],
        state: isOffline() ? 'paused_offline' : 'queued',
      })
      this.meta.set(localId, { generation: 0, opChain: Promise.resolve() })
      ids.push(localId)
    }
    this.emit()
    this.pumpQueue()
    return ids
  }

  private bumpGeneration(localId: string): number {
    const m = this.meta.get(localId)
    if (!m) return -1
    m.probe?.abort()
    m.generation += 1
    return m.generation
  }

  private enqueueOp(localId: string, fn: () => Promise<void>) {
    const m = this.meta.get(localId)
    if (!m) return
    m.opChain = m.opChain.then(fn, fn)
  }

  private suspendTask(task: LocalUploadTask, reason: 'paused' | 'paused_offline' | 'paused_background') {
    const id = task.localId
    this.bumpGeneration(id)
    task.state = reason
    task.speedBps = 0
    task.etaSeconds = null
    // A quick reconnect must wait for the old PATCH to stop before checking its offset.
    this.enqueueOp(id, async () => {
      await stopUpload(this.instances.get(id), false)
      if (reason === 'paused') this.pumpQueue()
    })
  }

  public pause(localId: string) {
    const task = this.tasks.get(localId)
    if (!task || (task.state !== 'queued' && task.state !== 'uploading')) return
    this.suspendTask(task, 'paused')
    this.emit()
  }

  public resume(localId: string) {
    const task = this.tasks.get(localId)
    if (!task || !['paused', 'paused_offline', 'paused_background', 'error'].includes(task.state)) return
    this.bumpGeneration(localId)
    task.state = isOffline() ? 'paused_offline' : 'queued'
    task.errorMessage = undefined
    this.emit()
    this.pumpQueue()
  }

  public cancel(localId: string) {
    const task = this.tasks.get(localId)
    if (!task || task.state === 'ready') return
    this.bumpGeneration(localId)
    removeInterruptedHint(this.auth.spaceId, task.name, task.size, task.file.lastModified)
    task.state = 'cancelled'
    task.speedBps = 0
    const inst = this.instances.get(localId)
    this.instances.delete(localId)
    this.tasks.delete(localId)
    this.meta.delete(localId)
    this.ewmaState.delete(localId)
    void stopUpload(inst, true)
    this.emit()
    this.pumpQueue()
  }

  public hasActiveUploads(): boolean {
    for (const t of this.tasks.values()) {
      if (t.state === 'queued' || t.state === 'uploading' || t.state === 'verifying') return true
    }
    return false
  }

  public destroy() {
    this.destroyed = true
    for (const [id] of this.meta.entries()) {
      this.bumpGeneration(id)
    }
    if (this.speedTimer !== null) clearInterval(this.speedTimer)
    if (this.hiddenTimer !== null) clearTimeout(this.hiddenTimer)
    if (typeof window !== 'undefined') {
      window.removeEventListener('beforeunload', this.warnOnLeave)
      window.removeEventListener('online', this.handleOnline)
      window.removeEventListener('offline', this.handleOffline)
    }
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this.handleVisibility)
    }
    for (const inst of this.instances.values()) {
      void stopUpload(inst, false)
    }
    this.instances.clear()
    this.meta.clear()
    this.ewmaState.clear()
    this.tasks.clear()
  }

  private bindLifecycleListeners() {
    if (typeof window !== 'undefined') {
      window.addEventListener('online', this.handleOnline)
      window.addEventListener('offline', this.handleOffline)
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', this.handleVisibility)
    }
  }

  private warnOnLeave = (event: BeforeUnloadEvent) => {
    event.preventDefault()
    event.returnValue = ''
  }

  private handleOffline = () => {
    for (const task of this.tasks.values()) {
      if (task.state === 'uploading' || task.state === 'queued') {
        this.suspendTask(task, 'paused_offline')
      }
    }
    this.emit()
  }

  private handleOnline = () => {
    for (const task of this.tasks.values()) {
      if (task.state === 'paused_offline') {
        task.state = 'queued'
        task.errorMessage = undefined
      }
    }
    this.emit()
    this.pumpQueue()
  }

  private handleVisibility = () => {
    if (typeof document === 'undefined') return
    if (this.hiddenTimer !== null) clearTimeout(this.hiddenTimer)
    if (document.hidden && detectMobileEnv().isIOS) {
      this.hiddenTimer = setTimeout(() => {
        if (!document.hidden) return
        let changed = false
        for (const task of this.tasks.values()) {
          if (task.state === 'uploading' || task.state === 'queued') {
            this.suspendTask(task, 'paused_background')
            changed = true
          }
        }
        if (changed) this.emit()
      }, 2000)
    } else if (!document.hidden) {
      this.hiddenTimer = setTimeout(() => {
        if (this.destroyed || document.hidden) return
        let resumed = false
        for (const task of this.tasks.values()) {
          if (task.state === 'paused_background') {
            task.state = isOffline() ? 'paused_offline' : 'queued'
            resumed = true
          }
        }
        if (resumed) {
          this.emit()
          this.pumpQueue()
        }
      }, 350)
    }
  }

  private startTelemetryTicker() {
    this.speedTimer = setInterval(() => {
      if (this.destroyed || (typeof document !== 'undefined' && document.hidden)) return
      const now = performance.now()
      let dirty = false
      for (const [id, task] of this.tasks.entries()) {
        if (task.state !== 'uploading') continue
        const st = this.ewmaState.get(id)
        if (!st) continue
        const dt = (now - st.lastTime) / 1000
        if (dt <= 0.1) continue
        const deltaBytes = Math.max(0, task.uploadedBytes - st.lastBytes)
        const instSpeed = deltaBytes / dt
        const alpha = 1 - Math.exp(-dt / 2.5)
        st.speed = st.speed === 0 ? instSpeed : alpha * instSpeed + (1 - alpha) * st.speed
        st.lastBytes = task.uploadedBytes
        st.lastTime = now

        task.speedBps = Math.round(st.speed)
        task.speedHistory = [...task.speedHistory.slice(-29), task.speedBps]
        const elapsed = (now - st.startTime) / 1000
        if (elapsed >= 1.2 && st.speed > 100) {
          task.etaSeconds = Math.max(0, (task.size - task.uploadedBytes) / st.speed)
        } else {
          task.etaSeconds = null
        }
        dirty = true
      }
      if (dirty) this.emit()
    }, 500)
  }

  private pumpQueue() {
    if (this.destroyed || isOffline()) return
    let running = 0
    for (const t of this.tasks.values()) {
      if (t.state === 'uploading' || t.state === 'verifying') running++
    }
    for (const task of this.tasks.values()) {
      if (running >= this.maxConcurrent) break
      if (task.state === 'queued') {
        running++
        const gen = this.bumpGeneration(task.localId)
        task.state = 'uploading'
        task.errorMessage = undefined
        const now = performance.now()
        this.ewmaState.set(task.localId, {
          lastBytes: task.uploadedBytes,
          lastTime: now,
          speed: 0,
          startTime: now,
        })
        this.emit()
        this.enqueueOp(task.localId, async () => {
          try {
            await this.startTask(task, gen)
          } catch (err) {
            this.failTask(task, gen, err instanceof Error ? err : new Error('UPLOAD_FAILED'))
          }
        })
      }
    }
  }

  private isStale(localId: string, gen: number): boolean {
    if (this.destroyed) return true
    const m = this.meta.get(localId)
    const t = this.tasks.get(localId)
    return !m || !t || m.generation !== gen || t.state !== 'uploading'
  }

  private failTask(task: LocalUploadTask, gen: number, err: Error) {
    if (this.destroyed || this.meta.get(task.localId)?.generation !== gen) return
    this.bumpGeneration(task.localId)
    task.state = isOffline() ? 'paused_offline' : 'error'
    task.speedBps = 0
    task.etaSeconds = null
    const code = classifyTusError(err)
    task.errorCode = code
    task.errorMessage = friendlyTusError(err)
    this.emit()
    this.pumpQueue()
  }

  private async startTask(task: LocalUploadTask, gen: number) {
    if (this.isStale(task.localId, gen)) return

    // STRICTLY ASCII/ByteString headers only! Unicode uploaderName/uploaderNote go strictly in base64 tus Upload-Metadata!
    const rawHeaders: Record<string, string> = {}
    if (this.auth.isAdmin) {
      rawHeaders['X-ShareFun-Space-ID'] = this.auth.spaceId
      const csrf = getCSRFToken()
      if (csrf) rawHeaders['X-CSRF-Token'] = csrf
    } else if (this.auth.guestSessionToken) {
      rawHeaders['X-ShareFun-Guest-Session'] = this.auth.guestSessionToken
    } else if (this.auth.guestBearerToken) {
      rawHeaders['Authorization'] = `Bearer ${this.auth.guestBearerToken}`
    }
    const headers = assertByteStringHeaders(rawHeaders)

    const metadata: Record<string, string> = {
      filename: task.name,
      filetype: task.file.type || 'application/octet-stream',
    }
    if (task.relPath) metadata.relativePath = task.relPath
    if (this.auth.uploaderName) metadata.uploaderName = this.auth.uploaderName
    if (this.auth.uploaderNote) metadata.uploaderNote = this.auth.uploaderNote

    const fingerprint = await buildContentFingerprint(task.file, this.auth.spaceId, task.relPath)
    if (this.isStale(task.localId, gen)) return

    // Keep the URL in memory too. Browsers can disable local storage while still
    // supporting reliable pause/resume within the current tab.
    const existingUrl = this.instances.get(task.localId)?.url
    const upload = this.uploadFactory(task.file, {
      endpoint: '/api/v1/tus/',
      chunkSize: this.chunkSizeBytes,
      retryDelays: [1000, 2500, 5000, 10000],
      onShouldRetry: (err) => {
        if (isOffline() || this.isStale(task.localId, gen)) return false
        const status = err.originalResponse?.getStatus() ?? 0
        const body = err.originalResponse?.getBody() || ''
        if (/ONE_TIME_CLAIMED|PAUSED|MAINTENANCE/.test(body)) return false
        return [0, 408, 409, 429, 500, 502, 503, 504].includes(status)
      },
      removeFingerprintOnSuccess: true,
      uploadDataDuringCreation: task.size <= 2 * 1024 * 1024,
      headers,
      metadata,
      fingerprint: async () => fingerprint,
      onProgress: (bytesUploaded, bytesTotal) => {
        if (this.isStale(task.localId, gen)) return
        task.uploadedBytes = bytesUploaded
        task.percentage = computeTransferPercentage(bytesUploaded, bytesTotal, 'uploading')
      },
      onChunkComplete: (_chunkSize, bytesAccepted, bytesTotal) => {
        if (this.isStale(task.localId, gen)) return
        task.uploadedBytes = bytesAccepted
        // XHR progress can be ahead of bytes accepted by the server.
        if (bytesAccepted > 0 && bytesAccepted < bytesTotal) {
          saveInterruptedHint({
            spaceId: this.auth.spaceId,
            name: task.name,
            size: task.size,
            lastModified: task.file.lastModified,
            uploadedBytes: bytesAccepted,
            updatedAt: Date.now(),
          })
        }
        if (bytesAccepted >= bytesTotal) {
          task.state = 'verifying'
          task.percentage = computeTransferPercentage(bytesAccepted, bytesTotal, 'verifying')
          this.emit()
        }
      },
      onSuccess: () => {
        if (this.destroyed || this.meta.get(task.localId)?.generation !== gen) return
        task.uploadedBytes = task.size
        task.percentage = 100
        task.speedBps = 0
        task.etaSeconds = 0
        task.state = 'ready'
        task.tusUrl = upload.url || undefined
        removeInterruptedHint(this.auth.spaceId, task.name, task.size, task.file.lastModified)
        this.instances.delete(task.localId)
        this.ewmaState.delete(task.localId)
        this.meta.delete(task.localId)
        this.emit()
        this.onFileCommitted?.()
        this.pumpQueue()
      },
      onError: (err) => this.failTask(task, gen, err),
    })

    if (this.isStale(task.localId, gen)) return
    let previous: tus.PreviousUpload[] = []
    try {
      previous = await upload.findPreviousUploads()
    } catch {
      // Storage may be unavailable in a private tab.
    }
    if (this.isStale(task.localId, gen)) return
    if (existingUrl && !previous.some((prev) => prev.uploadUrl === existingUrl)) {
      previous.unshift({
        uploadUrl: existingUrl, metadata, size: task.size, creationTime: new Date().toISOString(),
        parallelUploadUrls: null, urlStorageKey: '',
      })
    }
    // A stale record must not hide a newer, valid upload of the same file.
    previous.sort((a, b) => Date.parse(b.creationTime) - Date.parse(a.creationTime))
    const meta = this.meta.get(task.localId)!
    let offset = 0
    for (const prev of previous) {
      if (!prev.uploadUrl || !isLocalUploadUrl(prev.uploadUrl) || prev.parallelUploadUrls) continue
      if (prev.size != null && prev.size !== task.size) continue
      const probe = new AbortController()
      meta.probe = probe
      const timeout = setTimeout(() => probe.abort(), 12000)
      let remote: number | null
      try {
        remote = await this.verifyRemoteOffset(prev.uploadUrl, headers, probe.signal)
      } finally {
        clearTimeout(timeout)
        meta.probe = undefined
      }
      if (this.isStale(task.localId, gen)) return
      if (remote === null || !Number.isSafeInteger(remote) || remote < 0 || remote >= task.size) continue
      upload.resumeFromPreviousUpload(prev)
      offset = remote
      break
    }

    if (this.isStale(task.localId, gen)) return
    this.instances.set(task.localId, upload)
    task.uploadedBytes = offset
    task.percentage = computeTransferPercentage(offset, task.size, 'uploading')
    task.resumedFromBytes = offset || undefined
    const st = this.ewmaState.get(task.localId)
    if (st) st.lastBytes = offset
    if (offset > 0) this.emit()
    if (this.isStale(task.localId, gen)) return
    upload.start()
  }

  private emit() {
    if (this.destroyed) return
    const tasks = this.getTasks()
    // Both workspace and guest queues own the selected File objects in memory.
    if (typeof window !== 'undefined') {
      if (tasks.some((t) => t.state !== 'ready' && t.state !== 'error')) {
        window.addEventListener('beforeunload', this.warnOnLeave)
      } else {
        window.removeEventListener('beforeunload', this.warnOnLeave)
      }
    }
    const running = tasks.some((t) => t.state === 'uploading')
    if (running && this.speedTimer === null) this.startTelemetryTicker()
    if (!running && this.speedTimer !== null) {
      clearInterval(this.speedTimer)
      this.speedTimer = null
    }
    this.onChange(tasks)
  }
}

export function classifyTusError(err: Error | tus.DetailedError): MessageKey {
  // Error messages also contain the upload URL and request ID. A random ID
  // containing “507” must not turn a network interruption into a quota error.
  const response = 'originalResponse' in err ? err.originalResponse : null
  const status = response?.getStatus() ?? Number(err.message.match(/(?:response code: |^)(\d{3})\b/)?.[1])
  const msg = response?.getBody() || err.message || ''
  if (msg.includes('QUOTA_EXCEEDED_USER')) return 'err.quotaExceededUser'
  if (status === 507 || /STORAGE_LOW_WATERMARK|STORAGE_QUOTA_FULL/.test(msg)) return 'err.storageLowWatermark'
  if (status === 423 || msg.includes('PAUSED')) return 'err.tusPaused'
  if (msg.includes('ONE_TIME_CLAIMED')) return 'err.oneTimeClaimed'
  if (status === 409 || msg.includes('INVALID_OFFSET')) return 'err.invalidOffset'
  if (status === 460 || msg.includes('ERR_CHECKSUM_MISMATCH')) return 'err.checksumMismatch'
  if (status === 413 || /FILE_TOO_LARGE|QUOTA_EXCEEDED/.test(msg)) return 'err.tusTooLarge'
  if (status === 422 || msg.includes('MAX_FILES_EXCEEDED')) return 'err.maxFilesExceeded'
  if (status === 410 || /EXPIRED|REVOKED|CLOSED/.test(msg)) return 'err.tusExpiredOrClosed'
  if (status === 403 || status === 401) return 'err.tusUnauthorized'
  if (status === 429 || status === 503) return 'err.serverBusy'
  return 'err.tusInterrupted'
}

export function friendlyTusError(err: Error | tus.DetailedError, locale: Locale = getActiveLocale()): string {
  const t = createTranslator(locale)
  return t(classifyTusError(err) as never)
}
