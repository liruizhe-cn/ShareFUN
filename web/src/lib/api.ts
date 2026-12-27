import { demoApi, IS_DEMO_MODE } from './demoBackend'
import type {
  AuthMe,
  ActivityEvent,
  StorageByMode,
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
  TokenRole,
  TransferMode,
  UserDTO,
  UserImpactDTO,
  UserSessionDTO,
  UserUsage,
} from '../types'

export class ApiError extends Error {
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

let csrfToken = ''

export function setCSRFToken(token: string | undefined) {
  csrfToken = token || ''
}

export function getCSRFToken(): string {
  return csrfToken
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers || {})
  if (!headers.has('Content-Type') && init.body && typeof init.body === 'string') {
    headers.set('Content-Type', 'application/json')
  }
  const method = (init.method || 'GET').toUpperCase()
  if (method !== 'GET' && method !== 'HEAD' && csrfToken && !headers.has('X-CSRF-Token')) {
    headers.set('X-CSRF-Token', csrfToken)
  }

  const res = await fetch(path, {
    credentials: 'same-origin',
    ...init,
    headers,
  })
  const text = await res.text()
  let json: Record<string, unknown> = {}
  if (text) {
    try {
      json = JSON.parse(text)
    } catch {
      json = { message: text }
    }
  }
  if (!res.ok) {
    throw new ApiError(
      res.status,
      String(json.error || `HTTP_${res.status}`),
      String(json.message || res.statusText || ''),
      json,
    )
  }
  return json as T
}

