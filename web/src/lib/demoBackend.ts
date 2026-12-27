import type * as tus from 'tus-js-client'
import type {
  ActivityEvent,
  AuthMe,
  BidirectionalPreview,
  DiskStats,
  FileDTO,
  GCReport,
  GuestMeta,
  GuestUnlockResponse,
  InviteDTO,
  InvitePreview,
  LiveTransfer,
  ReceivePolicy,
  RetentionPolicy,
  RuntimeSettings,
  SpaceDTO,
  SpaceLinkDTO,
  StorageByMode,
  TokenRole,
  TransferMode,
  UserDTO,
  UserImpactDTO,
  UserSessionDTO,
  UserUsage,
} from '../types'
import type { UploadAdapter, UploadFactory } from './uploader'

declare const __SF_DEMO_MODE__: boolean | undefined
export const IS_DEMO_MODE = typeof __SF_DEMO_MODE__ !== 'undefined' && __SF_DEMO_MODE__ === true

class DemoApiError extends Error {
  status: number
  code: string
  data?: Record<string, unknown>
  constructor(status: number, code: string, message: string, data?: Record<string, unknown>) {
    super(message)
    this.status = status
    this.code = code
    this.data = data
  }
}

const AUTH_SESSION_KEY = 'sharefun_demo_auth_v2'
const GiB = 1024 * 1024 * 1024
const MiB = 1024 * 1024

let seq = 100
const nextId = (prefix: string) => `${prefix}_${Date.now().toString(36)}_${(++seq).toString(36)}`
const nowSec = () => Math.floor(Date.now() / 1000)

function makeLinkUrl(prefix: string, token: string): string {
  if (typeof window === 'undefined') return `#/${prefix}/${token}`
  const base = `${window.location.origin}${window.location.pathname}`
  return `${base}#/${prefix}/${token}`
}

function makeInviteUrl(token: string): string {
  if (typeof window === 'undefined') return `#/invite/${token}`
  const base = `${window.location.origin}${window.location.pathname}`
  return `${base}#/invite/${token}`
}

function clone<T>(v: T): T {
  return JSON.parse(JSON.stringify(v)) as T
}

interface InternalSpace extends SpaceDTO {
  passcode?: string
}

interface InternalInvite extends InviteDTO {
  user_id: string
  username: string
  consumed?: boolean
}

const blobStore = new Map<string, Blob>()
const fileMetaStore = new Map<string, FileDTO>()
const spacesStore = new Map<string, InternalSpace>()
const usersStore = new Map<string, UserDTO>()
const invitesStore = new Map<string, InternalInvite>()
const sessionsStore: UserSessionDTO[] = []
const activityStore: ActivityEvent[] = []
const guestSessions = new Map<string, { spaceId: string; role: TokenRole; tokenId: string; uploaderName: string; uploaderNote: string; myFileIds: Set<string> }>()

let settingsState: RuntimeSettings = {
  max_storage_bytes: 500 * GiB,
  max_file_size_bytes: 200 * GiB,
  default_expiry_seconds: 7 * 86400,
  max_concurrent_uploads: 4,
  max_concurrent_downloads: 50,
  max_concurrent_zips: 4,
  upload_rate_limit_bps: 0,
  download_rate_limit_bps: 0,
  master_mode: 'normal',
  brand_name: 'ShareFUN',
  brand_subtitle: 'by Calvin',
  default_theme: 'system',
  auto_cleanup_grace_seconds: 60,
  min_free_disk_bytes: 10 * GiB,
}

let seeded = false

function makeSamplePngBlob(): Blob {
  // Minimal valid 1x1 cobalt PNG fallback if canvas isn't available
  const b64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=='
  try {
    if (typeof document !== 'undefined') {
      const canvas = document.createElement('canvas')
      canvas.width = 640
      canvas.height = 400
      const ctx = canvas.getContext('2d')
      if (ctx) {
        const g = ctx.createLinearGradient(0, 0, 640, 400)
        g.addColorStop(0, '#0F172A')
        g.addColorStop(0.55, '#1D4ED8')
        g.addColorStop(1, '#38BDF8')
        ctx.fillStyle = g
        ctx.fillRect(0, 0, 640, 400)
        ctx.fillStyle = 'rgba(255,255,255,0.92)'
        ctx.font = '600 34px system-ui, -apple-system, sans-serif'
        ctx.fillText('ShareFUN 2.0', 48, 175)
        ctx.fillStyle = 'rgba(226,232,240,0.85)'
        ctx.font = '400 18px system-ui, -apple-system, sans-serif'
        ctx.fillText('Live Demo Preview · Send / Receive / Relay', 48, 215)
        const dataUrl = canvas.toDataURL('image/png')
        const raw = atob(dataUrl.split(',')[1] || b64)
        const bytes = new Uint8Array(raw.length)
        for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
        return new Blob([bytes], { type: 'image/png' })
      }
    }
  } catch {
    // fallback below
  }
  const raw = atob(b64)
  const bytes = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i)
  return new Blob([bytes], { type: 'image/png' })
}

function addSeedFile(space: InternalSpace, name: string, content: Blob, uploaderName = '', uploaderNote = '', trashed = false) {
  const now = nowSec()
  const fid = nextId('fil')
  const dto: FileDTO = {
    file_id: fid,
    space_id: space.id,
    space_mode: space.mode,
    space_title: space.title,
    name,
    rel_path: name,
    mime_type: content.type || 'application/octet-stream',
    declared_size: content.size,
    size: content.size,
    uploaded_bytes: content.size,
    state: 'ready',
    uploader_name: uploaderName,
    uploader_note: uploaderNote,
    download_count: 1,
    created_at: now - 3600,
    committed_at: now - 3500,
    trashed_at: trashed ? now - 900 : null,
  }
  blobStore.set(fid, content)
  fileMetaStore.set(fid, dto)
  if (!space.files) space.files = []
  space.files.push(dto)
  recomputeSpace(space)
  return dto
}

function recomputeSpace(space: InternalSpace) {
  const activeFiles = (space.files || []).filter((f) => !f.trashed_at && f.state !== 'deleted')
  space.file_count = activeFiles.length
  space.ready_count = activeFiles.filter((f) => f.state === 'ready').length
  space.uploading_count = activeFiles.filter((f) => f.state === 'uploading').length
  space.verifying_count = activeFiles.filter((f) => f.state === 'verifying').length
  space.downloadable_count = space.ready_count
  space.used_bytes = activeFiles.reduce((acc, f) => acc + (f.size || 0), 0)
  space.download_count = activeFiles.reduce((acc, f) => acc + (f.download_count || 0), 0)
  space.active_link_count = space.links.filter((l) => !l.revoked && !l.paused).length
  for (const l of space.links) {
    l.url = makeLinkUrl(l.prefix, l.token)
  }
}

