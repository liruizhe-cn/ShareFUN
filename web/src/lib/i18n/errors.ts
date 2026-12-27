import type { ActivityEvent } from '../../types'
import { ApiError } from '../api'
import { createTranslator, getActiveLocale, type Locale, type MessageKey, type TranslateFn } from './index'

export const ERROR_CODE_MAP: Record<string, MessageKey> = {
  // Auth / Setup / 2FA / CSRF
  SETUP_COMPLETED: 'err.setupCompleted',
  SETUP_REQUIRED: 'err.setupRequired',
  INVALID_SETUP_TOKEN: 'err.invalidSetupToken',
  INVALID_USERNAME: 'err.invalidUsername',
  INVALID_PASSWORD: 'err.invalidPassword',
  INVALID_CREDENTIALS: 'err.invalidCredentials',
  ACCOUNT_LOCKED: 'err.accountLocked',
  AUTH_BUSY: 'err.authBusy',
  SESSION_ERR: 'err.sessionErr',
  UNAUTHORIZED: 'err.unauthorized',
  ERR_UNAUTHORIZED: 'err.unauthorized',
  CSRF_ORIGIN: 'err.csrfOrigin',
  CSRF_TOKEN: 'err.csrfToken',
  ACCOUNT_CHANGED: 'err.accountChanged',
  NOT_ENROLLED: 'err.notEnrolled',
  TOTP_ERR: 'err.totpErr',
  INVALID_TOTP: 'err.invalidTotp',
  TOTP_LOCKED: 'err.totpLocked',
  PASSWORD_REQUIRED: 'err.passwordRequired',
  HTTPS_REQUIRED: 'err.httpsRequired',

  // Permissions / Users
  FORBIDDEN: 'err.forbidden',
  ERR_FORBIDDEN: 'err.forbidden',
  ERR_DISABLED: 'err.forbidden',
  FORBIDDEN_OWNER_ONLY: 'err.forbiddenOwnerOnly',
  FORBIDDEN_ROLE: 'err.forbiddenRole',
  FORBIDDEN_SPACE: 'err.forbiddenSpace',
  CAPABILITY_DISABLED: 'err.capabilityDisabled',
  OWNER_PROTECTED: 'err.ownerProtected',
  USERNAME_TAKEN: 'err.usernameTaken',
  USER_SUSPENDED: 'err.userSuspended',
  USER_EXPIRED: 'err.userExpired',
  USER_NOT_ACTIVATED: 'err.userNotActivated',
  USER_ALREADY_ACTIVE: 'err.userAlreadyActive',
  OWNER_SUSPENDED: 'err.ownerSuspended',
  OWNER_EXPIRED: 'err.ownerExpired',

  // Invites
  INVITE_INVALID: 'err.inviteInvalid',
  INVITE_USED: 'err.inviteUsed',
  INVITE_EXPIRED: 'err.inviteExpired',

  // Guest / Links / Passcode
  PASSCODE_REQUIRED: 'err.passcodeRequired',
  INVALID_PASSCODE: 'err.invalidPasscode',
  PASSCODE_LOCKED: 'err.passcodeLocked',
  INVALID_TOKEN: 'err.invalidToken',
  LINK_EXPIRED: 'err.linkExpired',
  LINK_REVOKED: 'err.linkRevoked',
  ERR_SPACE_REVOKED: 'err.linkRevoked',
  LINK_CHANGED: 'err.linkChanged',
  LINK_INACTIVE: 'err.linkInactive',
  TOKEN_PAUSED: 'err.tokenPaused',
  ERR_SPACE_PAUSED: 'err.tokenPaused',
  TOKEN_ERR: 'err.tokenErr',
  ONE_TIME_CONSUMED: 'err.oneTimeConsumed',
  ERR_ONE_TIME_CLAIMED: 'err.oneTimeClaimed',
  ONE_TIME_CLAIMED: 'err.oneTimeClaimed',
  BATCH_EMPTY: 'err.batchEmpty',
  BATCH_UPLOADS_IN_PROGRESS: 'err.batchUploadsInProgress',

  // Spaces / Limits / Validation
  INVALID_BODY: 'err.invalidBody',
  INVALID_PARAM: 'err.invalidParam',
  INVALID_ACTION: 'err.invalidAction',
  INVALID_MODE: 'err.invalidMode',
  INVALID_POLICY: 'err.invalidPolicy',
  INVALID_RETENTION: 'err.invalidRetention',
  MISSING_SPACE_ID: 'err.missingSpaceId',
  NOT_FOUND: 'err.notFound',
  ERR_UPLOAD_NOT_FOUND: 'err.notFound',
  NOT_RELAY: 'err.notRelay',
  CONFIRMATION_REQUIRED: 'err.confirmationRequired',
  EXPIRY_EXCEEDS_LIMIT: 'err.expiryExceedsLimit',
  QUOTA_EXCEEDED_USER: 'err.quotaExceededUser',
  QUOTA_EXCEEDED: 'err.quotaExceeded',
  FILE_TOO_LARGE: 'err.fileTooLarge',
  ERR_SIZE_EXCEEDED: 'err.fileTooLarge',
  MAX_FILES_EXCEEDED: 'err.maxFilesExceeded',
  STORAGE_LOW_WATERMARK: 'err.storageLowWatermark',
  STORAGE_QUOTA_FULL: 'err.storageQuotaFull',
  STORAGE_STAT_ERR: 'err.diskErr',

  // Files / Downloads / Preview / Zip
  FILE_DELETED: 'err.fileDeleted',
  FILE_NOT_READY: 'err.fileNotReady',
  MAX_DOWNLOADS_REACHED: 'err.maxDownloadsReached',
  BLOB_MISSING: 'err.blobMissing',
  PREVIEW_RANGE: 'err.previewRange',
  PREVIEW_TOO_LARGE: 'err.previewTooLarge',
  PREVIEW_UNSUPPORTED: 'err.previewUnsupported',
  MANIFEST_EXPIRED: 'err.manifestExpired',
  MANIFEST_CHANGED: 'err.manifestChanged',
  NO_READY_FILES: 'err.noReadyFiles',
  NO_FILES: 'err.noFiles',
  EMPTY_SELECTION: 'err.emptySelection',
  TOO_MANY_FILES: 'err.tooManyFiles',
  ZIP_ERR: 'err.zipErr',

  // System / Rate / Maintenance / TUS
  MAINTENANCE: 'err.maintenance',
  UPLOADS_PAUSED: 'err.uploadsPaused',
  RATE_LIMITED: 'err.rateLimited',
  SERVER_BUSY: 'err.serverBusy',
  DB_ERR: 'err.dbErr',
  DISK_ERR: 'err.diskErr',
  BACKUP_ERR: 'err.backupErr',
  METHOD_NOT_ALLOWED: 'err.methodNotAllowed',
  INVALID_OFFSET: 'err.invalidOffset',
  ERR_OFFSET_MISMATCH: 'err.invalidOffset',
  ERR_CHECKSUM_MISMATCH: 'err.checksumMismatch',
  NETWORK_ERR: 'err.network',
}

