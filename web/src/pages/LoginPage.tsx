import { useState } from 'react'
import { ArrowLeft, Moon, Sun } from 'lucide-react'
import { api } from '../lib/api'
import { IS_DEMO_MODE } from '../lib/demoBackend'
import { useI18n } from '../lib/i18n'
import { translateError, translateErrorCode } from '../lib/i18n/errors'
import { BrandMark } from '../components/BrandMark'
import { LocaleSwitcher } from '../components/LocaleSwitcher'
import { TransferSilk } from '../components/TransferSilk'
import './access.css'

export function LoginPage({
  brandName,
  dark = false,
  reasonCode,
  reasonMessage,
  isHttps,
  onToggleTheme,
  onBackWelcome,
  onSuccess,
}: {
  brandName: string
  dark?: boolean
  reasonCode?: string
  reasonMessage?: string
  isHttps: boolean
  onToggleTheme?: () => void
  onBackWelcome?: () => void
  onSuccess: () => Promise<void>
}) {
  const isDemoMode = IS_DEMO_MODE
  const { t, locale } = useI18n()
  const [username, setUsername] = useState(isDemoMode ? 'test' : '')
  const [password, setPassword] = useState(isDemoMode ? 'test' : '')
  const [need2FA, setNeed2FA] = useState(false)
  const [totpCode, setTotpCode] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  const resolvedReason = reasonCode
    ? translateErrorCode(reasonCode, t, reasonMessage)
    : reasonMessage

  const submitLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    setErr('')
    setBusy(true)
    try {
      const res = await api.login(username.trim(), password)
      if (res.requires_2fa) {
        setPassword('')
        setNeed2FA(true)
      } else {
        await onSuccess()
      }
    } catch (error) {
      setErr(translateError(error, t, 'auth.loginFailed'))
    } finally {
      setBusy(false)
    }
  }

  const submit2FA = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    setErr('')
    setBusy(true)
    try {
      await api.verify2FA(totpCode.trim())
      await onSuccess()
    } catch (error) {
      setErr(translateError(error, t, 'err.invalidTotp'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <div className="access-topbar">
        {onBackWelcome ? (
          <button type="button" className="muted access-back-btn" onClick={onBackWelcome}>
            <ArrowLeft size={16} />
            <span>{t('common.backHome')}</span>
          </button>
        ) : (
          <span />
        )}
        <div className="right">
          <LocaleSwitcher variant="pill" />
          {onToggleTheme && (
            <button
              type="button"
              className="icon"
              aria-label={t('common.toggleTheme')}
              title={t('common.toggleTheme')}
              onClick={onToggleTheme}
            >
              {dark ? <Sun /> : <Moon />}
            </button>
          )}
        </div>
      </div>
      <section className="access-shell in">
        <div className="access-brand">
          <div className="access-mark" aria-hidden="true">
            <TransferSilk dark={dark} mode={need2FA ? 'receive' : 'relay'} />
          </div>
          <div className="brand">
            <BrandMark size={35} />
            <span>{brandName}</span>
          </div>
        </div>
        <div className="access-form">
          <h1>{need2FA ? t('auth.twoFactorTitle') : t('auth.loginTitle')}</h1>
          <p className="lead">{need2FA ? t('auth.twoFactorLead') : t('auth.loginLead')}</p>

          {resolvedReason && (
            <div role="alert" className="auth-err">
              {resolvedReason}
            </div>
          )}

          {isDemoMode && !need2FA && (
            <div
              style={{
                marginBottom: 16,
                padding: '12px 14px',
                borderRadius: 12,
                border: '1px solid var(--line)',
                background: 'var(--bg-soft)',
                fontSize: 13,
                lineHeight: 1.5,
              }}
            >
              <div style={{ fontWeight: 600, marginBottom: 4 }}>
                {locale === 'ja'
                  ? 'オンラインデモ（GitHub Pages）'
                  : locale === 'en'
                    ? 'Interactive Online Demo (GitHub Pages)'
                    : '在线体验模式（GitHub Pages）'}
              </div>
              <div style={{ opacity: 0.82 }}>
                {locale === 'ja'
                  ? 'デモアカウント：test / test（自動入力済み・ブラウザ内完結）'
                  : locale === 'en'
                    ? 'Demo account: test / test (pre-filled · runs locally in your browser)'
                    : '体验账号：test / 密码：test（已自动填入，所有操作仅在浏览器本地生效）'}
              </div>
            </div>
          )}

          {!need2FA ? (
            <form key="login" onSubmit={submitLogin}>
              <label className="sf-label">
                {t('auth.username')}
                <input
                  type="text"
                  autoComplete="username"
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  required
                  autoFocus
                />
              </label>
              <label className="sf-label">
                {t('auth.password')}
                <input
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                />
              </label>
              {err && (
                <div role="alert" className="auth-err">
                  {err}
                </div>
              )}
              <div className="acts" style={{ marginTop: 22 }}>
                <button type="submit" className="primary" disabled={busy} style={{ width: '100%' }}>
                  {busy ? t('auth.verifying') : t('auth.signIn')}
                </button>
              </div>
            </form>
          ) : (
            <form key="verify" onSubmit={submit2FA}>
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
              {err && (
                <div role="alert" className="auth-err">
                  {err}
                </div>
              )}
              <div className="acts" style={{ marginTop: 22 }}>
                <button type="submit" className="primary" disabled={busy} style={{ width: '100%' }}>
                  {busy ? t('auth.verifying') : t('auth.confirmSignIn')}
                </button>
                <button
                  type="button"
                  className="muted"
                  disabled={busy}
                  onClick={() => {
                    setNeed2FA(false)
                    setErr('')
                    setTotpCode('')
                  }}
                >
                  {t('auth.backToLogin')}
                </button>
              </div>
            </form>
          )}

          {!isHttps && <div className="auth-warn">{t('auth.httpWarning')}</div>}
        </div>
      </section>
    </>
  )
}
