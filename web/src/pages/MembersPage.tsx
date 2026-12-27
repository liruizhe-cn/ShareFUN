import { useCallback, useEffect, useRef, useState } from 'react'
import {
  Ban,
  ChevronDown,
  ChevronRight,
  Link2,
  LogOut,
  Play,
  RefreshCw,
  Search,
  UserPlus,
  UsersRound,
} from 'lucide-react'
import type { AuthMe, InviteDTO, UserDTO, UserImpactDTO } from '../types'
import { api } from '../lib/api'
import { formatBytes, formatDateTime, formatExpiry } from '../lib/format'
import { useI18n, type TranslateFn } from '../lib/i18n'
import { translateError } from '../lib/i18n/errors'
import { useTransferStore } from '../lib/transferStore'
import { CopyLinkButton } from '../components/CopyLinkButton'
import { DialogSheet } from '../components/DialogSheet'
import './member.css'

function getTemplates(t: TranslateFn) {
  return {
    temporary: {
      label: t('members.tpl.temporary'),
      gb: '5',
      days: '7',
      receive: false,
      relay: false,
      permanent: false,
      note: t('members.tpl.temporaryNote'),
    },
    ordinary: {
      label: t('members.tpl.ordinary'),
      gb: '50',
      days: '',
      receive: true,
      relay: false,
      permanent: false,
      note: t('members.tpl.ordinaryNote'),
    },
    advanced: {
      label: t('members.tpl.advanced'),
      gb: '200',
      days: '',
      receive: true,
      relay: true,
      permanent: true,
      note: t('members.tpl.advancedNote'),
    },
  } as const
}
type Template = 'temporary' | 'ordinary' | 'advanced' | 'custom'

const GB = 1024 * 1024 * 1024

function formatGBPair(usedBytes: number, quotaBytes: number, unlimitedText: string): string {
  const usedStr =
    usedBytes === 0
      ? '0 B'
      : usedBytes < 10 * 1024 * 1024
        ? formatBytes(usedBytes)
        : `${(usedBytes / GB).toFixed(usedBytes < GB ? 2 : 1)} GB`
  if (quotaBytes < 0) return `${usedStr} / ${unlimitedText}`
  if (quotaBytes < GB) return usedStr + ' / ' + formatBytes(quotaBytes)
  const capGB = quotaBytes / GB
  const capStr = Number.isInteger(capGB) ? `${capGB} GB` : `${capGB.toFixed(1)} GB`
  return `${usedStr} / ${capStr}`
}

function statusLabel(st: string, t: TranslateFn): { text: string; cls: string } {
  switch (st) {
    case 'pending':
      return { text: t('members.status.pending'), cls: 'wait' }
    case 'suspended':
      return { text: t('members.status.suspended'), cls: 'off' }
    case 'expired':
      return { text: t('members.status.expired'), cls: 'bad' }
    default:
      return { text: t('members.status.active'), cls: '' }
  }
}