const HTTP_STATUS_MAP: Record<number, MessageKey> = {
  400: 'err.invalidParam',
  401: 'err.unauthorized',
  403: 'err.forbidden',
  404: 'err.notFound',
  408: 'err.network',
  409: 'err.invalidOffset',
  410: 'err.linkExpired',
  413: 'err.fileTooLarge',
  422: 'err.maxFilesExceeded',
  423: 'err.tokenPaused',
  429: 'err.rateLimited',
  500: 'err.requestFailed',
  502: 'err.network',
  503: 'err.serverBusy',
  504: 'err.network',
  507: 'err.storageLowWatermark',
}

export function translateErrorCode(
  code: string | undefined,
  t: TranslateFn,
  fallback?: string,
  status?: number,
): string {
  if (code === 'INVALID_PASSWORD' && status === 401) {
    return t('err.currentPasswordIncorrect')
  }
  if (code && code in ERROR_CODE_MAP) {
    return t(ERROR_CODE_MAP[code] as never)
  }
  if (status && status in HTTP_STATUS_MAP) {
    return t(HTTP_STATUS_MAP[status] as never)
  }
  return fallback || t('err.requestFailed')
}

export function translateError(
  err: unknown,
  tOrLocale?: TranslateFn | Locale,
  fallbackKey?: MessageKey,
): string {
  const t: TranslateFn =
    typeof tOrLocale === 'function'
      ? tOrLocale
      : createTranslator(tOrLocale ?? getActiveLocale())

  if (err instanceof ApiError) {
    if (err.code === 'INVALID_PASSWORD' && err.status === 401) {
      return t('err.currentPasswordIncorrect')
    }
    if (err.code && err.code in ERROR_CODE_MAP) {
      return t(ERROR_CODE_MAP[err.code] as never)
    }
    if (err.message && !/^HTTP_\d+$/.test(err.code)) {
      return err.message
    }
    if (err.status in HTTP_STATUS_MAP) {
      return t(HTTP_STATUS_MAP[err.status] as never)
    }
    return err.message || t((fallbackKey ?? 'err.requestFailed') as never)
  }
  if (err instanceof TypeError) {
    return t('err.network')
  }
  if (fallbackKey) {
    return t(fallbackKey as never)
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('err.requestFailed')
}

export function translateActivityLabel(event: ActivityEvent, t: TranslateFn): string {
  switch (event.action) {
    case 'file_ready':
      return event.mode === 'send' ? t('activity.ev.fileReadySend') : t('activity.ev.fileReadyReceive')
    case 'download':
      return t('activity.ev.download')
    case 'download_zip':
      return t('activity.ev.downloadZip')
    case 'preview':
      return t('activity.ev.preview')
    case 'token_pause':
      return t('activity.ev.tokenPause')
    case 'token_resume':
      return t('activity.ev.tokenResume')
    case 'token_rotate':
      return t('activity.ev.tokenRotate')
    case 'token_revoke':
      return t('activity.ev.tokenRevoke')
    case 'space_create':
      return t('activity.ev.spaceCreate')
    case 'space_update':
      return t('activity.ev.spaceUpdate')
    case 'space_reopen':
      return t('activity.ev.spaceReopen')
    case 'space_forward':
      return t('activity.ev.spaceForward')
    case 'space_trash':
      return t('activity.ev.spaceTrash')
    case 'space_restore':
      return t('activity.ev.spaceRestore')
    case 'file_trash':
      return t('activity.ev.fileTrash')
    case 'file_restore':
      return t('activity.ev.fileRestore')
    case 'file_delete_permanent':
      return t('activity.ev.fileDelete')
    default:
      return event.label
  }
}
