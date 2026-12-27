export type TransferMode = 'send' | 'receive' | 'relay'
export type ReceivePolicy = 'multi' | 'one_time' | 'permanent'
export type SpaceStatus = 'active' | 'paused' | 'revoked' | 'expired'
export type IntakeState = 'open' | 'paused' | 'closed'
export type RetentionPolicy = 'retain' | 'auto_purge'
export type TokenRole = 'download' | 'upload' | 'both'
export type FileState = 'uploading' | 'verifying' | 'ready' | 'expired' | 'deleted' | 'failed' | 'corrupted'
export type MasterMode = 'normal' | 'pause_uploads' | 'maintenance'
export type CapacityState = 'available' | 'tight' | 'full'
export type OneTimeState = 'open' | 'claimed_by_you' | 'claimed_by_other' | 'closed'
export type UserRole = 'owner' | 'member'
export type UserStatus = 'active' | 'pending' | 'suspended' | 'expired'

export interface UserCapabilities {
  can_send: boolean
  can_receive: boolean
  can_relay: boolean
  can_permanent_receive: boolean
}

export interface UserUsage {
  logical_used_bytes: number
  live_bytes: number
  trashed_bytes: number
  reserved_bytes: number
  active_space_count: number
  active_link_count: number
  file_count: number
  trashed_file_count: number
  over_quota: boolean
}

export interface UserLimits {
  quota_bytes: number
  max_file_bytes: number
  max_expiry_seconds: number
  effective_max_file_bytes: number
  effective_max_expiry_seconds: number
  expires_at?: number | null
}

export interface PendingInviteSummary {
  id: string
  purpose: 'activate' | 'reset_password'
  expires_at: number
}

export interface InviteDTO {
  id: string
  purpose: 'activate' | 'reset_password'
  token: string
  path: string
  url: string
  expires_at: number
}

export interface InvitePreview {
  purpose: 'activate' | 'reset_password'
  brand_name: string
  username: string
  quota_bytes: number
  totp_enabled: boolean
  expires_at: number
  is_https: boolean
  capabilities: UserCapabilities
}

export interface UserDTO {
  id: string
  username: string
  role: UserRole
  status: UserStatus
  effective_status: UserStatus
  capabilities: UserCapabilities
  quota_bytes: number
  max_file_bytes: number
  max_expiry_seconds: number
  expires_at?: number | null
  suspended_at?: number | null
  totp_enabled: boolean
  usage: UserUsage
  active_session_count: number
  pending_invite?: PendingInviteSummary | null
  created_at: number
  updated_at: number
}

export interface UserImpactDTO {
  user_id: string
  username: string
  active_transfers: number
  active_upload_sessions: number
  active_links: number
  active_spaces: number
  active_sessions: number
  pending_invites: number
  logical_used_bytes: number
  reserved_bytes: number
  file_count: number
}

export interface UserSessionDTO {
  id: string
  current: boolean
  ip_prefix: string
  user_agent: string
  created_at: number
  last_seen_at: number
  expires_at: number
}

export interface SpaceLinkDTO {
  id: string
  role: TokenRole
  prefix: string
  token: string
  path: string
  url: string
  revoked: boolean
  paused: boolean
  revoked_at?: number | null
  paused_at?: number | null
}

export interface FileDTO {
  file_id: string
  space_id: string
  space_mode?: TransferMode
  space_title?: string
  name: string
  rel_path: string
  mime_type: string
  declared_size: number
  size: number
  uploaded_bytes: number
  state: FileState
  sha256?: string
  uploader_name: string
  uploader_note: string
  download_count: number
  download_exhausted?: boolean
  created_at: number
  committed_at?: number | null
  trashed_at?: number | null
}

export interface SpaceDTO {
  id: string
  mode: TransferMode
  bidirectional: boolean
  receive_policy: ReceivePolicy
  retention_policy: RetentionPolicy
  purge_at?: number | null
  trashed_at?: number | null
  title: string
  note: string
  has_passcode: boolean
  max_total_bytes: number
  max_file_bytes: number
  max_files: number
  max_downloads: number
  used_bytes: number
  reserved_bytes: number
  file_count: number
  ready_count?: number
  uploading_count?: number
  verifying_count?: number
  downloadable_count?: number
  download_count?: number
  one_time_consumed: boolean
  claimed_by_session_id?: string
  batch_closed_at?: number | null
  status: SpaceStatus
  intake_state: IntakeState
  expires_at?: number | null
  created_at: number
  updated_at: number
  active_link_count?: number
  links: SpaceLinkDTO[]
  files?: FileDTO[]
}

