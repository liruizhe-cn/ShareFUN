import { useEffect, useState } from 'react'
import { ArrowLeft, Moon, Sun } from 'lucide-react'
import { api } from '../lib/api'
import { useI18n } from '../lib/i18n'
import { translateError } from '../lib/i18n/errors'
import { BrandMark } from '../components/BrandMark'
import { LocaleSwitcher } from '../components/LocaleSwitcher'
import { TransferSilk } from '../components/TransferSilk'
import './access.css'

export function SetupPage({
  brandName,
  dark = false,
  onToggleTheme,
  onBackWelcome,
  onCompleted,
}: {
  brandName: string
  dark?: boolean
  onToggleTheme?: () => void
  onBackWelcome?: () => void
  onCompleted: () => Promise<void>
}) {
  const { t } = useI18n()
  const [requiresToken, setRequiresToken] = useState<boolean | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [loadFailed, setLoadFailed] = useState(false)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [setupToken, setSetupToken] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    let active = true
    setLoadFailed(false)
    api
      .setupStatus()
      .then((status) => {
        if (active) setRequiresToken(status.requires_setup_token)
      })
      .catch(() => {
        if (active) setLoadFailed(true)
      })
    return () => {
      active = false
    }
  }, [attempt])

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy || requiresToken === null) return
    setErr('')
    if (password.length < 8) {
      setErr(t('setup.passwordMin8'))
      return
    }
    if (password !== confirmPw) {
      setErr(t('setup.passwordMismatch'))
      return
    }
    setBusy(true)
    try {
      await api.setupInit({
        username: username.trim(),
        password,
        setup_token: requiresToken ? setupToken.trim() : undefined,
      })
      await onCompleted()
    } catch (error) {
      setErr(translateError(error, t, 'setup.failed'))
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
            <TransferSilk dark={dark} mode={'send'} />
          </div>
          <div className="brand">
            <BrandMark size={35} />
            <span>{brandName}</span>
          </div>
        </div>
        <div className="access-form">
          <h1>{t('setup.title')}</h1>
          <p className="lead">{t('setup.lead')}</p>

          {loadFailed && (
            <div className="auth-err" role="alert">
              {t('setup.configLoadFailed')}{' '}
              <button type="button" className="muted" onClick={() => setAttempt((n) => n + 1)}>
                {t('common.reload')}
              </button>
            </div>
          )}
          <form onSubmit={submit}>
            <label className="sf-label">
              {t('setup.ownerUsername')}
              <input
                type="text"
                minLength={2}
                maxLength={64}
                autoComplete="username"
                placeholder={t('setup.usernamePlaceholder')}
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                required
                autoFocus
              />
            </label>
            <label className="sf-label">
              {t('setup.passwordLabel')}
              <input
                type="password"
                autoComplete="new-password"
                minLength={8}
                maxLength={128}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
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
            {requiresToken && (
              <label className="sf-label">
                {t('setup.setupToken')}
                <input
                  type="password"
                  autoComplete="off"
                  value={setupToken}
                  onChange={(e) => setSetupToken(e.target.value)}
                  required
                />
              </label>
            )}
            {err && (
              <div role="alert" className="auth-err">
                {err}
              </div>
            )}
            <div className="acts" style={{ marginTop: 22 }}>
              <button
                type="submit"
                className="primary"
                disabled={busy || requiresToken === null}
                style={{ width: '100%' }}
              >
                {busy
                  ? t('setup.creating')
                  : requiresToken === null && !loadFailed
                    ? t('setup.fetchingConfig')
                    : t('setup.submitBtn')}
              </button>
            </div>
          </form>
        </div>
      </section>
    </>
  )
}
