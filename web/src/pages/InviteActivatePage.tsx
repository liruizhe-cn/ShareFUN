import { useEffect, useState } from 'react'
import type { InvitePreview } from '../types'
import { api, ApiError } from '../lib/api'
import { formatBytes } from '../lib/format'
import { useI18n } from '../lib/i18n'
import { translateError, translateErrorCode } from '../lib/i18n/errors'
import { TransferSilk } from '../components/TransferSilk'
import './access.css'

export function InviteActivatePage({
  token,
  dark,
  onActivated,
  onGoLogin,
}: {
  token: string
  dark: boolean
  onActivated: () => Promise<void>
  onGoLogin: () => void
}) {
  const { t } = useI18n()
  const [preview, setPreview] = useState<InvitePreview | null>(null)
  const [errState, setErrState] = useState<{ code: string; status?: number; fallback?: string } | null>(null)
  const [loading, setLoading] = useState(true)
  const [attempt, setAttempt] = useState(0)
  const [password, setPassword] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [totpCode, setTotpCode] = useState('')
  const [need2FA, setNeed2FA] = useState(false)
  const [formErr, setFormErr] = useState('')
  const [submitting, setSubmitting] = useState(false)

  useEffect(() => {
    let active = true
    setLoading(true)
    setErrState(null)
    api
      .publicGetInvite(token)
      .then((res) => {
        if (active) setPreview(res)
      })
      .catch((e) => {
        if (!active) return
        if (e instanceof ApiError && e.status < 500) {
          setErrState({ code: e.code, status: e.status, fallback: e.message })
        } else {
          setErrState({ code: 'NETWORK_ERR' })
        }
      })
      .finally(() => {
        if (active) setLoading(false)
      })
    return () => {
      active = false
    }
  }, [token, attempt])

  const submitPassword = async (e: React.FormEvent) => {
    e.preventDefault()
    if (submitting) return
    setFormErr('')
    if (password.length < 8) {
      setFormErr(t('setup.passwordMin8'))
      return
    }
    if (password !== confirmPw) {
      setFormErr(t('setup.passwordMismatch'))
      return
    }
    setSubmitting(true)
    try {
      const res = await api.publicConsumeInvite(token, password)
      if (res.requires_2fa) {
        setPassword('')
        setConfirmPw('')
        setNeed2FA(true)
      } else {
        await onActivated()
      }
    } catch (err) {
      setFormErr(translateError(err, t, 'invite.activateFailed'))
    } finally {
      setSubmitting(false)
    }
  }

  const submit2FA = async (e: React.FormEvent) => {
    e.preventDefault()
    if (submitting) return
    setFormErr('')
    setSubmitting(true)
    try {
      await api.verify2FA(totpCode.trim())
      await onActivated()
    } catch (err) {
      setFormErr(translateError(err, t, 'err.invalidTotp'))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <section className="access-shell access-invite in">
      <div className="access-mark" aria-hidden="true">
        <TransferSilk mode={preview?.purpose === 'reset_password' ? 'relay' : 'receive'} dark={dark} />
      </div>
      <div className="access-form">
        {loading ? (
          <>
            <h1>{t('invite.verifyingTitle')}</h1>
            <p>{t('invite.verifyingDesc')}</p>
          </>
        ) : errState ? (
          <>
            <h1>
              {errState.code === 'INVITE_USED'
                ? t('invite.usedTitle')
                : errState.code === 'INVITE_EXPIRED'
                  ? t('invite.expiredTitle')
                  : t('invite.invalidTitle')}
            </h1>
            <p role="alert">
              {errState.code === 'NETWORK_ERR'
                ? t('invite.networkErr')
                : translateErrorCode(errState.code, t, errState.fallback, errState.status)}
            </p>
            <div className="acts">
              {errState.code === 'NETWORK_ERR' && (
                <button type="button" className="primary" onClick={() => setAttempt((n) => n + 1)}>
                  {t('common.retry')}
                </button>
              )}
              <button
                type="button"
                className={errState.code === 'NETWORK_ERR' ? 'alt' : 'primary'}
                onClick={onGoLogin}
              >
                {t('invite.goLogin')}
              </button>
            </div>
          </>
        ) : need2FA ? (
          <>
            <h1>{t('invite.complete2FATitle')}</h1>
            <p>{t('invite.complete2FADesc')}</p>
            <form key="totp" onSubmit={submit2FA}>
              <label className="sf-label">
                {t('auth.totpLabel')}
                <input
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  pattern="[0-9]{6}"
                  maxLength={6}
                  value={totpCode}
                  onChange={(e) => setTotpCode(e.target.value)}
                  required
                  autoFocus
                />
              </label>
              {formErr && (
                <div role="alert" className="auth-err">
                  {formErr}
                </div>
              )}
              <div className="acts" style={{ marginTop: 20 }}>
                <button type="submit" className="primary" disabled={submitting} style={{ width: '100%' }}>
                  {submitting ? t('auth.verifying') : t('invite.verifyAndEnter')}
                </button>
                <button type="button" className="muted" disabled={submitting} onClick={onGoLogin}>
                  {t('invite.goLogin')}
                </button>
              </div>
            </form>
          </>
        ) : preview ? (
          <>
            <h1>
              {preview.purpose === 'reset_password'
                ? t('invite.resetTitle')
                : t('invite.joinTitle', { brand: preview.brand_name || 'ShareFUN' })}
            </h1>
            <p>
              {preview.purpose === 'reset_password'
                ? t('invite.greetingReset', { name: preview.username })
                : t('invite.greetingActivate', {
                    name: preview.username,
                    quota:
                      preview.quota_bytes < 0 ? t('invite.unlimitedQuota') : formatBytes(preview.quota_bytes),
                  })}
            </p>

            {preview.purpose === 'activate' && (
              <ul className="invitation-permissions" aria-label={t('invite.permsAria')}>
                {preview.capabilities.can_send && <li>{t('mode.send.title')}</li>}
                {preview.capabilities.can_receive && <li>{t('mode.receive.short')}</li>}
                {preview.capabilities.can_relay && <li>{t('mode.relay.short')}</li>}
                {preview.capabilities.can_receive && preview.capabilities.can_permanent_receive && (
                  <li>{t('invite.permPermanentReceive')}</li>
                )}
              </ul>
            )}
            <form key="password" onSubmit={submitPassword}>
              <label className="sf-label">
                {t('invite.setPasswordLabel')}
                <input
                  type="password"
                  autoComplete="new-password"
                  minLength={8}
                  maxLength={128}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                  autoFocus
                />
              </label>
              <label className="sf-label">
                {t('setup.confirmPassword')}
                <input
                  type="password"
                  autoComplete="new-password"
                  minLength={8}
                  maxLength={128}
                  value={confirmPw}
                  onChange={(e) => setConfirmPw(e.target.value)}
                  required
                />
              </label>

              {formErr && (
                <div role="alert" className="auth-err">
                  {formErr}
                </div>
              )}

              <div className="acts" style={{ marginTop: 22 }}>
                <button type="submit" className="primary" disabled={submitting} style={{ width: '100%' }}>
                  {submitting
                    ? t('invite.submitting')
                    : preview.purpose === 'reset_password'
                      ? t('invite.saveNewPassword')
                      : t('invite.activateBtn')}
                </button>
              </div>
            </form>

            <small className="foot-note">{t('invite.oneTimeFootNote')}</small>
          </>
        ) : null}
      </div>
    </section>
  )
}