function ensureSeeded() {
  if (seeded) return
  seeded = true
  const now = nowSec()

  // Seed Users
  const testUser: UserDTO = {
    id: 'usr_test_owner',
    username: 'test',
    role: 'owner',
    status: 'active',
    effective_status: 'active',
    capabilities: {
      can_send: true,
      can_receive: true,
      can_relay: true,
      can_permanent_receive: true,
    },
    quota_bytes: 100 * GiB,
    max_file_bytes: 200 * GiB,
    max_expiry_seconds: 30 * 86400,
    totp_enabled: false,
    usage: {
      logical_used_bytes: 0,
      live_bytes: 0,
      trashed_bytes: 0,
      reserved_bytes: 0,
      active_space_count: 3,
      active_link_count: 4,
      file_count: 4,
      trashed_file_count: 1,
      over_quota: false,
    },
    active_session_count: 2,
    created_at: now - 86400 * 30,
    updated_at: now - 3600,
  }
  const aliceUser: UserDTO = {
    ...clone(testUser),
    id: 'usr_alice',
    username: 'alice',
    role: 'member',
    quota_bytes: 20 * GiB,
    active_session_count: 1,
    usage: {
      logical_used_bytes: 142 * MiB,
      live_bytes: 142 * MiB,
      trashed_bytes: 0,
      reserved_bytes: 0,
      active_space_count: 1,
      active_link_count: 1,
      file_count: 2,
      trashed_file_count: 0,
      over_quota: false,
    },
  }
  const bobInviteToken = 'inv_demo_bob_2026'
  const bobUser: UserDTO = {
    ...clone(testUser),
    id: 'usr_bob',
    username: 'bob',
    role: 'member',
    status: 'pending',
    effective_status: 'pending',
    quota_bytes: 10 * GiB,
    capabilities: {
      can_send: true,
      can_receive: true,
      can_relay: false,
      can_permanent_receive: false,
    },
    active_session_count: 0,
    pending_invite: {
      id: 'inv_bob_1',
      purpose: 'activate',
      expires_at: now + 86400 * 3,
    },
    usage: {
      logical_used_bytes: 0,
      live_bytes: 0,
      trashed_bytes: 0,
      reserved_bytes: 0,
      active_space_count: 0,
      active_link_count: 0,
      file_count: 0,
      trashed_file_count: 0,
      over_quota: false,
    },
  }
  usersStore.set(testUser.id, testUser)
  usersStore.set(aliceUser.id, aliceUser)
  usersStore.set(bobUser.id, bobUser)
  invitesStore.set(bobInviteToken, {
    id: 'inv_bob_1',
    purpose: 'activate',
    token: bobInviteToken,
    path: `/invite/${bobInviteToken}`,
    url: makeInviteUrl(bobInviteToken),
    expires_at: now + 86400 * 3,
    user_id: bobUser.id,
    username: bobUser.username,
  })

  // Seed Sessions
  sessionsStore.push(
    {
      id: 'sess_current',
      current: true,
      ip_prefix: '127.0.0.1',
      user_agent: typeof navigator !== 'undefined' ? navigator.userAgent : 'Browser Demo',
      created_at: now - 1200,
      last_seen_at: now,
      expires_at: now + 86400 * 7,
    },
    {
      id: 'sess_mobile',
      current: false,
      ip_prefix: '100.64.0.x',
      user_agent: 'iPhone Safari · ShareFUN Mobile',
      created_at: now - 86400,
      last_seen_at: now - 7200,
      expires_at: now + 86400 * 6,
    },
  )

  // Space 1: Send
  const spSend: InternalSpace = {
    id: 'sp_demo_send',
    mode: 'send',
    bidirectional: false,
    receive_policy: 'multi',
    retention_policy: 'retain',
    title: 'ShareFUN 2.0 Launch Kit',
    note: 'Release notes & visual study card — try previewing or opening the share link in a new tab.',
    has_passcode: false,
    max_total_bytes: 50 * GiB,
    max_file_bytes: 20 * GiB,
    max_files: 100,
    max_downloads: 0,
    used_bytes: 0,
    reserved_bytes: 0,
    file_count: 0,
    one_time_consumed: false,
    status: 'active',
    intake_state: 'open',
    expires_at: now + 86400 * 7,
    created_at: now - 7200,
    updated_at: now - 1800,
    links: [
      {
        id: 'tok_send_1',
        role: 'download',
        prefix: 's',
        token: 'demo-launch-kit',
        path: '/s/demo-launch-kit',
        url: makeLinkUrl('s', 'demo-launch-kit'),
        revoked: false,
        paused: false,
      },
    ],
    files: [],
  }
  addSeedFile(
    spSend,
    'ShareFUN-2.0-Overview.md',
    new Blob(
      [
        '# ShareFUN 2.0 — Live Interactive Demo\n\nWelcome! You are signed in with the `test` demo account.\n\n- **Send**: Drop any file to simulate chunked upload & generate a live guest download link.\n- **Receive**: Create a blind inbox where guests upload without seeing other submissions.\n- **Relay**: Issue separate Upload (A) and Download (B) links with independent pause/revoke controls.\n\nAll demo data stays strictly inside your browser session.\n',
      ],
      { type: 'text/plain' },
    ),
  )
  addSeedFile(spSend, 'ShareFUN-Visual-Card.png', makeSamplePngBlob())
  spacesStore.set(spSend.id, spSend)

  // Space 2: Receive (Permanent Blind Inbox)
  const spReceive: InternalSpace = {
    id: 'sp_demo_inbox',
    mode: 'receive',
    bidirectional: false,
    receive_policy: 'permanent',
    retention_policy: 'retain',
    title: 'Design Assets · Fixed Inbox',
    note: 'Permanent blind drop link. Guests can upload directly without registration or seeing existing files.',
    has_passcode: false,
    max_total_bytes: 100 * GiB,
    max_file_bytes: 50 * GiB,
    max_files: 500,
    max_downloads: 0,
    used_bytes: 0,
    reserved_bytes: 0,
    file_count: 0,
    one_time_consumed: false,
    status: 'active',
    intake_state: 'open',
    expires_at: null,
    created_at: now - 86400 * 5,
    updated_at: now - 3200,
    links: [
      {
        id: 'tok_recv_1',
        role: 'upload',
        prefix: 'r',
        token: 'demo-design-inbox',
        path: '/r/demo-design-inbox',
        url: makeLinkUrl('r', 'demo-design-inbox'),
        revoked: false,
        paused: false,
      },
    ],
    files: [],
  }
  addSeedFile(
    spReceive,
    'Field-Notes-Kamakura.txt',
    new Blob(
      ['Kamakura shoreline shoot notes:\n- Shot on 35mm f/1.4\n- Color profile: Cobalt neutral\n- Ready for edit handoff.\n'],
      { type: 'text/plain' },
    ),
    'Kenji',
    'Uploaded from iPhone Safari — RAW selects coming tonight.',
  )
  spacesStore.set(spReceive.id, spReceive)

  // Space 3: Relay (A/B Split)
  const spRelay: InternalSpace = {
    id: 'sp_demo_relay',
    mode: 'relay',
    bidirectional: false,
    receive_policy: 'multi',
    retention_policy: 'retain',
    title: 'Client Handoff Bridge (A → B)',
    note: 'Uploader A uses /u/… (blind upload only). Recipient B uses /d/… (download only).',
    has_passcode: false,
    max_total_bytes: 50 * GiB,
    max_file_bytes: 20 * GiB,
    max_files: 200,
    max_downloads: 0,
    used_bytes: 0,
    reserved_bytes: 0,
    file_count: 0,
    one_time_consumed: false,
    status: 'active',
    intake_state: 'open',
    expires_at: now + 86400 * 3,
    created_at: now - 14400,
    updated_at: now - 900,
    links: [
      {
        id: 'tok_relay_a',
        role: 'upload',
        prefix: 'u',
        token: 'demo-relay-upload-a',
        path: '/u/demo-relay-upload-a',
        url: makeLinkUrl('u', 'demo-relay-upload-a'),
        revoked: false,
        paused: false,
      },
      {
        id: 'tok_relay_b',
        role: 'download',
        prefix: 'd',
        token: 'demo-relay-download-b',
        path: '/d/demo-relay-download-b',
        url: makeLinkUrl('d', 'demo-relay-download-b'),
        revoked: false,
        paused: false,
      },
    ],
    files: [],
  }
  addSeedFile(
    spRelay,
    'Final-Deliverable-Checklist.md',
    new Blob(
      ['# Relay Delivery Checklist\n\n1. ProRes 422 HQ master exported\n2. Subtitles verified (ZH / EN / JA)\n3. Link A can be paused while Link B continues downloading.\n'],
      { type: 'text/plain' },
    ),
    'Studio A',
    'Master package ready for client review',
  )
  spacesStore.set(spRelay.id, spRelay)

  // Space 4: Trashed sample space so Trash view works out of the box
  const spTrash: InternalSpace = {
    id: 'sp_demo_trash',
    mode: 'send',
    bidirectional: false,
    receive_policy: 'multi',
    retention_policy: 'retain',
    title: 'Old Draft Archive',
    note: 'Moved to trash — test Restore or Empty Trash.',
    has_passcode: false,
    max_total_bytes: 10 * GiB,
    max_file_bytes: 5 * GiB,
    max_files: 50,
    max_downloads: 0,
    used_bytes: 0,
    reserved_bytes: 0,
    file_count: 0,
    one_time_consumed: false,
    status: 'active',
    intake_state: 'open',
    expires_at: now + 86400,
    trashed_at: now - 600,
    created_at: now - 86400 * 4,
    updated_at: now - 600,
    links: [],
    files: [],
  }
  addSeedFile(
    spTrash,
    'draft-notes-v1.txt',
    new Blob(['Archived draft notes.\n'], { type: 'text/plain' }),
    '',
    '',
    true,
  )
  spacesStore.set(spTrash.id, spTrash)

  // Activity feed
  activityStore.push(
    {
      id: nextId('act'),
      timestamp: now - 900,
      action: 'file_ready',
      label: 'File uploaded',
      mode: 'relay',
      title: spRelay.title,
      space_id: spRelay.id,
      filename: 'Final-Deliverable-Checklist.md',
    },
    {
      id: nextId('act'),
      timestamp: now - 3200,
      action: 'file_ready',
      label: 'Received via blind inbox',
      mode: 'receive',
      title: spReceive.title,
      space_id: spReceive.id,
      filename: 'Field-Notes-Kamakura.txt',
    },
    {
      id: nextId('act'),
      timestamp: now - 7200,
      action: 'space_created',
      label: 'Created send link',
      mode: 'send',
      title: spSend.title,
      space_id: spSend.id,
    },
  )
}