export interface BidirectionalPreview {
  space_id: string
  current_bidirectional: boolean
  target_bidirectional: boolean
  active_links: number
  active_sessions: number
  existing_files: number
  summary: string
}

export type StorageByMode = Record<TransferMode | 'trash', number>
export interface ActivityEvent {
  id: string
  timestamp: number
  action: string
  label: string
  mode: TransferMode
  title: string
  space_id: string
  filename?: string
}

export interface DiskStats {
  total_bytes: number
  avail_bytes: number
  effective_avail_bytes: number
  used_by_sharefun_bytes: number
  logical_bytes: number
  trashed_bytes: number
  deleting_bytes: number
  reserved_bytes: number
  safety_floor_bytes: number
  low_disk_warning: boolean
  hard_watermark_hit: boolean
}

export interface RuntimeSettings {
  max_storage_bytes: number
  max_file_size_bytes: number
  default_expiry_seconds: number
  max_concurrent_uploads: number
  max_concurrent_downloads: number
  max_concurrent_zips: number
  upload_rate_limit_bps: number
  download_rate_limit_bps: number
  master_mode: MasterMode
  brand_name: string
  brand_subtitle: string
  default_theme: 'system' | 'light' | 'dark'
  auto_cleanup_grace_seconds: number
  min_free_disk_bytes: number
}

export interface LiveTransfer {
  id: string
  direction: 'upload' | 'download'
  space_id: string
  space_mode: string
  file_id: string
  filename: string
  total_bytes: number
  done_bytes: number
  speed_bps: number
  started_at: number
  updated_at: number
  client_label: string
}

export interface GuestMeta {
  space_id: string
  mode: TransferMode
  role: TokenRole
  bidirectional: boolean
  receive_policy: ReceivePolicy
  title: string
  note: string
  status: SpaceStatus
  intake_state: IntakeState
  token_paused: boolean
  upload_closed?: boolean
  upload_paused?: boolean
  one_time_state?: OneTimeState
  expires_at?: number | null
  accepting_uploads: boolean
  max_file_bytes: number
  max_files?: number
  max_downloads?: number
  capacity_state?: CapacityState
  receivable_capacity_tier_bytes?: number
  brand_name: string
  brand_subtitle: string
  master_mode: MasterMode
}

export interface GuestUnlockResponse {
  space_id: string
  session_id: string
  session_token: string
  role: TokenRole
  mode: TransferMode
  bidirectional: boolean
  meta: GuestMeta
}

export interface AuthMe {
  authenticated: boolean
  setup_required: boolean
  user_id?: string
  username?: string
  role?: UserRole
  status?: UserStatus
  csrf_token?: string
  totp_enabled?: boolean
  is_https: boolean
  reason?: string
  reason_message?: string
  capabilities?: UserCapabilities
  limits?: UserLimits
  usage?: UserUsage
}

export interface LocalUploadTask {
  localId: string
  file: File
  name: string
  relPath: string
  size: number
  uploadedBytes: number
  percentage: number
  speedBps: number
  etaSeconds: number | null
  speedHistory: number[]
  state:
    | 'queued'
    | 'uploading'
    | 'paused'
    | 'paused_offline'
    | 'paused_background'
    | 'verifying'
    | 'ready'
    | 'error'
    | 'cancelled'
  errorMessage?: string
  errorCode?: string
  tusUrl?: string
  uploadId?: string
  fileId?: string
  resumedFromBytes?: number
}

export interface GCReport {
  reclaimed_bytes: number
  cleaned_items: number
  stale_uploads_cleaned: number
  verifying_recovered: number
  verifying_rolled_back: number
  auto_purged_files: number
  purged_blobs: number
  reconciled_ref_counts: number
  failed_unlinks: number
  unlink_errors?: string[]
}
