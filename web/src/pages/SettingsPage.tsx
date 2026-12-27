import { useCallback, useEffect, useState, useRef } from 'react'
import { Database, LogOut, ShieldCheck, Trash2 } from 'lucide-react'
import type { AuthMe, RuntimeSettings, UserSessionDTO } from '../types'
import { api } from '../lib/api'
import { formatBytes, formatRelativeTime } from '../lib/format'
import { useI18n } from '../lib/i18n'
import { translateError } from '../lib/i18n/errors'
import { useTransferStore } from '../lib/transferStore'
import { LocaleSwitcher } from '../components/LocaleSwitcher'
import { StorageBreakdown, HostStorage } from '../components/StorageBreakdown'
import './member.css'

const GB = 1024 * 1024 * 1024

export function SettingsPage({
  auth,
  onAuthChanged,
  onLogout,
}: {
  auth: AuthMe
  onAuthChanged: () => Promise<void>
  onLogout: () => Promise<void>
}) {
  const { locale, t } = useI18n()
  const isOwner = auth.role === 'owner'
  const { diskStats, showToast, refreshAdminState } = useTransferStore()
  const [tab, setTab] = useState<'account' | 'server'>('account')

  const [curPw, setCurPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [pwBusy, setPwBusy] = useState(false)

  const [totpSecret, setTotpSecret] = useState('')
  const [totpCode, setTotpCode] = useState('')
  const [disable2FAPw, setDisable2FAPw] = useState('')

  const [sessionFailed, setSessionFailed] = useState(false)
  const [sessionLoading, setSessionLoading] = useState(true)
  const [sessionBusy, setSessionBusy] = useState(false)
  const [twoBusy, setTwoBusy] = useState(false)
  const [serverFailed, setServerFailed] = useState(false)
  const sessionSeq = useRef(0)
  const [sessions, setSessions] = useState<UserSessionDTO[]>([])
  const loadSessions = useCallback(async () => {
    const n = ++sessionSeq.current
    setSessionLoading(true)
    setSessionFailed(false)
    try {
      const res = await api.listMySessions()
      if (sessionSeq.current === n) setSessions(res.items || [])
    } catch {
      if (sessionSeq.current === n) setSessionFailed(true)
    } finally {
      if (sessionSeq.current === n) setSessionLoading(false)
    }
  }, [])

  const [srvSettings, setSrvSettings] = useState<RuntimeSettings | null>(null)
  const [storageDraft, setStorageDraft] = useState<string | null>(null)
  const [fileDraft, setFileDraft] = useState<string | null>(null)
  const [savingSrv, setSavingSrv] = useState(false)
  const [maintBusy, setMaintBusy] = useState(false)

  const serverSeq = useRef(0)
  const fetchServer = useCallback(async () => {
    if (!isOwner) return
    const n = ++serverSeq.current
    setServerFailed(false)
    try {
      const settings = await api.adminGetSettings()
      if (serverSeq.current === n) setSrvSettings(settings)
    } catch {
      if (serverSeq.current === n) setServerFailed(true)
    }
  }, [isOwner])
  useEffect(() => {
    void loadSessions()
    void fetchServer()
    return () => {
      sessionSeq.current++
      serverSeq.current++
    }
  }, [loadSessions, fetchServer])

  const revokeSession = async (id?: string) => {
    if (sessionBusy) return
    setSessionBusy(true)
    try {
      if (id) {
        const res = await api.revokeMySession(id)
        if (res.revoked_current) {
          await onLogout()
          return
        }
        showToast(t('settings.sessionRevokedToast'))
      } else {
        await api.revokeAllMySessions(true)
        showToast(t('settings.otherSessionsRevokedToast'))
      }
      await loadSessions()
    } catch (error) {
      showToast(translateError(error, t, 'settings.sessionRevokeFailed'), { tone: 'danger' })
    } finally {
      setSessionBusy(false)
    }
  }

  const submitPassword = async (e: React.FormEvent) => {
    e.preventDefault()
    setPwBusy(true)
    try {
      await api.changePassword(curPw, newPw)
      setCurPw('')
      setNewPw('')
      void loadSessions()
      showToast(t('settings.passwordUpdatedToast'))
    } catch (err) {
      showToast(translateError(err, t, 'settings.passwordUpdateFailed'), { tone: 'danger' })
    } finally {
      setPwBusy(false)
    }
  }

  const start2FA = async () => {
    if (twoBusy) return
    setTwoBusy(true)
    try {
      const res = await api.enroll2FA()
      setTotpSecret(res.secret)
    } catch (e) {
      showToast(translateError(e, t, 'settings.enroll2FAFailed'), { tone: 'danger' })
    } finally {
      setTwoBusy(false)
    }
  }

  const confirm2FA = async () => {
    if (twoBusy) return
    setTwoBusy(true)
    try {
      await api.confirm2FA(totpCode.trim())
      setTotpSecret('')
      setTotpCode('')
      await onAuthChanged()
      showToast(t('settings.enabled2FAToast'))
    } catch (e) {
      showToast(translateError(e, t, 'settings.invalidTotpToast'), { tone: 'danger' })
    } finally {
      setTwoBusy(false)
    }
  }

  const disable2FA = async () => {
    if (twoBusy || !disable2FAPw) return
    setTwoBusy(true)
    try {
      await api.disable2FA(disable2FAPw)
      setDisable2FAPw('')
      await onAuthChanged()
      showToast(t('settings.disabled2FAToast'))
    } catch (e) {
      showToast(translateError(e, t, 'settings.disable2FAFailed'), { tone: 'danger' })
    } finally {
      setTwoBusy(false)
    }
  }

  const saveServerSettings = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!srvSettings || savingSrv) return
    const max_storage_bytes =
      storageDraft === null ? srvSettings.max_storage_bytes : Math.round(Number(storageDraft) * GB)
    const max_file_size_bytes =
      fileDraft === null ? srvSettings.max_file_size_bytes : Math.round(Number(fileDraft) * GB)
    if (
      !Number.isSafeInteger(max_storage_bytes) ||
      max_storage_bytes < 0 ||
      !Number.isSafeInteger(max_file_size_bytes) ||
      max_file_size_bytes <= 0 ||
      !srvSettings.brand_name.trim()
    ) {
      showToast(t('settings.invalidServerForm'), { tone: 'danger' })
      return
    }
    setSavingSrv(true)
    try {
      const updated = await api.adminPatchSettings({
        max_storage_bytes,
        max_file_size_bytes,
        brand_name: srvSettings.brand_name.trim(),
        master_mode: srvSettings.master_mode,
        max_concurrent_uploads: srvSettings.max_concurrent_uploads,
        max_concurrent_downloads: srvSettings.max_concurrent_downloads,
      })
      setSrvSettings(updated)
      setStorageDraft(null)
      setFileDraft(null)
      void refreshAdminState()
      showToast(t('settings.serverSavedToast'))
    } catch (err) {
      showToast(translateError(err, t, 'members.saveFailed'), { tone: 'danger' })
    } finally {
      setSavingSrv(false)
    }
  }

  const runCleanup = async () => {
    setMaintBusy(true)
    try {
      const rep = await api.adminCleanup()
      void refreshAdminState()
      showToast(
        t('settings.cleanupToast', { items: rep.cleaned_items, size: formatBytes(rep.reclaimed_bytes) }) +
          (rep.failed_unlinks ? t('settings.cleanupFailedUnlinks', { count: rep.failed_unlinks }) : ''),
        { tone: rep.failed_unlinks ? 'danger' : 'success' },
      )
    } catch (err) {
      showToast(translateError(err, t, 'settings.cleanupFailed'), { tone: 'danger' })
    } finally {
      setMaintBusy(false)
    }
  }

  const runBackup = async () => {
    setMaintBusy(true)
    try {
      const rep = await api.adminBackup()
      showToast(t('settings.backupToast', { name: rep.filename, size: formatBytes(rep.size) }))
    } catch (err) {
      showToast(translateError(err, t, 'settings.backupFailed'), { tone: 'danger' })
    } finally {
      setMaintBusy(false)
    }
  }

  return (
    <section className="page in settings-view">
      <div className="between">
        <h1>{t('settings.title')}</h1>
        <button type="button" className="alt" onClick={() => void onLogout()}>
          <LogOut /> {t('common.signOut')}
        </button>
      </div>

      {isOwner && (
        <div className="filters" role="group" aria-label={t('settings.tabsAria')} style={{ marginTop: 12 }}>
          <button
            type="button"
            className={tab === 'account' ? 'active' : ''}
            aria-pressed={tab === 'account'}
            onClick={() => setTab('account')}
          >
            {t('settings.tabAccount')}
          </button>
          <button
            type="button"
            className={tab === 'server' ? 'active' : ''}
            aria-pressed={tab === 'server'}
            onClick={() => setTab('server')}
          >
            {t('settings.tabServer')}
          </button>
        </div>
      )}

      {tab === 'account' || !isOwner ? (
        <div key="account" className="preferences">
          <div className="settings-card account-volume">
            <div className="setting-title">
              <h2>{t('settings.personalSpace')}</h2>
              <small>
                {auth.username} · {isOwner ? t('common.owner') : t('common.member')}
              </small>
              {isOwner && diskStats && (
                <button type="button" className="muted" onClick={() => setTab('server')}>
                  {t('settings.hostDiskBtn')}
                </button>
              )}
            </div>
            <StorageBreakdown />
          </div>

          <div className="settings-card">
            <h2>{t('settings.languageTitle')}</h2>
            <p className="note">{t('settings.languageHint')}</p>
            <LocaleSwitcher variant="inline" />
          </div>

          <form className="settings-card" onSubmit={submitPassword}>
            <h2>{t('settings.changePassword')}</h2>
            <div className="settings-grid">
              <label className="sf-label">
                {t('settings.currentPassword')}
                <input
                  type="password"
                  autoComplete="current-password"
                  value={curPw}
                  onChange={(e) => setCurPw(e.target.value)}
                  required
                />
              </label>
              <label className="sf-label">
                {t('settings.newPassword')}
                <input
                  type="password"
                  autoComplete="new-password"
                  minLength={8}
                  maxLength={128}
                  value={newPw}
                  onChange={(e) => setNewPw(e.target.value)}
                  required
                />
              </label>
            </div>
            <div className="acts" style={{ marginTop: 16 }}>
              <button type="submit" className="primary" disabled={pwBusy}>
                {pwBusy ? t('common.saving') : t('settings.updatePassword')}
              </button>
            </div>
          </form>

          <div className="settings-card">
            <h2>{t('settings.twoFactor')}</h2>
            {auth.totp_enabled ? (
              <>
                <p className="note">{t('settings.twoFactorEnabledDesc')}</p>
                <div className="acts" style={{ alignItems: 'flex-end', flexWrap: 'wrap' }}>
                  <label className="sf-label" style={{ flex: 1, marginTop: 0 }}>
                    {t('settings.confirmDisablePw')}
                    <input
                      type="password"
                      value={disable2FAPw}
                      autoComplete="current-password"
                      onChange={(e) => setDisable2FAPw(e.target.value)}
                    />
                  </label>
                  <button
                    type="button"
                    className="danger"
                    disabled={twoBusy || !disable2FAPw}
                    onClick={() => void disable2FA()}
                  >
                    {t('settings.disable2FA')}
                  </button>
                </div>
              </>
            ) : totpSecret ? (
              <>
                <p className="note">{t('settings.enroll2FAHint')}</p>
                <div className="block">
                  <b style={{ fontFamily: 'monospace', letterSpacing: 2 }}>{totpSecret}</b>
                </div>
                <div className="acts" style={{ alignItems: 'flex-end', marginTop: 12 }}>
                  <label className="sf-label" style={{ flex: 1, marginTop: 0 }}>
                    {t('settings.totpCodeLabel')}
                    <input
                      type="text"
                      inputMode="numeric"
                      maxLength={6}
                      value={totpCode}
                      onChange={(e) => setTotpCode(e.target.value)}
                    />
                  </label>
                  <button
                    type="button"
                    className="muted"
                    disabled={twoBusy}
                    onClick={() => {
                      setTotpSecret('')
                      setTotpCode('')
                    }}
                  >
                    {t('common.cancel')}
                  </button>
                  <button
                    type="button"
                    className="primary"
                    disabled={twoBusy || !/^\d{6}$/.test(totpCode)}
                    onClick={() => void confirm2FA()}
                  >
                    {t('settings.confirmEnable2FA')}
                  </button>
                </div>
              </>
            ) : (
              <>
                <p className="note">{t('settings.twoFactorDisabledDesc')}</p>
                <button type="button" className="alt" disabled={twoBusy} onClick={() => void start2FA()}>
                  <ShieldCheck /> {t('settings.setup2FABtn')}
                </button>
              </>
            )}
          </div>

          <div className="settings-card">
            <div className="setting-title">
              <h2>{t('settings.devicesTitle')}</h2>
              {!sessionLoading && !sessionFailed && (
                <small>{t('settings.sessionsCount', { count: sessions.length })}</small>
              )}
              {sessions.length > 1 && (
                <button
                  type="button"
                  className="muted neg"
                  disabled={sessionBusy}
                  onClick={() => void revokeSession()}
                >
                  {t('settings.signOutOthers')}
                </button>
              )}
            </div>
            <div className="device-list">
              {sessionLoading && !sessions.length && <small role="status">{t('settings.loadingDevices')}</small>}
              {sessionFailed && (
                <div role="alert" className="settings-retry">
                  {t('settings.devicesLoadFailed')}
                  <button className="muted" onClick={() => void loadSessions()}>
                    {t('common.retry')}
                  </button>
                </div>
              )}
              {sessions.map((s) => (
                <div className="device" key={s.id}>
                  <div>
                    <b style={{ fontSize: 14 }}>
                      {s.current ? t('settings.currentDevicePrefix') : ''}
                      {s.ip_prefix || t('settings.localConnection')}
                    </b>
                    <small style={{ display: 'block' }}>
                      {s.user_agent ? s.user_agent.slice(0, 72) : t('settings.browserFallback')} ·{' '}
                      {t('settings.lastActive', { time: formatRelativeTime(s.last_seen_at, locale) })}
                    </small>
                  </div>
                  <button
                    type="button"
                    className="muted neg"
                    disabled={sessionBusy}
                    onClick={() => void revokeSession(s.id)}
                  >
                    {s.current ? t('settings.signOutDevice') : t('settings.kickDevice')}
                  </button>
                </div>
              ))}
            </div>
          </div>
        </div>
      ) : (
        <div className="preferences" key="server">
          <div className="settings-card">
            <h2>{t('settings.hostDiskTitle')}</h2>
            {diskStats ? (
              <HostStorage disk={diskStats} />
            ) : (
              <div className="settings-retry">
                {t('settings.waitingDisk')}
                <button className="muted" onClick={() => void refreshAdminState()}>
                  {t('common.reload')}
                </button>
              </div>
            )}
          </div>
          {!srvSettings &&
            (serverFailed ? (
              <div role="alert" className="settings-retry">
                {t('settings.serverLoadFailed')}
                <button className="muted" onClick={() => void fetchServer()}>
                  {t('common.retry')}
                </button>
              </div>
            ) : (
              <small role="status">{t('settings.loadingServer')}</small>
            ))}

          {srvSettings && (
            <form className="settings-card" onSubmit={saveServerSettings}>
              <div className="setting-title">
                <h2>{t('settings.runtimeTitle')}</h2>
                <small>{t('settings.effectiveImmediately')}</small>
              </div>
              <fieldset className="settings-grid" disabled={savingSrv}>
                <label className="sf-label">
                  {t('settings.fieldMasterMode')}
                  <select
                    value={srvSettings.master_mode}
                    onChange={(e) =>
                      setSrvSettings({
                        ...srvSettings,
                        master_mode: e.target.value as RuntimeSettings['master_mode'],
                      })
                    }
                  >
                    <option value="normal">{t('settings.modeNormal')}</option>
                    <option value="pause_uploads">{t('settings.modePauseUploads')}</option>
                    <option value="maintenance">{t('settings.modeMaintenance')}</option>
                  </select>
                </label>
                <label className="sf-label">
                  {t('settings.fieldBrandName')}
                  <input
                    type="text"
                    maxLength={40}
                    required
                    value={srvSettings.brand_name}
                    onChange={(e) => setSrvSettings({ ...srvSettings, brand_name: e.target.value })}
                  />
                </label>
                <label className="sf-label">
                  {t('settings.fieldMaxStorage')}
                  <input
                    type="number"
                    min={0}
                    step="any"
                    required
                    value={storageDraft ?? String(srvSettings.max_storage_bytes / GB)}
                    onChange={(e) => setStorageDraft(e.target.value)}
                  />
                </label>
                <label className="sf-label">
                  {t('settings.fieldMaxFile')}
                  <input
                    type="number"
                    min={0}
                    step="any"
                    required
                    value={fileDraft ?? String(srvSettings.max_file_size_bytes / GB)}
                    onChange={(e) => setFileDraft(e.target.value)}
                  />
                </label>
                <label className="sf-label">
                  {t('settings.fieldMaxUploads')}
                  <input
                    type="number"
                    min={1}
                    max={64}
                    value={srvSettings.max_concurrent_uploads}
                    onChange={(e) =>
                      setSrvSettings({
                        ...srvSettings,
                        max_concurrent_uploads: Math.max(1, Number(e.target.value)),
                      })
                    }
                  />
                </label>
                <label className="sf-label">
                  {t('settings.fieldMaxDownloads')}
                  <input
                    type="number"
                    min={1}
                    max={128}
                    value={srvSettings.max_concurrent_downloads}
                    onChange={(e) =>
                      setSrvSettings({
                        ...srvSettings,
                        max_concurrent_downloads: Math.max(1, Number(e.target.value)),
                      })
                    }
                  />
                </label>
              </fieldset>
              <div className="acts" style={{ marginTop: 18 }}>
                <button type="submit" className="primary" disabled={savingSrv}>
                  {savingSrv ? t('common.saving') : t('settings.saveServerBtn')}
                </button>
              </div>
            </form>
          )}

          <div className="settings-card">
            <h2>{t('settings.maintenanceTitle')}</h2>
            <p className="note">
              {t('settings.maintenanceNote')}
              <code>deploy/backup-full.sh</code>
              {t('settings.maintenanceNoteAfter')}
            </p>
            <div className="acts" style={{ flexWrap: 'wrap' }}>
              <button type="button" className="alt" disabled={maintBusy} onClick={() => void runBackup()}>
                <Database /> {t('settings.backupNow')}
              </button>
              <button type="button" className="alt" disabled={maintBusy} onClick={() => void runCleanup()}>
                <Trash2 /> {t('settings.cleanupNow')}
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  )
}