function pushActivity(action: string, label: string, space: SpaceDTO, filename?: string) {
  activityStore.unshift({
    id: nextId('act'),
    timestamp: nowSec(),
    action,
    label,
    mode: space.mode,
    title: space.title || space.mode,
    space_id: space.id,
    filename,
  })
  if (activityStore.length > 60) activityStore.length = 60
}

function computeUsage(): { usage: UserUsage; byMode: StorageByMode; activeSpaces: number; totalFiles: number; trashedSpaces: number; trashedFiles: number; expiringSoon: number } {
  ensureSeeded()
  const now = nowSec()
  let live = 0
  let trashed = 0
  let activeSpaces = 0
  let activeLinks = 0
  let totalFiles = 0
  let trashedSpaces = 0
  let trashedFiles = 0
  let expiringSoon = 0
  const byMode: StorageByMode = { send: 0, receive: 0, relay: 0, trash: 0 }

  for (const sp of spacesStore.values()) {
    recomputeSpace(sp)
    if (sp.trashed_at) {
      trashedSpaces++
      for (const f of sp.files || []) {
        trashed += f.size || 0
        trashedFiles++
      }
      continue
    }
    if (sp.status === 'active') {
      activeSpaces++
      activeLinks += sp.links.filter((l) => !l.revoked && !l.paused).length
      if (sp.expires_at && sp.expires_at - now < 86400 * 2 && sp.expires_at > now) {
        expiringSoon++
      }
    }
    for (const f of sp.files || []) {
      if (f.trashed_at) {
        trashed += f.size || 0
        trashedFiles++
      } else if (f.state !== 'deleted') {
        live += f.size || 0
        totalFiles++
        byMode[sp.mode] += f.size || 0
      }
    }
  }
  byMode.trash = trashed
  const owner = usersStore.get('usr_test_owner')!
  const usage: UserUsage = {
    logical_used_bytes: live + trashed,
    live_bytes: live,
    trashed_bytes: trashed,
    reserved_bytes: 0,
    active_space_count: activeSpaces,
    active_link_count: activeLinks,
    file_count: totalFiles,
    trashed_file_count: trashedFiles,
    over_quota: owner.quota_bytes > 0 && live + trashed > owner.quota_bytes,
  }
  owner.usage = usage
  return { usage, byMode, activeSpaces, totalFiles, trashedSpaces, trashedFiles, expiringSoon }
}

function isAuthed(): boolean {
  try {
    return sessionStorage.getItem(AUTH_SESSION_KEY) === '1'
  } catch {
    return false
  }
}

function setAuthed(val: boolean) {
  try {
    if (val) sessionStorage.setItem(AUTH_SESSION_KEY, '1')
    else sessionStorage.removeItem(AUTH_SESSION_KEY)
  } catch {
    // ignore
  }
}

function buildGuestMeta(space: InternalSpace, link: SpaceLinkDTO): GuestMeta {
  return {
    space_id: space.id,
    mode: space.mode,
    role: link.role,
    bidirectional: space.bidirectional,
    receive_policy: space.receive_policy,
    title: space.title,
    note: space.note,
    status: space.status,
    intake_state: space.intake_state,
    token_paused: link.paused,
    upload_closed: space.intake_state === 'closed',
    upload_paused: space.intake_state === 'paused' || link.paused,
    one_time_state: space.receive_policy === 'one_time' ? (space.one_time_consumed ? 'closed' : 'open') : undefined,
    expires_at: space.expires_at,
    accepting_uploads:
      space.status === 'active' &&
      space.intake_state === 'open' &&
      !link.paused &&
      !link.revoked &&
      (link.role === 'upload' || link.role === 'both') &&
      settingsState.master_mode === 'normal',
    max_file_bytes: space.max_file_bytes,
    max_files: space.max_files,
    max_downloads: space.max_downloads,
    capacity_state: 'available',
    receivable_capacity_tier_bytes: space.max_total_bytes,
    brand_name: settingsState.brand_name,
    brand_subtitle: settingsState.brand_subtitle,
    master_mode: settingsState.master_mode,
  }
}