const realApi = {
  publicInfo: () =>
    request<{
      brand_name: string
      brand_subtitle: string
      default_theme: 'system' | 'light' | 'dark'
      master_mode: string
      setup_required: boolean
      version: string
    }>('/api/v1/public/info'),

  setupStatus: () =>
    request<{ setup_required: boolean; requires_setup_token: boolean; is_https: boolean }>(
      '/api/v1/setup/status',
    ),

  setupInit: (body: { username: string; password: string; setup_token?: string }) =>
    request<{ user_id: string; username: string; role: string; csrf_token: string; totp_enabled: boolean }>(
      '/api/v1/setup/init',
      {
        method: 'POST',
        body: JSON.stringify(body),
      },
    ),

  authMe: async () => {
    const res = await request<AuthMe>('/api/v1/auth/me')
    if (res.csrf_token) setCSRFToken(res.csrf_token)
    else if (!res.authenticated) setCSRFToken('')
    return res
  },

  login: async (username: string, password: string) => {
    const res = await request<{
      user_id: string
      username: string
      role: string
      requires_2fa: boolean
      csrf_token: string
      totp_enabled: boolean
      is_https: boolean
    }>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    })
    if (res.csrf_token) setCSRFToken(res.csrf_token)
    return res
  },

  verify2FA: async (code: string) => {
    const res = await request<{
      user_id: string
      username: string
      role: string
      csrf_token: string
      totp_enabled: boolean
    }>('/api/v1/auth/2fa/verify', {
      method: 'POST',
      body: JSON.stringify({ code }),
    })
    if (res.csrf_token) setCSRFToken(res.csrf_token)
    return res
  },

  logout: async () => {
    await request('/api/v1/auth/logout', { method: 'POST' })
    setCSRFToken('')
  },

  changePassword: (current_password: string, new_password: string) =>
    request('/api/v1/auth/password', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),

  enroll2FA: () => request<{ secret: string; uri: string }>('/api/v1/auth/2fa/enroll', { method: 'POST' }),
  confirm2FA: (code: string) =>
    request<{ totp_enabled: boolean }>('/api/v1/auth/2fa/confirm', {
      method: 'POST',
      body: JSON.stringify({ code }),
    }),
  disable2FA: (current_password?: string) =>
    request<{ totp_enabled: boolean }>('/api/v1/auth/2fa/disable', {
      method: 'POST',
      body: current_password ? JSON.stringify({ current_password }) : undefined,
    }),

  myUsage: () =>
    request<{
      quota_bytes: number
      max_file_bytes: number
      max_expiry_seconds: number
      effective_max_file_bytes: number
      effective_max_expiry_seconds: number
      expires_at?: number | null
      usage: UserUsage
    }>('/api/v1/me/usage'),

  listMySessions: () => request<{ items: UserSessionDTO[] }>('/api/v1/auth/sessions'),
  revokeMySession: (id: string) =>
    request<{ ok: boolean; revoked_current: boolean }>(`/api/v1/auth/sessions/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  revokeAllMySessions: (keepCurrent = true) =>
    request<{ ok: boolean; revoked_count: number }>(
      `/api/v1/auth/sessions${keepCurrent ? '?keep_current=1' : ''}`,
      {
        method: 'DELETE',
      },
    ),

  // Public Invite / Password Reset Redemption
  publicGetInvite: (token: string) => request<InvitePreview>(`/api/v1/invite/${encodeURIComponent(token)}`),
  publicConsumeInvite: async (token: string, password: string) => {
    const res = await request<{
      ok: boolean
      user_id: string
      username: string
      role: string
      requires_2fa: boolean
      totp_enabled: boolean
      csrf_token: string
    }>(`/api/v1/invite/${encodeURIComponent(token)}`, {
      method: 'POST',
      body: JSON.stringify({ password }),
    })
    if (res.csrf_token) setCSRFToken(res.csrf_token)
    return res
  },

  // Owner-only Member Management
  adminListUsers: (params?: { q?: string; status?: string; limit?: number; cursor?: string }) => {
    const sp = new URLSearchParams()
    if (params?.q) sp.set('q', params.q)
    if (params?.status && params.status !== 'all') sp.set('status', params.status)
    if (params?.limit) sp.set('limit', String(params.limit))
    if (params?.cursor) sp.set('cursor', params.cursor)
    const qs = sp.toString()
    return request<{ items: UserDTO[]; total: number; next_cursor: string; has_more: boolean }>(
      `/api/v1/admin/users${qs ? `?${qs}` : ''}`,
    )
  },

  adminCreateUser: (body: {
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
  }) =>
    request<{ user: UserDTO; invite: InviteDTO }>('/api/v1/admin/users', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  adminPatchUser: (
    id: string,
    body: {
      quota_bytes?: number
      can_send?: boolean
      can_receive?: boolean
      can_relay?: boolean
      can_permanent_receive?: boolean
      max_file_bytes?: number
      max_expiry_seconds?: number
      expires_at?: number | null
      clear_expires_at?: boolean
    },
  ) =>
    request<{ user: UserDTO }>(`/api/v1/admin/users/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),

  adminUserImpact: (id: string) =>
    request<UserImpactDTO>(`/api/v1/admin/users/${encodeURIComponent(id)}/impact`),

  adminSuspendUser: (id: string) =>
    request<{
      user: UserDTO
      already_suspended: boolean
      revoked_sessions: number
      revoked_links: number
      aborted_transfers: number
    }>(`/api/v1/admin/users/${encodeURIComponent(id)}/suspend`, { method: 'POST' }),

  adminActivateUser: (
    id: string,
    body?: { expires_at?: number; clear_expires_at?: boolean; invite_ttl_seconds?: number },
  ) =>
    request<{ user: UserDTO; invite?: InviteDTO | null }>(
      `/api/v1/admin/users/${encodeURIComponent(id)}/activate`,
      {
        method: 'POST',
        body: body ? JSON.stringify(body) : undefined,
      },
    ),

  adminReissueInvite: (id: string, invite_ttl_seconds?: number) =>
    request<{ invite: InviteDTO }>(`/api/v1/admin/users/${encodeURIComponent(id)}/invite`, {
      method: 'POST',
      body: invite_ttl_seconds ? JSON.stringify({ invite_ttl_seconds }) : undefined,
    }),

  adminResetUserLogin: (id: string, invite_ttl_seconds?: number) =>
    request<{ invite: InviteDTO; revoked_sessions: number; totp_enabled: boolean }>(
      `/api/v1/admin/users/${encodeURIComponent(id)}/reset-login`,
      {
        method: 'POST',
        body: invite_ttl_seconds ? JSON.stringify({ invite_ttl_seconds }) : undefined,
      },
    ),

  adminRevokeUserSessions: (id: string) =>
    request<{ ok: boolean; revoked_sessions: number }>(
      `/api/v1/admin/users/${encodeURIComponent(id)}/revoke-sessions`,
      {
        method: 'POST',
      },
    ),

  // Workspace APIs
  adminActivity: (spaceId?: string, limit = 40) => {
    const query = new URLSearchParams({ limit: String(limit) })
    if (spaceId) query.set('space_id', spaceId)
    return request<{ events: ActivityEvent[] }>('/api/v1/admin/activity?' + query)
  },
  adminStats: () =>
    request<{
      role: string
      quota_bytes: number
      usage: UserUsage
      storage_by_mode: StorageByMode
      disk?: DiskStats
      active_spaces: number
      total_files: number
      expiring_soon: number
      trashed_spaces: number
      trashed_files: number
      active_transfers: number
      settings?: RuntimeSettings
    }>('/api/v1/admin/stats'),

  adminListSpaces: (params?: {
    mode?: string
    status?: string
    expiring?: boolean
    trashed?: boolean
    include_links?: boolean
    fixed_inbox?: boolean
    q?: string
    limit?: number
    cursor?: string
  }) => {
    const sp = new URLSearchParams()
    if (params?.mode && params.mode !== 'all') sp.set('mode', params.mode)
    if (params?.status && params.status !== 'all') sp.set('status', params.status)
    if (params?.expiring) sp.set('expiring', '1')
    if (params?.trashed) sp.set('trashed', '1')
    if (params?.fixed_inbox) sp.set('fixed_inbox', '1')
    if (params?.include_links === false) sp.set('include_links', '0')
    if (params?.q) sp.set('q', params.q)
    if (params?.limit) sp.set('limit', String(params.limit))
    if (params?.cursor) sp.set('cursor', params.cursor)
    const qs = sp.toString()
    return request<{ spaces: SpaceDTO[]; next_cursor: string; has_more: boolean }>(
      `/api/v1/admin/spaces${qs ? `?${qs}` : ''}`,
    )
  },

  adminCreateSpace: (body: {
    mode: TransferMode
    bidirectional?: boolean
    receive_policy?: ReceivePolicy
    retention_policy?: RetentionPolicy
    purge_after_seconds?: number
    title?: string
    note?: string
    passcode?: string
    expires_in_seconds?: number
    max_total_bytes?: number
    max_file_bytes?: number
    max_files?: number
    max_downloads?: number
  }) =>
    request<SpaceDTO>('/api/v1/admin/spaces', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  adminGetSpace: (id: string) => request<SpaceDTO>(`/api/v1/admin/spaces/${id}`),
  adminGetSpaceLinks: (id: string) => request<{ links: SpaceLinkDTO[] }>(`/api/v1/admin/spaces/${id}/links`),
  adminBidirectionalPreview: (id: string) =>
    request<BidirectionalPreview>(`/api/v1/admin/spaces/${id}/bidirectional-preview`),

  adminPatchSpace: (id: string, body: Record<string, unknown>) =>
    request<SpaceDTO>(`/api/v1/admin/spaces/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),

  adminPatchToken: (spaceId: string, tokenId: string, action: 'pause' | 'resume' | 'revoke') =>
    request<SpaceDTO>(`/api/v1/admin/spaces/${spaceId}/tokens/${tokenId}`, {
      method: 'PATCH',
      body: JSON.stringify({ action }),
    }),

  adminRotateToken: (spaceId: string, tokenId: string) =>
    request<SpaceDTO>(`/api/v1/admin/spaces/${spaceId}/tokens/${tokenId}/rotate`, { method: 'POST' }),

  adminReopenSpace: (id: string) => request<SpaceDTO>(`/api/v1/admin/spaces/${id}/reopen`, { method: 'POST' }),

  adminDeleteSpace: (id: string, permanent = false) =>
    request<{ ok: boolean; trashed?: boolean; permanent?: boolean }>(
      `/api/v1/admin/spaces/${id}${permanent ? '?permanent=true' : ''}`,
      { method: 'DELETE' },
    ),

  adminRestoreSpace: (id: string) =>
    request<SpaceDTO>(`/api/v1/admin/spaces/${id}/restore`, { method: 'POST' }),

  adminForwardSpace: (id: string) =>
    request<SpaceDTO>(`/api/v1/admin/spaces/${id}/forward`, { method: 'POST' }),

  adminDeleteFile: (spaceId: string, fileId: string, permanent = false) =>
    request<{ ok: boolean; trashed?: boolean; permanent?: boolean }>(
      `/api/v1/admin/spaces/${spaceId}/files/${fileId}${permanent ? '?permanent=true' : ''}`,
      { method: 'DELETE' },
    ),

  adminRestoreFile: (spaceId: string, fileId: string) =>
    request<{ ok: boolean }>(`/api/v1/admin/spaces/${spaceId}/files/${fileId}/restore`, { method: 'POST' }),

  adminEmptyTrash: () =>
    request<{ ok: boolean; purged_files: number; purged_spaces: number }>('/api/v1/admin/trash', {
      method: 'DELETE',
    }),

  adminCreateZipManifest: (spaceId: string, fileIds: string[]) =>
    request<{ manifest_id: string; expires_at: number; count: number }>(
      `/api/v1/admin/spaces/${spaceId}/zip-manifest`,
      {
        method: 'POST',
        body: JSON.stringify({ file_ids: fileIds }),
      },
    ),

  adminListFiles: (params?: {
    mode?: string
    standalone?: boolean
    trashed?: boolean
    q?: string
    limit?: number
    cursor?: string
  }) => {
    const sp = new URLSearchParams()
    if (params?.mode && params.mode !== 'all') sp.set('mode', params.mode)
    if (params?.standalone) sp.set('standalone', '1')
    if (params?.trashed) sp.set('trashed', '1')
    if (params?.q) sp.set('q', params.q)
    if (params?.limit) sp.set('limit', String(params.limit))
    if (params?.cursor) sp.set('cursor', params.cursor)
    const qs = sp.toString()
    return request<{ files: FileDTO[]; next_cursor: string; has_more: boolean }>(
      `/api/v1/admin/files${qs ? `?${qs}` : ''}`,
    )
  },

  adminTransfers: () => request<{ transfers: LiveTransfer[] }>('/api/v1/admin/transfers'),
  adminAbortTransfer: (id: string) => request(`/api/v1/admin/transfers/${id}`, { method: 'DELETE' }),

  adminGetSettings: () => request<RuntimeSettings>('/api/v1/admin/settings'),
  adminPatchSettings: (body: Partial<RuntimeSettings>) =>
    request<RuntimeSettings>('/api/v1/admin/settings', {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),

  adminCleanup: () => request<GCReport>('/api/v1/admin/maintenance/cleanup', { method: 'POST' }),

  adminBackup: () =>
    request<{ filename: string; path: string; size: number; scope?: string }>(
      '/api/v1/admin/maintenance/backup',
      {
        method: 'POST',
      },
    ),

  // Guest APIs
  guestUnlock: (token: string, passcode?: string, existing_session_token?: string) =>
    request<GuestUnlockResponse>('/api/v1/guest/unlock', {
      method: 'POST',
      body: JSON.stringify({
        token,
        passcode: passcode || '',
        existing_session_token: existing_session_token || '',
      }),
    }),

  guestMeta: (spaceId: string, sessionToken: string, role?: TokenRole) =>
    request<GuestMeta>(`/api/v1/g/${spaceId}/meta${role ? `?role=${role}` : ''}`, {
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
    }),

  guestListFiles: (spaceId: string, sessionToken: string) =>
    request<{ files: FileDTO[] }>(`/api/v1/g/${spaceId}/files`, {
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
    }),

  guestMyUploads: (spaceId: string, sessionToken: string) =>
    request<{ files: FileDTO[] }>(`/api/v1/g/${spaceId}/uploads/mine`, {
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
    }),

  guestAbortUpload: (spaceId: string, uploadId: string, sessionToken: string) =>
    request(`/api/v1/g/${spaceId}/uploads/${uploadId}`, {
      method: 'DELETE',
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
    }),

  guestDeleteFile: (spaceId: string, fileId: string, sessionToken: string) =>
    request(`/api/v1/g/${spaceId}/files/${fileId}`, {
      method: 'DELETE',
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
    }),

  guestUpdateNote: (spaceId: string, sessionToken: string, uploader_name: string, uploader_note: string) =>
    request<{ ok: boolean; uploader_name: string; uploader_note: string }>(`/api/v1/g/${spaceId}/note`, {
      method: 'POST',
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
      body: JSON.stringify({ uploader_name, uploader_note }),
    }),

  guestCompleteBatch: (spaceId: string, sessionToken: string) =>
    request<{ ok: boolean }>(`/api/v1/g/${spaceId}/complete`, {
      method: 'POST',
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
    }),

  guestCreateZipManifest: (spaceId: string, sessionToken: string, fileIds: string[]) =>
    request<{ manifest_id: string; expires_at: number; count: number }>(`/api/v1/g/${spaceId}/zip-manifest`, {
      method: 'POST',
      headers: { 'X-ShareFun-Guest-Session': sessionToken },
      body: JSON.stringify({ file_ids: fileIds }),
    }),
}

export const api: typeof realApi = IS_DEMO_MODE ? (demoApi as typeof realApi) : realApi