export function MembersPage({ auth, onOpenPersonal }: { auth: AuthMe; onOpenPersonal: () => void }) {
  const { locale, t } = useI18n()
  const templates = getTemplates(t)
  const { showToast, settings } = useTransferStore()
  const [users, setUsers] = useState<UserDTO[]>([])
  const [loading, setLoading] = useState(true)
  const [total, setTotal] = useState<number | null>(null)
  const [nextCursor, setNextCursor] = useState('')
  const [loadFailed, setLoadFailed] = useState(false)
  const [q, setQ] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'pending' | 'suspended' | 'expired'>(
    'all',
  )

  const [editing, setEditing] = useState<UserDTO | 'new' | null>(null)
  const [inviteDialog, setInviteDialog] = useState<{
    username: string
    invite: InviteDTO
    totpPreserved?: boolean
  } | null>(null)
  const [suspendTarget, setSuspendTarget] = useState<{
    user: UserDTO
    impact: UserImpactDTO | null
    failed?: boolean
  } | null>(null)
  const [resetTarget, setResetTarget] = useState<UserDTO | null>(null)
  const [busy, setBusy] = useState(false)

  const [uname, setUname] = useState('')
  const [template, setTemplate] = useState<Template>('ordinary')
  const [capGB, setCapGB] = useState('50')
  const [unlimited, setUnlimited] = useState(false)
  const [canSend, setCanSend] = useState(true)
  const [canReceive, setCanReceive] = useState(true)
  const [canRelay, setCanRelay] = useState(true)
  const [canPermReceive, setCanPermReceive] = useState(false)
  const [showAdvanced, setShowAdvanced] = useState(false)
  const [maxFileGB, setMaxFileGB] = useState('')
  const [maxExpiryDays, setMaxExpiryDays] = useState('')
  const [accountExpiryDays, setAccountExpiryDays] = useState('')
  const [clearAccountExpiry, setClearAccountExpiry] = useState(false)

  const requestId = useRef(0)
  const tRef = useRef(t)
  tRef.current = t

  const load = useCallback(
    async (cursor?: string) => {
      const id = ++requestId.current
      setLoading(true)
      setLoadFailed(false)
      try {
        const res = await api.adminListUsers({ q: q.trim() || undefined, status: statusFilter, cursor })
        if (id !== requestId.current) return
        setUsers((prev) => {
          if (!cursor) return res.items
          const merged = new Map(prev.map((u) => [u.id, u]))
          for (const u of res.items) merged.set(u.id, u)
          return [...merged.values()]
        })
        setTotal(res.total)
        setNextCursor(res.has_more ? res.next_cursor : '')
      } catch (e) {
        if (id !== requestId.current) return
        setLoadFailed(true)
        showToast(translateError(e, tRef.current, 'members.loadFailedToast'), { tone: 'danger' })
      } finally {
        if (id === requestId.current) setLoading(false)
      }
    },
    [q, statusFilter, showToast],
  )

  useEffect(() => {
    setUsers([])
    setTotal(null)
    setNextCursor('')
    setLoading(true)
    setLoadFailed(false)
    const timer = setTimeout(() => void load(), q ? 160 : 0)
    return () => {
      clearTimeout(timer)
      requestId.current++
    }
  }, [load, q])

  const chooseTemplate = (key: Template) => {
    setTemplate(key)
    if (key === 'custom') return
    const tpl = templates[key]
    setCapGB(tpl.gb)
    setUnlimited(false)
    setCanSend(true)
    setCanReceive(tpl.receive)
    setCanRelay(tpl.relay)
    setCanPermReceive(tpl.permanent)
    setAccountExpiryDays(tpl.days)
  }

  const openCreate = () => {
    setUname('')
    chooseTemplate('ordinary')
    setShowAdvanced(false)
    setMaxFileGB('')
    setMaxExpiryDays('')
    setClearAccountExpiry(false)
    setEditing('new')
  }

  const openEdit = (u: UserDTO) => {
    if (u.role === 'owner' || u.id === auth.user_id) {
      onOpenPersonal()
      return
    }
    setUname(u.username)
    setUnlimited(u.quota_bytes < 0)
    setCapGB(u.quota_bytes < 0 ? '' : String(u.quota_bytes / GB))
    setCanSend(u.capabilities.can_send)
    setCanReceive(u.capabilities.can_receive)
    setCanRelay(u.capabilities.can_relay)
    setCanPermReceive(u.capabilities.can_receive && u.capabilities.can_permanent_receive)
    setMaxFileGB(u.max_file_bytes > 0 ? String(u.max_file_bytes / GB) : '')
    setMaxExpiryDays(u.max_expiry_seconds > 0 ? String(u.max_expiry_seconds / 86400) : '')
    setAccountExpiryDays('')
    setClearAccountExpiry(false)
    setShowAdvanced(false)
    setEditing(u)
  }

  const submitForm = async () => {
    if (busy || !editing) return
    const quotaBytes = unlimited ? -1 : Math.round(Number(capGB) * GB)
    if (
      !unlimited &&
      (!capGB || !Number.isSafeInteger(quotaBytes) || Number(capGB) < 0 || Number(capGB) > 100000)
    ) {
      showToast(t('members.invalidQuota'), { tone: 'danger' })
      return
    }
    if (!canSend && !canReceive && !canRelay) {
      showToast(t('members.needOnePerm'), { tone: 'danger' })
      return
    }
    const maxFileBytes = maxFileGB.trim() ? Math.round(Number(maxFileGB) * GB) : -1
    const maxExpirySeconds = maxExpiryDays.trim() ? Math.round(Number(maxExpiryDays) * 86400) : -1
    const accountSeconds = Math.round(Number(accountExpiryDays) * 86400)
    const positive = (value: number) => Number.isSafeInteger(value) && value > 0
    if (
      (maxFileGB && !positive(maxFileBytes)) ||
      (maxExpiryDays && !positive(maxExpirySeconds)) ||
      (accountExpiryDays &&
        (!positive(accountSeconds) ||
          !Number.isFinite(new Date(Date.now() + accountSeconds * 1000).getTime())))
    ) {
      showToast(t('members.invalidLimits'), { tone: 'danger' })
      return
    }
    const expiresAt = accountExpiryDays ? Math.floor(Date.now() / 1000) + accountSeconds : undefined

    setBusy(true)
    try {
      if (editing === 'new') {
        const cleanName = uname.trim()
        if (cleanName.length < 2) {
          showToast(t('members.usernameTooShort'), { tone: 'danger' })
          setBusy(false)
          return
        }
        const res = await api.adminCreateUser({
          username: cleanName,
          quota_bytes: quotaBytes,
          can_send: canSend,
          can_receive: canReceive,
          can_relay: canRelay,
          can_permanent_receive: canReceive && canPermReceive,
          max_file_bytes: maxFileBytes,
          max_expiry_seconds: maxExpirySeconds,
          expires_at: expiresAt,
        })
        setEditing(null)
        setInviteDialog({ username: res.user.username, invite: res.invite })
        void load()
      } else if (editing) {
        const patch: Parameters<typeof api.adminPatchUser>[1] = {}
        const caps = editing.capabilities
        if (quotaBytes !== editing.quota_bytes) patch.quota_bytes = quotaBytes
        if (canSend !== caps.can_send) patch.can_send = canSend
        if (canReceive !== caps.can_receive) patch.can_receive = canReceive
        if (canRelay !== caps.can_relay) patch.can_relay = canRelay
        if ((canReceive && canPermReceive) !== caps.can_permanent_receive)
          patch.can_permanent_receive = canReceive && canPermReceive
        if (maxFileBytes !== editing.max_file_bytes) patch.max_file_bytes = maxFileBytes
        if (maxExpirySeconds !== editing.max_expiry_seconds) patch.max_expiry_seconds = maxExpirySeconds
        if (clearAccountExpiry) patch.clear_expires_at = true
        else if (expiresAt && expiresAt !== editing.expires_at) patch.expires_at = expiresAt
        if (!Object.keys(patch).length) {
          setEditing(null)
          return
        }
        const res = await api.adminPatchUser(editing.id, patch)
        setEditing(null)
        void load()
        showToast(res.user.usage.over_quota ? t('members.updatedOverQuota') : t('members.updatedToast'))
      }
    } catch (e) {
      showToast(translateError(e, t, 'members.saveFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const startSuspend = async (u: UserDTO) => {
    setEditing(null)
    const pending = { user: u, impact: null }
    setSuspendTarget(pending)
    try {
      const impact = await api.adminUserImpact(u.id)
      setSuspendTarget((cur) => (cur === pending ? { user: u, impact } : cur))
    } catch {
      setSuspendTarget((cur) => (cur === pending ? { ...pending, failed: true } : cur))
    }
  }

  const confirmSuspend = async () => {
    if (!suspendTarget) return
    setBusy(true)
    try {
      await api.adminSuspendUser(suspendTarget.user.id)
      setSuspendTarget(null)
      void load()
      showToast(t('members.suspendedToast', { name: suspendTarget.user.username }))
    } catch (e) {
      showToast(translateError(e, t, 'members.suspendFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const doActivate = async (u: UserDTO) => {
    setBusy(true)
    try {
      const res = await api.adminActivateUser(
        u.id,
        u.effective_status === 'expired' ? { clear_expires_at: true } : undefined,
      )
      setEditing(null)
      void load()
      if (res.invite) {
        setInviteDialog({ username: u.username, invite: res.invite })
      } else {
        showToast(t('members.activatedToast'))
      }
    } catch (e) {
      showToast(translateError(e, t, 'detail.restoreFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const doReissueInvite = async (u: UserDTO) => {
    setBusy(true)
    try {
      const res = await api.adminReissueInvite(u.id)
      setEditing(null)
      setInviteDialog({ username: u.username, invite: res.invite })
      void load()
      showToast(t('members.reissuedToast'))
    } catch (e) {
      showToast(translateError(e, t, 'members.reissueFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const doResetLogin = async () => {
    if (!resetTarget) return
    setBusy(true)
    try {
      const res = await api.adminResetUserLogin(resetTarget.id)
      const name = resetTarget.username
      setResetTarget(null)
      setInviteDialog({ username: name, invite: res.invite, totpPreserved: res.totp_enabled })
      void load()
      showToast(t('members.resetToast'))
    } catch (e) {
      showToast(translateError(e, t, 'members.resetFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  const doRevokeSessions = async (u: UserDTO) => {
    setBusy(true)
    try {
      const res = await api.adminRevokeUserSessions(u.id)
      setEditing(null)
      void load()
      showToast(t('members.revokedSessionsToast', { name: u.username, count: res.revoked_sessions }))
    } catch (e) {
      showToast(translateError(e, t, 'members.actionFailed'), { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="page in members-view">
      <div className="between">
        <h1>{t('members.title')}</h1>
        <button type="button" className="primary" onClick={openCreate}>
          <UserPlus /> {t('members.createBtn')}
        </button>
      </div>
      <p className="note">{t('members.subtitle')}</p>
      <div className="directory-tools">
        <div className="search">
          <Search size={18} />
          <input
            type="search"
            aria-label={t('members.searchAria')}
            placeholder={t('members.searchPlaceholder')}
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
        </div>

        <div className="filters" role="group" aria-label={t('members.statusFilterAria')}>
          {(
            [
              ['all', t('members.status.all')],
              ['active', t('members.status.active')],
              ['pending', t('members.status.pending')],
              ['suspended', t('members.status.suspended')],
              ['expired', t('members.status.expired')],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              className={statusFilter === val ? 'active' : ''}
              aria-pressed={statusFilter === val}
              onClick={() => setStatusFilter(val)}
            >
              {label}
            </button>
          ))}
        </div>
      </div>
      <div className="directory-head" aria-hidden="true">
        <span>{t('members.colWorkspace')}</span>
        <span>{t('members.colQuota')}</span>
        <span>{t('members.colPerms')}</span>
        <span>{t('members.colStatus')}</span>
      </div>
      <div className="rows">
        {loading && !users.length ? (
          <div className="empty">{t('members.loading')}</div>
        ) : users.length === 0 ? (
          <div className="empty directory-empty" role="status">
            <UsersRound aria-hidden="true" />
            {loadFailed ? t('members.loadFailed') : t('members.emptyMatch')}
            {!loadFailed && (q || statusFilter !== 'all') && (
              <button
                className="muted"
                onClick={() => {
                  setQ('')
                  setStatusFilter('all')
                }}
              >
                {t('members.clearFilters')}
              </button>
            )}
          </div>
        ) : (
          users.map((u) => {
            const st = statusLabel(u.effective_status, t)
            const pct =
              u.quota_bytes > 0
                ? Math.min(100, Math.round((u.usage.logical_used_bytes / u.quota_bytes) * 100))
                : 0
            const permsText = [
              u.capabilities.can_send ? t('mode.send.short') : '',
              u.capabilities.can_receive ? t('mode.receive.short') : '',
              u.capabilities.can_relay ? t('mode.relay.short') : '',
            ]
              .filter(Boolean)
              .join(' · ')
            return (
              <div className="row person" key={u.id}>
                <button type="button" className="cell" onClick={() => openEdit(u)}>
                  <span className="avatar">{Array.from(u.username)[0]?.toUpperCase() || 'U'}</span>
                  <span>
                    <b>{u.username}</b>
                    <small title={u.expires_at ? formatDateTime(u.expires_at, locale) : undefined}>
                      {u.role === 'owner'
                        ? t('common.owner')
                        : u.expires_at
                          ? formatExpiry(u.expires_at, locale)
                          : t('common.member')}
                      {u.usage.active_link_count > 0
                        ? t('members.linksCount', { count: u.usage.active_link_count })
                        : ''}
                    </small>
                  </span>
                </button>
                <div className="mini" data-over={u.usage.over_quota || undefined}>
                  {formatGBPair(u.usage.logical_used_bytes, u.quota_bytes, t('common.unlimited'))}
                  {u.usage.over_quota && <span>{t('members.overQuotaBadge')}</span>}
                  {u.quota_bytes > 0 && (
                    <div className={`usage ${u.usage.over_quota ? 'over' : ''}`}>
                      <i style={{ width: `${pct}%` }} />
                    </div>
                  )}
                </div>
                <span className="access mini">{permsText || t('members.noCreatePerms')}</span>
                <span className={`status ${st.cls}`}>{st.text}</span>
                <button
                  type="button"
                  className="icon"
                  aria-label={t('studio.manageAria', { title: u.username })}
                  onClick={() => openEdit(u)}
                >
                  <ChevronRight />
                </button>
              </div>
            )
          })
        )}
      </div>
      <small className="directory-count" role="status">
        {total === null
          ? ''
          : users.length < total
            ? t('members.shownTotal', { shown: users.length, total })
            : t('members.totalCount', { total })}
      </small>
      {(loadFailed || (nextCursor && total !== null && users.length < total)) && (
        <div className="acts" style={{ justifyContent: 'center', marginTop: 20 }}>
          <button
            type="button"
            className="alt"
            disabled={loading}
            onClick={() => void load(nextCursor || undefined)}
          >
            {loading ? t('common.loading') : loadFailed ? t('common.reload') : t('members.loadMore')}
          </button>
        </div>
      )}

      <DialogSheet
        wide
        open={editing !== null}
        title={
          editing === 'new'
            ? t('members.createBtn')
            : editing
              ? t('studio.manageAria', { title: editing.username })
              : ''
        }
        onClose={() => {
          if (!busy) setEditing(null)
        }}
      >
        <form
          className="member-editor"
          onSubmit={(e) => {
            e.preventDefault()
            void submitForm()
          }}
        >
          <fieldset disabled={busy}>
            {editing === 'new' ? (
              <>
                <p>{t('members.createIntro')}</p>
                <label className="sf-label">
                  {t('members.fieldUsername')}
                  <input
                    type="text"
                    placeholder={t('members.placeholderUsername')}
                    minLength={2}
                    maxLength={64}
                    required
                    autoComplete="off"
                    value={uname}
                    onChange={(e) => setUname(e.target.value)}
                  />
                </label>
                <div className="preset-label">{t('members.templateLabel')}</div>
                <div className="preset-track" role="group" aria-label={t('members.templateLabel')}>
                  {(['temporary', 'ordinary', 'advanced', 'custom'] as const).map((key) => (
                    <button
                      key={key}
                      type="button"
                      aria-pressed={template === key}
                      onClick={() => chooseTemplate(key)}
                    >
                      {key === 'custom' ? t('members.tpl.custom') : templates[key].label}
                      <small>{key === 'custom' ? t('members.tpl.customSub') : templates[key].gb + ' GB'}</small>
                    </button>
                  ))}
                </div>
                <small className="preset-note" role="status">
                  {template === 'custom' ? t('members.tpl.customNote') : templates[template].note}
                </small>
              </>
            ) : editing ? (
              <p>
                {t('members.editMeta', {
                  status: statusLabel(editing.effective_status, t).text,
                  used: formatBytes(editing.usage.logical_used_bytes),
                })}
                {editing.usage.over_quota ? t('members.overQuotaParen') : ''}
                {editing.totp_enabled ? t('members.totpEnabledBadge') : ''}
                <br />
                {editing.expires_at
                  ? t('members.accountExpiresAt', { time: formatDateTime(editing.expires_at, locale) })
                  : t('members.accountForever')}
                {t('members.activeLinksMeta', { count: editing.usage.active_link_count })}
                {editing.pending_invite && (
                  <>
                    <br />
                    {editing.pending_invite.purpose === 'activate'
                      ? t('members.pendingActivate', {
                          time: formatDateTime(editing.pending_invite.expires_at, locale),
                        })
                      : t('members.pendingReset', {
                          time: formatDateTime(editing.pending_invite.expires_at, locale),
                        })}
                  </>
                )}
              </p>
            ) : null}
            <details className="limit-disclosure" open={editing !== 'new' || template === 'custom'}>
              <summary>
                {t('members.limitsSummary')} <ChevronDown size={16} />
              </summary>
              <div onChange={() => setTemplate('custom')}>
                <div className="member-limits">
                  <label className="sf-label">
                    {t('members.fieldQuotaGB')}
                    <input
                      type="number"
                      min={0}
                      max={100000}
                      step="any"
                      required={!unlimited}
                      disabled={unlimited}
                      placeholder={unlimited ? t('common.unlimited') : t('members.placeholderQuotaGB')}
                      value={unlimited ? '' : capGB}
                      onChange={(e) => setCapGB(e.target.value)}
                    />
                  </label>
                  <label className="sf-label">
                    {t('members.fieldAccountExpiry')}
                    <input
                      type="number"
                      min={1}
                      step="any"
                      placeholder={
                        editing === 'new' || clearAccountExpiry
                          ? t('expiry.validForever')
                          : t('members.placeholderKeepExpiry')
                      }
                      value={accountExpiryDays}
                      onChange={(e) => {
                        setAccountExpiryDays(e.target.value)
                        if (e.target.value) setClearAccountExpiry(false)
                      }}
                    />
                  </label>
                </div>
                <label className="check">
                  <input type="checkbox" checked={unlimited} onChange={(e) => setUnlimited(e.target.checked)} />
                  {t('members.unlimitedCheck')}
                </label>
                {settings &&
                  settings.max_storage_bytes > 0 &&
                  (unlimited || Number(capGB) * GB > settings.max_storage_bytes) && (
                    <small className="preset-limit">
                      {t('members.siteCapHint', { size: formatBytes(settings.max_storage_bytes) })}
                    </small>
                  )}
                {editing !== 'new' && !!editing?.expires_at && (
                  <label className="check">
                    <input
                      type="checkbox"
                      checked={clearAccountExpiry}
                      onChange={(e) => {
                        setClearAccountExpiry(e.target.checked)
                        if (e.target.checked) setAccountExpiryDays('')
                      }}
                    />
                    {t('members.clearExpiryCheck')}
                  </label>
                )}
                {accountExpiryDays &&
                  Number(accountExpiryDays) > 0 &&
                  Number.isFinite(new Date(Date.now() + Number(accountExpiryDays) * 86400000).getTime()) && (
                    <small className="preset-limit">
                      {t('members.expiryPreview', {
                        time: formatDateTime(
                          Math.floor(Date.now() / 1000) + Number(accountExpiryDays) * 86400,
                          locale,
                        ),
                      })}
                    </small>
                  )}
                <div className="preset-label">{t('members.allowCreate')}</div>
                <div role="group" aria-label={t('members.allowCreate')} className="member-capabilities">
                  <label className="check">
                    <input type="checkbox" checked={canSend} onChange={(e) => setCanSend(e.target.checked)} />
                    {t('mode.send.short')}
                  </label>
                  <label className="check">
                    <input
                      type="checkbox"
                      checked={canReceive}
                      onChange={(e) => {
                        setCanReceive(e.target.checked)
                        if (!e.target.checked) setCanPermReceive(false)
                      }}
                    />
                    {t('mode.receive.short')}
                  </label>
                  <label className="check">
                    <input type="checkbox" checked={canRelay} onChange={(e) => setCanRelay(e.target.checked)} />
                    {t('mode.relay.short')}
                  </label>
                </div>
                {canReceive && (
                  <label className="check">
                    <input
                      type="checkbox"
                      checked={canPermReceive}
                      onChange={(e) => setCanPermReceive(e.target.checked)}
                    />
                    {t('members.allowPermanentReceive')}
                  </label>
                )}
              </div>
            </details>
            <button
              type="button"
              className="member-extra"
              aria-expanded={showAdvanced}
              onClick={() => setShowAdvanced((v) => !v)}
            >
              {t('members.advancedLimits')} <ChevronDown />
            </button>
            {showAdvanced && (
              <div className="member-limits">
                <label className="sf-label">
                  {t('members.fieldMaxFileGB')}
                  <input
                    type="number"
                    min={0}
                    step="any"
                    placeholder={t('members.placeholderUseGlobal')}
                    value={maxFileGB}
                    onChange={(e) => setMaxFileGB(e.target.value)}
                  />
                </label>
                <label className="sf-label">
                  {t('members.fieldMaxExpiryDays')}
                  <input
                    type="number"
                    min={0}
                    step="any"
                    placeholder={t('members.placeholderNoExtraLimit')}
                    value={maxExpiryDays}
                    onChange={(e) => setMaxExpiryDays(e.target.value)}
                  />
                </label>
              </div>
            )}
            <div className="acts">
              <button type="submit" className="primary" disabled={busy}>
                {busy
                  ? t('members.processing')
                  : editing === 'new'
                    ? t('members.createAndInvite')
                    : t('members.saveChanges')}
              </button>
            </div>
          </fieldset>
        </form>

        {editing && editing !== 'new' && (
          <div style={{ marginTop: 18 }}>
            {editing.effective_status === 'pending' && (
              <button
                type="button"
                className="wide"
                disabled={busy}
                onClick={() => void doReissueInvite(editing)}
              >
                <Link2 /> {t('members.reissueInviteBtn')} <ChevronRight />
              </button>
            )}
            {editing.effective_status === 'active' && (
              <>
                <button
                  type="button"
                  className="wide"
                  disabled={busy}
                  onClick={() => {
                    setResetTarget(editing)
                    setEditing(null)
                  }}
                >
                  <RefreshCw /> {t('members.resetPasswordBtn')} <ChevronRight />
                </button>
                <button
                  type="button"
                  className="wide"
                  disabled={busy}
                  onClick={() => void doRevokeSessions(editing)}
                >
                  <LogOut /> {t('members.revokeSessionsBtn', { count: editing.active_session_count })}{' '}
                  <ChevronRight />
                </button>
              </>
            )}
            {editing.effective_status === 'suspended' || editing.effective_status === 'expired' ? (
              <button type="button" className="wide" disabled={busy} onClick={() => void doActivate(editing)}>
                <Play />{' '}
                {editing.effective_status === 'expired'
                  ? t('members.reactivateExpiredBtn')
                  : t('members.reactivateBtn')}
              </button>
            ) : (
              <button
                type="button"
                className="wide neg"
                disabled={busy}
                onClick={() => void startSuspend(editing)}
              >
                <Ban /> {t('members.suspendBtn')}
              </button>
            )}
          </div>
        )}
      </DialogSheet>

      <DialogSheet
        open={inviteDialog !== null}
        title={
          inviteDialog?.invite.purpose === 'reset_password'
            ? t('members.resetDialogTitle', { name: inviteDialog.username })
            : t('members.inviteDialogTitle', { name: inviteDialog?.username || '' })
        }
        onClose={() => setInviteDialog(null)}
      >
        {inviteDialog && (
          <>
            <p>
              {inviteDialog.invite.purpose === 'reset_password'
                ? inviteDialog.totpPreserved
                  ? t('members.resetInviteDesc2FA')
                  : t('members.resetInviteDesc')
                : t('members.activateInviteDesc')}
            </p>
            <div className="block">
              <small>
                {t('members.linkValidUntil', { time: formatDateTime(inviteDialog.invite.expires_at, locale) })}
              </small>
              <small style={{ color: 'var(--ink)', fontSize: 13, overflowWrap: 'anywhere' }}>
                {inviteDialog.invite.url}
              </small>
            </div>
            <div className="acts">
              <CopyLinkButton
                key={inviteDialog.invite.id}
                url={inviteDialog.invite.url}
                label={t('members.copyOneTimeLink')}
                title={t('members.oneTimeLinkTitle', { name: inviteDialog.username })}
                expiresAt={inviteDialog.invite.expires_at}
              />
            </div>
          </>
        )}
      </DialogSheet>

      <DialogSheet
        open={suspendTarget !== null}
        title={suspendTarget ? t('members.suspendConfirmTitle', { name: suspendTarget.user.username }) : ''}
        onClose={() => {
          if (!busy) setSuspendTarget(null)
        }}
      >
        {suspendTarget && (
          <>
            <p>{t('members.suspendConfirmDesc')}</p>
            {!suspendTarget.impact &&
              (suspendTarget.failed ? (
                <div role="alert" className="auth-err">
                  {t('members.impactLoadFailed')}{' '}
                  <button type="button" disabled={busy} onClick={() => void startSuspend(suspendTarget.user)}>
                    {t('common.retry')}
                  </button>
                </div>
              ) : (
                <small role="status">{t('members.impactLoading')}</small>
              ))}
            {suspendTarget.impact && (
              <div className="block">
                <b>{t('members.impactTitle')}</b>
                <small>
                  {t('members.impactLine1', {
                    sessions: suspendTarget.impact.active_sessions,
                    links: suspendTarget.impact.active_links,
                    transfers: suspendTarget.impact.active_transfers,
                  })}
                </small>
                <small>
                  {t('members.impactLine2', {
                    files: suspendTarget.impact.file_count,
                    size: formatBytes(suspendTarget.impact.logical_used_bytes),
                  })}
                </small>
              </div>
            )}
            <div className="acts">
              <button type="button" className="alt" disabled={busy} onClick={() => setSuspendTarget(null)}>
                {t('common.cancel')}
              </button>
              <button
                type="button"
                className="danger"
                disabled={busy || (!suspendTarget.impact && !suspendTarget.failed)}
                onClick={() => void confirmSuspend()}
              >
                {t('members.confirmSuspendBtn')}
              </button>
            </div>
          </>
        )}
      </DialogSheet>

      <DialogSheet
        open={resetTarget !== null}
        title={resetTarget ? t('members.resetConfirmTitle', { name: resetTarget.username }) : ''}
        onClose={() => {
          if (!busy) setResetTarget(null)
        }}
      >
        {resetTarget && (
          <>
            <p>{resetTarget.totp_enabled ? t('members.resetConfirmDesc2FA') : t('members.resetConfirmDesc')}</p>
            <div className="acts">
              <button type="button" className="alt" disabled={busy} onClick={() => setResetTarget(null)}>
                {t('common.cancel')}
              </button>
              <button type="button" className="danger" disabled={busy} onClick={() => void doResetLogin()}>
                {t('members.confirmResetBtn')}
              </button>
            </div>
          </>
        )}
      </DialogSheet>
    </section>
  )
}