function findSpaceByToken(token: string): { space: InternalSpace; link: SpaceLinkDTO } | null {
  ensureSeeded()
  for (const sp of spacesStore.values()) {
    if (sp.trashed_at) continue
    for (const l of sp.links) {
      if (l.token === token) return { space: sp, link: l }
    }
  }
  return null
}

export function getDemoFileBlob(fileId: string): { blob: Blob; file: FileDTO } | null {
  ensureSeeded()
  const blob = blobStore.get(fileId)
  const file = fileMetaStore.get(fileId)
  if (!blob || !file) return null
  return { blob, file }
}

export function triggerDemoBlobDownload(fileId: string): boolean {
  const entry = getDemoFileBlob(fileId)
  if (!entry) return false
  entry.file.download_count = (entry.file.download_count || 0) + 1
  const url = URL.createObjectURL(entry.blob)
  const a = document.createElement('a')
  a.href = url
  a.download = entry.file.name
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 10000)
  return true
}

export function getDemoGuestDownloadUrl(spaceId: string, target: string | string[]): string {
  ensureSeeded()
  const space = spacesStore.get(spaceId)
  if (!space) throw new Error('Space not found')
  if (Array.isArray(target)) {
    // In static demo mode, bundle a manifest text or single file cleanly
    if (target.length === 1) {
      return getDemoGuestDownloadUrl(spaceId, target[0])
    }
    const lines = [
      `ShareFUN 2.0 Live Demo — Batch Download (${target.length} files)`,
      `Space: ${space.title || space.id}`,
      '',
      ...target.map((id, i) => {
        const f = fileMetaStore.get(id)
        return `${i + 1}. ${f ? `${f.name} (${f.size} bytes)` : id}`
      }),
      '',
      'Note: Streaming ZIP archives run on the Go backend in self-hosted deployments.',
    ]
    const blob = new Blob([lines.join('\n')], { type: 'text/plain' })
    return URL.createObjectURL(blob)
  }
  const entry = getDemoFileBlob(target)
  if (!entry) throw new Error('File not found')
  entry.file.download_count = (entry.file.download_count || 0) + 1
  return URL.createObjectURL(entry.blob)
}

export function createDemoUploadAdapter(): UploadFactory {
  return (file: File, options: tus.UploadOptions): UploadAdapter => {
    let aborted = false
    let timer: ReturnType<typeof setInterval> | null = null
    let uploaded = 0
    const total = Math.max(1, file.size)
    const uploadId = nextId('upl')
    const url = `/api/v1/tus/${uploadId}`

    return {
      url,
      async findPreviousUploads() {
        return []
      },
      resumeFromPreviousUpload() {
        // no-op
      },
      abort() {
        aborted = true
        if (timer) {
          clearInterval(timer)
          timer = null
        }
      },
      start() {
        ensureSeeded()
        aborted = false
        const meta = (options.metadata || {}) as Record<string, string>
        const spaceId = meta.space_id || ''
        const relPath = meta.rel_path || file.name
        const uploaderName = meta.uploader_name || ''
        const uploaderNote = meta.uploader_note || ''
        const steps = 10
        let step = 0
        timer = setInterval(() => {
          if (aborted) {
            if (timer) clearInterval(timer)
            return
          }
          step++
          uploaded = step >= steps ? file.size : Math.round((total * step) / steps)
          options.onProgress?.(uploaded, file.size)
          if (step >= steps) {
            if (timer) clearInterval(timer)
            timer = null
            options.onChunkComplete?.(file.size, file.size, file.size)
            setTimeout(() => {
              if (aborted) return
              const space = spacesStore.get(spaceId)
              if (space) {
                const now = nowSec()
                const fid = nextId('fil')
                const dto: FileDTO = {
                  file_id: fid,
                  space_id: space.id,
                  space_mode: space.mode,
                  space_title: space.title,
                  name: file.name,
                  rel_path: relPath,
                  mime_type: file.type || 'application/octet-stream',
                  declared_size: file.size,
                  size: file.size,
                  uploaded_bytes: file.size,
                  state: 'ready',
                  uploader_name: uploaderName,
                  uploader_note: uploaderNote,
                  download_count: 0,
                  created_at: now,
                  committed_at: now,
                  trashed_at: null,
                }
                blobStore.set(fid, file)
                fileMetaStore.set(fid, dto)
                if (!space.files) space.files = []
                space.files.unshift(dto)
                space.updated_at = now
                recomputeSpace(space)
                pushActivity('file_ready', 'Uploaded in demo', space, file.name)
                // Track in guest session if applicable
                const headers = (options.headers || {}) as Record<string, string>
                const gsToken = headers['X-ShareFun-Guest-Session']
                if (gsToken && guestSessions.has(gsToken)) {
                  guestSessions.get(gsToken)!.myFileIds.add(fid)
                }
              }
              options.onSuccess?.({ lastResponse: {} as never })
            }, 180)
          }
        }, 65)
      },
    }
  }
}

export const demoApi = {
  publicInfo: async () => {
    ensureSeeded()
    return {
      brand_name: settingsState.brand_name,
      brand_subtitle: settingsState.brand_subtitle,
      default_theme: settingsState.default_theme,
      master_mode: settingsState.master_mode,
      setup_required: false,
      version: '2.0.0-preview',
    }
  },

  setupStatus: async () => ({
    setup_required: false,
    requires_setup_token: false,
    is_https: true,
  }),

  setupInit: async (body: { username: string; password: string; setup_token?: string }) => {
    ensureSeeded()
    setAuthed(true)
    return {
      user_id: 'usr_test_owner',
      username: body.username || 'test',
      role: 'owner',
      csrf_token: 'demo_csrf_token',
      totp_enabled: false,
    }
  },

  authMe: async (): Promise<AuthMe> => {
    ensureSeeded()
    if (!isAuthed()) {
      return {
        authenticated: false,
        setup_required: false,
        is_https: true,
      }
    }
    const owner = usersStore.get('usr_test_owner')!
    const { usage } = computeUsage()
    return {
      authenticated: true,
      setup_required: false,
      user_id: owner.id,
      username: owner.username,
      role: 'owner',
      status: 'active',
      csrf_token: 'demo_csrf_token',
      totp_enabled: owner.totp_enabled,
      is_https: true,
      capabilities: clone(owner.capabilities),
      limits: {
        quota_bytes: owner.quota_bytes,
        max_file_bytes: owner.max_file_bytes,
        max_expiry_seconds: owner.max_expiry_seconds,
        effective_max_file_bytes: owner.max_file_bytes,
        effective_max_expiry_seconds: owner.max_expiry_seconds,
        expires_at: null,
      },
      usage,
    }
  },

  login: async (username: string, password: string) => {
    ensureSeeded()
    if (username.trim().toLowerCase() === 'test' && password === 'test') {
      setAuthed(true)
      return {
        user_id: 'usr_test_owner',
        username: 'test',
        role: 'owner',
        requires_2fa: false,
        csrf_token: 'demo_csrf_token',
        totp_enabled: false,
        is_https: true,
      }
    }
    throw new DemoApiError(401, 'INVALID_CREDENTIALS', 'Demo account is test / test')
  },

  verify2FA: async (_code: string) => ({
    user_id: 'usr_test_owner',
    username: 'test',
    role: 'owner',
    csrf_token: 'demo_csrf_token',
    totp_enabled: false,
  }),

  logout: async () => {
    setAuthed(false)
  },

  changePassword: async (_cur: string, _next: string) => ({ ok: true }),
  enroll2FA: async () => ({
    secret: 'DEMO2FASECRETKEY2026',
    uri: 'otpauth://totp/ShareFUN:test?secret=DEMO2FASECRETKEY2026&issuer=ShareFUN',
  }),
  confirm2FA: async (_code: string) => {
    const owner = usersStore.get('usr_test_owner')!
    owner.totp_enabled = true
    return { totp_enabled: true }
  },
  disable2FA: async () => {
    const owner = usersStore.get('usr_test_owner')!
    owner.totp_enabled = false
    return { totp_enabled: false }
  },

  myUsage: async () => {
    ensureSeeded()
    const owner = usersStore.get('usr_test_owner')!
    const { usage } = computeUsage()
    return {
      quota_bytes: owner.quota_bytes,
      max_file_bytes: owner.max_file_bytes,
      max_expiry_seconds: owner.max_expiry_seconds,
      effective_max_file_bytes: owner.max_file_bytes,
      effective_max_expiry_seconds: owner.max_expiry_seconds,
      expires_at: null,
      usage,
    }
  },

  listMySessions: async () => {
    ensureSeeded()
    return { items: clone(sessionsStore) }
  },

  revokeMySession: async (id: string) => {
    const idx = sessionsStore.findIndex((s) => s.id === id)
    if (idx >= 0) sessionsStore.splice(idx, 1)
    return { ok: true, revoked_current: id === 'sess_current' }
  },

  revokeAllMySessions: async (keepCurrent = true) => {
    const before = sessionsStore.length
    for (let i = sessionsStore.length - 1; i >= 0; i--) {
      if (!keepCurrent || !sessionsStore[i].current) sessionsStore.splice(i, 1)
    }
    return { ok: true, revoked_count: before - sessionsStore.length }
  },

  publicGetInvite: async (token: string): Promise<InvitePreview> => {
    ensureSeeded()
    const inv = invitesStore.get(token)
    if (!inv || inv.consumed) throw new DemoApiError(404, 'INVITE_NOT_FOUND', 'Invite not found')
    const u = usersStore.get(inv.user_id)!
    return {
      purpose: inv.purpose,
      brand_name: settingsState.brand_name,
      username: inv.username,
      quota_bytes: u.quota_bytes,
      totp_enabled: u.totp_enabled,
      expires_at: inv.expires_at,
      is_https: true,
      capabilities: clone(u.capabilities),
    }
  },

  publicConsumeInvite: async (token: string, _password: string) => {
    ensureSeeded()
    const inv = invitesStore.get(token)
    if (!inv || inv.consumed) throw new DemoApiError(404, 'INVITE_NOT_FOUND', 'Invite not found')
    inv.consumed = true
    const u = usersStore.get(inv.user_id)!
    u.status = 'active'
    u.effective_status = 'active'
    u.pending_invite = null
    setAuthed(true)
    return {
      ok: true,
      user_id: u.id,
      username: u.username,
      role: u.role,
      requires_2fa: false,
      totp_enabled: u.totp_enabled,
      csrf_token: 'demo_csrf_token',
    }
  },

  adminListUsers: async (params?: { q?: string; status?: string }) => {
    ensureSeeded()
    computeUsage()
    let items = Array.from(usersStore.values())
    if (params?.q) {
      const q = params.q.toLowerCase()
      items = items.filter((u) => u.username.toLowerCase().includes(q))
    }
    if (params?.status && params.status !== 'all') {
      items = items.filter((u) => u.effective_status === params.status)
    }
    return { items: clone(items), total: items.length, next_cursor: '', has_more: false }
  },

  adminCreateUser: async (body: {
    username: string
    quota_bytes?: number
    can_send?: boolean
    can_receive?: boolean
    can_relay?: boolean
    can_permanent_receive?: boolean
    max_file_bytes?: number
    max_expiry_seconds?: number
    expires_at?: number | null
    invite_ttl_seconds?: number
  }) => {
    ensureSeeded()
    const now = nowSec()
    const id = nextId('usr')
    const tok = nextId('inv')
    const invExp = now + (body.invite_ttl_seconds || 86400 * 3)
    const user: UserDTO = {
      id,
      username: body.username.trim(),
      role: 'member',
      status: 'pending',
      effective_status: 'pending',
      capabilities: {
        can_send: body.can_send ?? true,
        can_receive: body.can_receive ?? true,
        can_relay: body.can_relay ?? false,
        can_permanent_receive: body.can_permanent_receive ?? false,
      },
      quota_bytes: body.quota_bytes ?? 10 * GiB,
      max_file_bytes: body.max_file_bytes ?? 0,
      max_expiry_seconds: body.max_expiry_seconds ?? 0,
      expires_at: body.expires_at ?? null,
      totp_enabled: false,
      usage: {
        logical_used_bytes: 0,
        live_bytes: 0,
        trashed_bytes: 0,
        reserved_bytes: 0,
        active_space_count: 0,
        active_link_count: 0,
        file_count: 0,
        trashed_file_count: 0,
        over_quota: false,
      },
      active_session_count: 0,
      pending_invite: { id: tok, purpose: 'activate', expires_at: invExp },
      created_at: now,
      updated_at: now,
    }
    const invite: InternalInvite = {
      id: tok,
      purpose: 'activate',
      token: tok,
      path: `/invite/${tok}`,
      url: makeInviteUrl(tok),
      expires_at: invExp,
      user_id: id,
      username: user.username,
    }
    usersStore.set(id, user)
    invitesStore.set(tok, invite)
    return { user: clone(user), invite: clone(invite) }
  },

  adminPatchUser: async (id: string, body: Record<string, unknown>) => {
    ensureSeeded()
    const u = usersStore.get(id)
    if (!u) throw new DemoApiError(404, 'USER_NOT_FOUND', 'User not found')
    if (typeof body.quota_bytes === 'number') u.quota_bytes = body.quota_bytes
    if (typeof body.can_send === 'boolean') u.capabilities.can_send = body.can_send
    if (typeof body.can_receive === 'boolean') u.capabilities.can_receive = body.can_receive
    if (typeof body.can_relay === 'boolean') u.capabilities.can_relay = body.can_relay
    if (typeof body.can_permanent_receive === 'boolean') u.capabilities.can_permanent_receive = body.can_permanent_receive
    if (typeof body.max_file_bytes === 'number') u.max_file_bytes = body.max_file_bytes
    if (typeof body.max_expiry_seconds === 'number') u.max_expiry_seconds = body.max_expiry_seconds
    if (body.clear_expires_at) u.expires_at = null
    else if (typeof body.expires_at === 'number') u.expires_at = body.expires_at
    u.updated_at = nowSec()
    return { user: clone(u) }
  },

  adminUserImpact: async (id: string): Promise<UserImpactDTO> => {
    ensureSeeded()
    const u = usersStore.get(id)
    if (!u) throw new DemoApiError(404, 'USER_NOT_FOUND', 'User not found')
    return {
      user_id: u.id,
      username: u.username,
      active_transfers: 0,
      active_upload_sessions: 0,
      active_links: u.usage.active_link_count,
      active_spaces: u.usage.active_space_count,
      active_sessions: u.active_session_count,
      pending_invites: u.pending_invite ? 1 : 0,
      logical_used_bytes: u.usage.logical_used_bytes,
      reserved_bytes: 0,
      file_count: u.usage.file_count,
    }
  },

  adminSuspendUser: async (id: string) => {
    ensureSeeded()
    const u = usersStore.get(id)
    if (!u) throw new DemoApiError(404, 'USER_NOT_FOUND', 'User not found')
    const already = u.status === 'suspended'
    u.status = 'suspended'
    u.effective_status = 'suspended'
    u.suspended_at = nowSec()
    u.active_session_count = 0
    return { user: clone(u), already_suspended: already, revoked_sessions: 1, revoked_links: 0, aborted_transfers: 0 }
  },

  adminActivateUser: async (id: string) => {
    ensureSeeded()
    const u = usersStore.get(id)
    if (!u) throw new DemoApiError(404, 'USER_NOT_FOUND', 'User not found')
    u.status = 'active'
    u.effective_status = 'active'
    u.suspended_at = null
    return { user: clone(u), invite: null }
  },

  adminReissueInvite: async (id: string, ttl = 86400 * 3) => {
    ensureSeeded()
    const u = usersStore.get(id)
    if (!u) throw new DemoApiError(404, 'USER_NOT_FOUND', 'User not found')
    const tok = nextId('inv')
    const inv: InternalInvite = {
      id: tok,
      purpose: 'activate',
      token: tok,
      path: `/invite/${tok}`,
      url: makeInviteUrl(tok),
      expires_at: nowSec() + ttl,
      user_id: id,
      username: u.username,
    }
    invitesStore.set(tok, inv)
    u.pending_invite = { id: tok, purpose: 'activate', expires_at: inv.expires_at }
    return { invite: clone(inv) }
  },

  adminResetUserLogin: async (id: string, ttl = 86400) => {
    ensureSeeded()
    const u = usersStore.get(id)
    if (!u) throw new DemoApiError(404, 'USER_NOT_FOUND', 'User not found')
    const tok = nextId('rst')
    const inv: InternalInvite = {
      id: tok,
      purpose: 'reset_password',
      token: tok,
      path: `/invite/${tok}`,
      url: makeInviteUrl(tok),
      expires_at: nowSec() + ttl,
      user_id: id,
      username: u.username,
    }
    invitesStore.set(tok, inv)
    return { invite: clone(inv), revoked_sessions: u.active_session_count, totp_enabled: u.totp_enabled }
  },

  adminRevokeUserSessions: async (id: string) => {
    ensureSeeded()
    const u = usersStore.get(id)
    const count = u?.active_session_count || 0
    if (u) u.active_session_count = 0
    return { ok: true, revoked_sessions: count }
  },

  adminActivity: async (spaceId?: string, limit = 40) => {
    ensureSeeded()
    const events = spaceId ? activityStore.filter((e) => e.space_id === spaceId) : activityStore
    return { events: clone(events.slice(0, limit)) }
  },

  adminStats: async () => {
    const { usage, byMode, activeSpaces, totalFiles, trashedSpaces, trashedFiles, expiringSoon } = computeUsage()
    const disk: DiskStats = {
      total_bytes: 500 * GiB,
      avail_bytes: 412 * GiB,
      effective_avail_bytes: 402 * GiB,
      used_by_sharefun_bytes: usage.logical_used_bytes,
      logical_bytes: usage.live_bytes,
      trashed_bytes: usage.trashed_bytes,
      deleting_bytes: 0,
      reserved_bytes: 0,
      safety_floor_bytes: 10 * GiB,
      low_disk_warning: false,
      hard_watermark_hit: false,
    }
    return {
      role: 'owner',
      quota_bytes: 100 * GiB,
      usage,
      storage_by_mode: byMode,
      disk,
      active_spaces: activeSpaces,
      total_files: totalFiles,
      expiring_soon: expiringSoon,
      trashed_spaces: trashedSpaces,
      trashed_files: trashedFiles,
      active_transfers: 0,
      settings: clone(settingsState),
    }
  },

  adminListSpaces: async (params?: {
    mode?: string
    status?: string
    expiring?: boolean
    trashed?: boolean
    fixed_inbox?: boolean
    q?: string
  }) => {
    ensureSeeded()
    const now = nowSec()
    let list = Array.from(spacesStore.values()).map((sp) => {
      recomputeSpace(sp)
      return sp
    })
    if (params?.trashed) {
      list = list.filter((s) => !!s.trashed_at)
    } else {
      list = list.filter((s) => !s.trashed_at)
    }
    if (params?.mode && params.mode !== 'all') list = list.filter((s) => s.mode === params.mode)
    if (params?.status && params.status !== 'all') list = list.filter((s) => s.status === params.status)
    if (params?.fixed_inbox) list = list.filter((s) => s.mode === 'receive' && s.receive_policy === 'permanent')
    if (params?.expiring) list = list.filter((s) => s.expires_at && s.expires_at - now < 86400 * 2 && s.expires_at > now)
    if (params?.q) {
      const q = params.q.toLowerCase()
      list = list.filter(
        (s) =>
          s.title.toLowerCase().includes(q) ||
          s.note.toLowerCase().includes(q) ||
          (s.files || []).some((f) => f.name.toLowerCase().includes(q)),
      )
    }
    list.sort((a, b) => b.updated_at - a.updated_at)
    return { spaces: clone(list), next_cursor: '', has_more: false }
  },

  adminCreateSpace: async (body: {
    mode: TransferMode
    bidirectional?: boolean
    receive_policy?: ReceivePolicy
    retention_policy?: RetentionPolicy
    title?: string
    note?: string
    passcode?: string
    expires_in_seconds?: number
    max_total_bytes?: number
    max_file_bytes?: number
    max_files?: number
    max_downloads?: number
  }) => {
    ensureSeeded()
    const now = nowSec()
    const id = nextId('sp')
    const links: SpaceLinkDTO[] = []
    if (body.mode === 'send') {
      const tok = nextId('s')
      links.push({
        id: nextId('tok'),
        role: 'download',
        prefix: 's',
        token: tok,
        path: `/s/${tok}`,
        url: makeLinkUrl('s', tok),
        revoked: false,
        paused: false,
      })
    } else if (body.mode === 'receive') {
      const tok = nextId('r')
      links.push({
        id: nextId('tok'),
        role: 'upload',
        prefix: 'r',
        token: tok,
        path: `/r/${tok}`,
        url: makeLinkUrl('r', tok),
        revoked: false,
        paused: false,
      })
    } else if (body.bidirectional) {
      const tok = nextId('x')
      links.push({
        id: nextId('tok'),
        role: 'both',
        prefix: 'x',
        token: tok,
        path: `/x/${tok}`,
        url: makeLinkUrl('x', tok),
        revoked: false,
        paused: false,
      })
    } else {
      const tokA = nextId('u')
      const tokB = nextId('d')
      links.push(
        {
          id: nextId('tok'),
          role: 'upload',
          prefix: 'u',
          token: tokA,
          path: `/u/${tokA}`,
          url: makeLinkUrl('u', tokA),
          revoked: false,
          paused: false,
        },
        {
          id: nextId('tok'),
          role: 'download',
          prefix: 'd',
          token: tokB,
          path: `/d/${tokB}`,
          url: makeLinkUrl('d', tokB),
          revoked: false,
          paused: false,
        },
      )
    }

    const expSec = body.expires_in_seconds
    const expiresAt =
      body.receive_policy === 'permanent'
        ? null
        : expSec === 0
          ? null
          : now + (expSec || settingsState.default_expiry_seconds)

    const sp: InternalSpace = {
      id,
      mode: body.mode,
      bidirectional: !!body.bidirectional,
      receive_policy: body.receive_policy || 'multi',
      retention_policy: body.retention_policy || 'retain',
      title: body.title || '',
      note: body.note || '',
      passcode: body.passcode || '',
      has_passcode: !!body.passcode,
      max_total_bytes: body.max_total_bytes || 50 * GiB,
      max_file_bytes: body.max_file_bytes || 20 * GiB,
      max_files: body.max_files || 200,
      max_downloads: body.max_downloads || 0,
      used_bytes: 0,
      reserved_bytes: 0,
      file_count: 0,
      one_time_consumed: false,
      status: 'active',
      intake_state: 'open',
      expires_at: expiresAt,
      created_at: now,
      updated_at: now,
      links,
      files: [],
    }
    recomputeSpace(sp)
    spacesStore.set(id, sp)
    pushActivity('space_created', `Created ${body.mode} space`, sp)
    return clone(sp)
  },

  adminGetSpace: async (id: string) => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    recomputeSpace(sp)
    return clone(sp)
  },

  adminGetSpaceLinks: async (id: string) => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    recomputeSpace(sp)
    return { links: clone(sp.links) }
  },

  adminBidirectionalPreview: async (id: string): Promise<BidirectionalPreview> => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    return {
      space_id: sp.id,
      current_bidirectional: sp.bidirectional,
      target_bidirectional: !sp.bidirectional,
      active_links: sp.links.filter((l) => !l.revoked).length,
      active_sessions: 0,
      existing_files: sp.file_count,
      summary: sp.bidirectional
        ? 'Switching to split A/B links will replace the shared link with separate upload and download links.'
        : 'Enabling bidirectional mode will issue a single shared upload/download link.',
    }
  },

  adminPatchSpace: async (id: string, body: Record<string, unknown>) => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    if (typeof body.title === 'string') sp.title = body.title
    if (typeof body.note === 'string') sp.note = body.note
    if (typeof body.status === 'string') sp.status = body.status as SpaceDTO['status']
    if (typeof body.intake_state === 'string') sp.intake_state = body.intake_state as SpaceDTO['intake_state']
    if (typeof body.passcode === 'string') {
      sp.passcode = body.passcode
      sp.has_passcode = !!body.passcode
    }
    if (typeof body.expires_in_seconds === 'number') {
      sp.expires_at = body.expires_in_seconds > 0 ? nowSec() + body.expires_in_seconds : null
    }
    if (typeof body.bidirectional === 'boolean' && body.bidirectional !== sp.bidirectional) {
      sp.bidirectional = body.bidirectional
      if (sp.bidirectional) {
        const tok = nextId('x')
        sp.links = [
          { id: nextId('tok'), role: 'both', prefix: 'x', token: tok, path: `/x/${tok}`, url: makeLinkUrl('x', tok), revoked: false, paused: false },
        ]
      } else {
        const tokA = nextId('u')
        const tokB = nextId('d')
        sp.links = [
          { id: nextId('tok'), role: 'upload', prefix: 'u', token: tokA, path: `/u/${tokA}`, url: makeLinkUrl('u', tokA), revoked: false, paused: false },
          { id: nextId('tok'), role: 'download', prefix: 'd', token: tokB, path: `/d/${tokB}`, url: makeLinkUrl('d', tokB), revoked: false, paused: false },
        ]
      }
    }
    sp.updated_at = nowSec()
    recomputeSpace(sp)
    return clone(sp)
  },

  adminPatchToken: async (spaceId: string, tokenId: string, action: 'pause' | 'resume' | 'revoke') => {
    ensureSeeded()
    const sp = spacesStore.get(spaceId)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    const link = sp.links.find((l) => l.id === tokenId)
    if (!link) throw new DemoApiError(404, 'TOKEN_NOT_FOUND', 'Link not found')
    if (action === 'pause') {
      link.paused = true
      link.paused_at = nowSec()
    } else if (action === 'resume') {
      link.paused = false
      link.paused_at = null
    } else if (action === 'revoke') {
      link.revoked = true
      link.revoked_at = nowSec()
    }
    sp.updated_at = nowSec()
    recomputeSpace(sp)
    return clone(sp)
  },

  adminRotateToken: async (spaceId: string, tokenId: string) => {
    ensureSeeded()
    const sp = spacesStore.get(spaceId)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    const link = sp.links.find((l) => l.id === tokenId)
    if (!link) throw new DemoApiError(404, 'TOKEN_NOT_FOUND', 'Link not found')
    const tok = nextId(link.prefix)
    link.token = tok
    link.path = `/${link.prefix}/${tok}`
    link.url = makeLinkUrl(link.prefix, tok)
    link.revoked = false
    link.paused = false
    sp.updated_at = nowSec()
    recomputeSpace(sp)
    return clone(sp)
  },

  adminReopenSpace: async (id: string) => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    sp.status = 'active'
    sp.intake_state = 'open'
    sp.one_time_consumed = false
    sp.updated_at = nowSec()
    return clone(sp)
  },

  adminDeleteSpace: async (id: string, permanent = false) => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) return { ok: true }
    if (permanent) {
      for (const f of sp.files || []) {
        blobStore.delete(f.file_id)
        fileMetaStore.delete(f.file_id)
      }
      spacesStore.delete(id)
      return { ok: true, permanent: true }
    }
    sp.trashed_at = nowSec()
    return { ok: true, trashed: true }
  },

  adminRestoreSpace: async (id: string) => {
    ensureSeeded()
    const sp = spacesStore.get(id)
    if (!sp) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    sp.trashed_at = null
    for (const f of sp.files || []) f.trashed_at = null
    recomputeSpace(sp)
    return clone(sp)
  },

  adminForwardSpace: async (id: string) => {
    ensureSeeded()
    const src = spacesStore.get(id)
    if (!src) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    const dst = await demoApi.adminCreateSpace({
      mode: 'send',
      title: `${src.title || 'Forwarded'} (Copy)`,
      note: src.note,
    })
    const target = spacesStore.get(dst.id)!
    for (const f of (src.files || []).filter((x) => !x.trashed_at)) {
      const b = blobStore.get(f.file_id)
      if (b) addSeedFile(target, f.name, b, f.uploader_name, f.uploader_note)
    }
    return clone(target)
  },

  adminDeleteFile: async (spaceId: string, fileId: string, permanent = false) => {
    ensureSeeded()
    const sp = spacesStore.get(spaceId)
    if (!sp) return { ok: true }
    const idx = (sp.files || []).findIndex((f) => f.file_id === fileId)
    if (idx < 0) return { ok: true }
    if (permanent) {
      sp.files!.splice(idx, 1)
      blobStore.delete(fileId)
      fileMetaStore.delete(fileId)
      recomputeSpace(sp)
      return { ok: true, permanent: true }
    }
    sp.files![idx].trashed_at = nowSec()
    recomputeSpace(sp)
    return { ok: true, trashed: true }
  },

  adminRestoreFile: async (spaceId: string, fileId: string) => {
    ensureSeeded()
    const sp = spacesStore.get(spaceId)
    const f = sp?.files?.find((x) => x.file_id === fileId)
    if (f) f.trashed_at = null
    if (sp) recomputeSpace(sp)
    return { ok: true }
  },

  adminEmptyTrash: async () => {
    ensureSeeded()
    let purgedSpaces = 0
    let purgedFiles = 0
    for (const [id, sp] of Array.from(spacesStore.entries())) {
      if (sp.trashed_at) {
        purgedSpaces++
        for (const f of sp.files || []) {
          purgedFiles++
          blobStore.delete(f.file_id)
          fileMetaStore.delete(f.file_id)
        }
        spacesStore.delete(id)
      } else if (sp.files) {
        const keep: FileDTO[] = []
        for (const f of sp.files) {
          if (f.trashed_at) {
            purgedFiles++
            blobStore.delete(f.file_id)
            fileMetaStore.delete(f.file_id)
          } else {
            keep.push(f)
          }
        }
        sp.files = keep
        recomputeSpace(sp)
      }
    }
    return { ok: true, purged_files: purgedFiles, purged_spaces: purgedSpaces }
  },

  adminCreateZipManifest: async (_spaceId: string, fileIds: string[]) => ({
    manifest_id: nextId('zip'),
    expires_at: nowSec() + 600,
    count: fileIds.length,
  }),

  adminListFiles: async (params?: { mode?: string; trashed?: boolean; q?: string }) => {
    ensureSeeded()
    let out: FileDTO[] = []
    for (const sp of spacesStore.values()) {
      for (const f of sp.files || []) {
        const isTrashed = !!(sp.trashed_at || f.trashed_at)
        if (params?.trashed ? !isTrashed : isTrashed) continue
        if (params?.mode && params.mode !== 'all' && sp.mode !== params.mode) continue
        if (params?.q && !f.name.toLowerCase().includes(params.q.toLowerCase())) continue
        out.push({ ...f, space_mode: sp.mode, space_title: sp.title })
      }
    }
    out.sort((a, b) => b.created_at - a.created_at)
    return { files: clone(out), next_cursor: '', has_more: false }
  },

  adminTransfers: async (): Promise<{ transfers: LiveTransfer[] }> => ({ transfers: [] }),
  adminAbortTransfer: async (_id: string) => ({ ok: true }),

  adminGetSettings: async () => {
    ensureSeeded()
    return clone(settingsState)
  },

  adminPatchSettings: async (body: Partial<RuntimeSettings>) => {
    ensureSeeded()
    settingsState = { ...settingsState, ...body }
    return clone(settingsState)
  },

  adminCleanup: async (): Promise<GCReport> => ({
    expired_spaces: 0,
    purged_files: 0,
    purged_staging: 0,
    purged_blobs: 0,
    freed_bytes: 0,
  } as unknown as GCReport),

  adminBackup: async () => ({
    filename: `sharefun-demo-backup-${nowSec()}.db`,
    path: '/demo/backups/',
    size: 24576,
    scope: 'metadata',
  }),

  // Guest APIs
  guestUnlock: async (token: string, passcode?: string, existing_session_token?: string): Promise<GuestUnlockResponse> => {
    const found = findSpaceByToken(token)
    if (!found) throw new DemoApiError(404, 'LINK_NOT_FOUND', 'Link not found')
    const { space, link } = found
    if (link.revoked || space.status === 'revoked') {
      throw new DemoApiError(410, 'LINK_REVOKED', 'Link has been revoked')
    }
    if (space.expires_at && space.expires_at < nowSec()) {
      throw new DemoApiError(410, 'LINK_EXPIRED', 'Link has expired')
    }
    if (space.passcode && space.passcode !== (passcode || '')) {
      throw new DemoApiError(401, passcode ? 'INVALID_PASSCODE' : 'PASSCODE_REQUIRED', 'Passcode required')
    }
    const sid = existing_session_token && guestSessions.has(existing_session_token)
      ? existing_session_token
      : nextId('gsess')
    if (!guestSessions.has(sid)) {
      guestSessions.set(sid, {
        spaceId: space.id,
        role: link.role,
        tokenId: link.id,
        uploaderName: '',
        uploaderNote: '',
        myFileIds: new Set(),
      })
    }
    return {
      space_id: space.id,
      session_id: sid,
      session_token: sid,
      role: link.role,
      mode: space.mode,
      bidirectional: space.bidirectional,
      meta: buildGuestMeta(space, link),
    }
  },

  guestMeta: async (spaceId: string, sessionToken: string, role?: TokenRole): Promise<GuestMeta> => {
    ensureSeeded()
    const space = spacesStore.get(spaceId)
    if (!space) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    const gs = guestSessions.get(sessionToken)
    const link = space.links.find((l) => l.id === gs?.tokenId) || space.links.find((l) => !role || l.role === role) || space.links[0]
    if (!link || link.revoked) throw new DemoApiError(410, 'LINK_REVOKED', 'Link revoked')
    return buildGuestMeta(space, link)
  },

  guestListFiles: async (spaceId: string, sessionToken: string) => {
    ensureSeeded()
    const space = spacesStore.get(spaceId)
    const gs = guestSessions.get(sessionToken)
    if (!space) throw new DemoApiError(404, 'SPACE_NOT_FOUND', 'Space not found')
    if (gs?.role === 'upload') throw new DemoApiError(403, 'FORBIDDEN', 'Blind upload link cannot list files')
    return { files: clone((space.files || []).filter((f) => !f.trashed_at && f.state === 'ready')) }
  },

  guestMyUploads: async (spaceId: string, sessionToken: string) => {
    ensureSeeded()
    const space = spacesStore.get(spaceId)
    const gs = guestSessions.get(sessionToken)
    if (!space || !gs) return { files: [] }
    return { files: clone((space.files || []).filter((f) => !f.trashed_at && gs.myFileIds.has(f.file_id))) }
  },

  guestAbortUpload: async (_spaceId: string, _uploadId: string, _sessionToken: string) => ({ ok: true }),

  guestDeleteFile: async (spaceId: string, fileId: string, sessionToken: string) => {
    ensureSeeded()
    const gs = guestSessions.get(sessionToken)
    if (!gs || !gs.myFileIds.has(fileId)) throw new DemoApiError(403, 'FORBIDDEN', 'Cannot delete file')
    return demoApi.adminDeleteFile(spaceId, fileId, true)
  },

  guestUpdateNote: async (_spaceId: string, sessionToken: string, uploader_name: string, uploader_note: string) => {
    const gs = guestSessions.get(sessionToken)
    if (gs) {
      gs.uploaderName = uploader_name
      gs.uploaderNote = uploader_note
    }
    return { ok: true, uploader_name, uploader_note }
  },

  guestCompleteBatch: async (_spaceId: string, _sessionToken: string) => ({ ok: true }),

  guestCreateZipManifest: async (_spaceId: string, _sessionToken: string, fileIds: string[]) => ({
    manifest_id: nextId('gzip'),
    expires_at: nowSec() + 600,
    count: fileIds.length,
  }),
}
