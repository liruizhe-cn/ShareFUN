import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal, flushSync } from 'react-dom'
import { ActivityCenter } from './components/ActivityCenter'
import { QuickFind } from './components/QuickFind'
import { LocaleSwitcher } from './components/LocaleSwitcher'
import { isApple, getTaskLabel } from './lib/transferView'
import {
  Search,
  ChevronDown,
  ChevronRight,
  Compass,
  Globe,
  LogOut,
  Moon,
  Settings2,
  Sun,
  Users,
} from 'lucide-react'
import type { AuthMe, TransferMode } from './types'
import { api } from './lib/api'
import { IS_DEMO_MODE } from './lib/demoBackend'
import { buildRoutePath, isGuestRoute, parseRoute, type AppRoute } from './lib/router'
import { TransferStoreProvider, useTransferStore } from './lib/transferStore'
import { formatBytes } from './lib/format'
import { getLocaleOption, useI18n } from './lib/i18n'
import { BrandMark } from './components/BrandMark'
import { DialogSheet } from './components/DialogSheet'
import { StudioPage } from './pages/StudioPage'
import { LibraryPage } from './pages/LibraryPage'
import { MembersPage } from './pages/MembersPage'
import { SettingsPage } from './pages/SettingsPage'
import { LoginPage } from './pages/LoginPage'
import { SetupPage } from './pages/SetupPage'
import { InviteActivatePage } from './pages/InviteActivatePage'
import { GuestPage } from './pages/GuestPage'
import { WelcomePage } from './pages/WelcomePage'

type ThemePref = 'system' | 'light' | 'dark'

function resolveDark(pref: ThemePref): boolean {
  if (pref === 'dark') return true
  if (pref === 'light') return false
  return window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
}

function applyThemeToDOM(pref: ThemePref): boolean {
  const isDark = resolveDark(pref)
  document.documentElement.classList.toggle('dark', isDark)
  document.documentElement.setAttribute('data-theme', isDark ? 'dark' : 'light')
  return isDark
}

function WorkspaceShell({
  auth,
  route,
  brandName,
  brandSubtitle,
  dark,
  onToggleTheme,
  onNavigate,
  onAuthChanged,
  onLogout,
}: {
  auth: AuthMe
  route: AppRoute
  brandName: string
  brandSubtitle: string
  dark: boolean
  onToggleTheme: () => void
  onNavigate: (r: AppRoute, replace?: boolean) => void
  onAuthChanged: () => Promise<void>
  onLogout: () => Promise<void>
}) {
  const { locale, t } = useI18n()
  const { syncError, refreshAdminState, userUsage, quotaBytes, tasksBySpace, toast, dismissToast } =
    useTransferStore()
  const [personalOpen, setPersonalOpen] = useState(false)
  const [langPickerOpen, setLangPickerOpen] = useState(false)
  const [queueOpen, setQueueOpen] = useState(false)

  const [findOpen, setFindOpen] = useState(false)
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k' && !e.isComposing) {
        if (document.querySelector('dialog[open]') && !findOpen) return
        e.preventDefault()
        setFindOpen((open) => !open)
      }
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  }, [findOpen])

  const isOwner = auth.role === 'owner'
  const avatarChar = Array.from(auth.username || 'U')[0]?.toUpperCase() || 'U'
  const usedBytes = userUsage?.logical_used_bytes ?? auth.usage?.logical_used_bytes ?? 0
  const capBytes = quotaBytes !== -1 ? quotaBytes : (auth.limits?.quota_bytes ?? -1)
  const currentLocaleLabel = getLocaleOption(locale).nativeLabel

  const { pauseTask, resumeTask, cancelTask } = useTransferStore()
  const activeTasks = Object.entries(tasksBySpace)
    .flatMap(([sid, tasks]) => tasks.map((task) => ({ ...task, sid })))
    .filter((task) => task.state !== 'ready' && task.state !== 'cancelled')

  return (
    <>
      <header className="sf-header site-header">
        <button type="button" className="brand" onClick={() => onNavigate({ kind: 'studio', mode: 'send' })}>
          <BrandMark size={35} />
          <span>{brandName}</span>
        </button>

        <nav className="nav" aria-label={t('nav.mainLabel')}>
          <button
            type="button"
            className={route.kind === 'studio' ? 'active' : ''}
            onClick={() =>
              onNavigate({ kind: 'studio', mode: route.kind === 'studio' ? route.mode : 'send' })
            }
          >
            {t('nav.transfer')}
          </button>
          <button
            type="button"
            className={route.kind === 'files' ? 'active' : ''}
            onClick={() => onNavigate({ kind: 'files', view: 'all' })}
          >
            {t('nav.files')}
          </button>
          {isOwner && (
            <button
              type="button"
              className={route.kind === 'members' ? 'active' : ''}
              onClick={() => onNavigate({ kind: 'members' })}
            >
              {t('nav.members')}
            </button>
          )}
        </nav>

        <div className="right">
          <button
            type="button"
            className="quick-find"
            aria-label={t('nav.quickFind')}
            title={t('nav.quickFind')}
            onClick={() => setFindOpen(true)}
          >
            <Search />
            <kbd>{isApple() ? '⌘ K' : 'Ctrl K'}</kbd>
          </button>
          <ActivityCenter
            user={auth.user_id || ''}
            brandName={brandName}
            go={(spaceId) => onNavigate({ kind: 'files', view: 'all', spaceId })}
          />
          {activeTasks.length > 0 && (
            <button
              type="button"
              className="queue-pill"
              onClick={() => setQueueOpen(true)}
              aria-label={t('nav.viewTasksAria', { count: activeTasks.length })}
            >
              <span className="queue-dot" />
              <span>{t('nav.tasksCount', { count: activeTasks.length })}</span>
            </button>
          )}
          <LocaleSwitcher variant="icon" className="lang-icon-btn" />
          <button
            type="button"
            className="icon theme-icon-btn"
            aria-label={t('common.toggleTheme')}
            title={t('common.toggleTheme')}
            onClick={onToggleTheme}
          >
            {dark ? <Sun /> : <Moon />}
          </button>
          <button
            type="button"
            className="avatar-btn"
            aria-label={t('nav.personalMenu')}
            title={t('nav.personalMenu')}
            onClick={() => setPersonalOpen(true)}
          >
            <span className="avatar">{avatarChar}</span>
            <ChevronDown />
          </button>
        </div>
      </header>

      {syncError && (
        <div className="sync-banner" role="alert">
          {syncError} <button onClick={() => void refreshAdminState()}>{t('app.resync')}</button>
        </div>
      )}
      <main className="workspace-main" key={route.kind}>
        {route.kind === 'studio' && (
          <StudioPage
            auth={auth}
            mode={route.mode}
            dark={dark}
            onModeChange={(m: TransferMode, replace?: boolean) =>
              onNavigate({ kind: 'studio', mode: m }, replace)
            }
            onOpenLibrary={() => onNavigate({ kind: 'files', view: 'all' })}
            onOpenSpaceDetail={(spaceId) => onNavigate({ kind: 'files', view: 'all', spaceId })}
          />
        )}
        {route.kind === 'files' && (
          <LibraryPage
            auth={auth}
            initialView={route.view}
            spaceId={route.spaceId}
            onNavigateNew={() => onNavigate({ kind: 'studio', mode: 'send' })}
            onOpenSpace={(spaceId) => onNavigate({ kind: 'files', view: 'all', spaceId })}
            onBackToList={() => onNavigate({ kind: 'files', view: 'all' })}
            onViewChange={(view) => onNavigate({ kind: 'files', view })}
          />
        )}
        {route.kind === 'members' && isOwner && (
          <MembersPage auth={auth} onOpenPersonal={() => setPersonalOpen(true)} />
        )}
        {route.kind === 'settings' && (
          <SettingsPage auth={auth} onAuthChanged={onAuthChanged} onLogout={onLogout} />
        )}
      </main>

      <footer className="sf-footer">
        <span>
          {brandName}
          {brandSubtitle ? ` ${brandSubtitle}` : ''}
        </span>
        <span className="footer-right-group">
          <button type="button" className="footer-link-btn" onClick={() => onNavigate({ kind: 'welcome' })}>
            {t('common.welcomePreview')}
          </button>
          <span>
            ShareFUN <span className="version">2.0</span>
          </span>
        </span>
      </footer>

      {findOpen && <QuickFind auth={auth} close={() => setFindOpen(false)} go={onNavigate} />}

      <DialogSheet
        open={personalOpen}
        title={auth.username || t('common.account')}
        onClose={() => {
          setPersonalOpen(false)
          setLangPickerOpen(false)
        }}
      >
        <p>
          {t('nav.personalSummary', {
            role: isOwner ? t('common.owner') : t('common.member'),
            used: formatBytes(usedBytes),
          })}
          {capBytes >= 0
            ? t('nav.personalQuotaCap', { cap: formatBytes(capBytes) })
            : t('nav.personalQuotaUnlimited')}
        </p>

        <button
          type="button"
          className="wide"
          onClick={() => {
            onToggleTheme()
            setPersonalOpen(false)
          }}
        >
          {dark ? <Sun /> : <Moon />}
          <span>{dark ? t('common.switchToLight') : t('common.switchToDark')}</span>
          <ChevronRight />
        </button>

        <button
          type="button"
          className="wide"
          aria-expanded={langPickerOpen}
          onClick={() => setLangPickerOpen((v) => !v)}
        >
          <Globe />
          <span>{t('common.language')}</span>
          <small style={{ marginLeft: 'auto', marginRight: 6 }}>{currentLocaleLabel}</small>
          <ChevronRight />
        </button>
        {langPickerOpen && (
          <div style={{ paddingBottom: 10 }}>
            <LocaleSwitcher variant="inline" />
          </div>
        )}

        <button
          className="wide"
          type="button"
          onClick={() => {
            setPersonalOpen(false)
            setFindOpen(true)
          }}
        >
          <Search /> {t('nav.quickFind')} <ChevronRight />
        </button>

        <button
          className="wide"
          type="button"
          onClick={() => {
            setPersonalOpen(false)
            onNavigate({ kind: 'welcome' })
          }}
        >
          <Compass /> {t('common.welcomePreview')} <ChevronRight />
        </button>

        {isOwner && (
          <button
            type="button"
            className="wide"
            onClick={() => {
              setPersonalOpen(false)
              onNavigate({ kind: 'members' })
            }}
          >
            <Users />
            <span>{t('nav.manageMembers')}</span>
            <ChevronRight />
          </button>
        )}

        <button
          type="button"
          className="wide"
          onClick={() => {
            setPersonalOpen(false)
            onNavigate({ kind: 'settings' })
          }}
        >
          <Settings2 />
          <span>{isOwner ? t('nav.ownerSettings') : t('nav.memberSettings')}</span>
          <ChevronRight />
        </button>

        <button
          type="button"
          className="wide neg"
          onClick={() => {
            setPersonalOpen(false)
            void onLogout()
          }}
        >
          <LogOut />
          <span>{t('common.signOut')}</span>
        </button>
      </DialogSheet>

      <DialogSheet open={queueOpen} title={t('nav.taskQueueTitle')} onClose={() => setQueueOpen(false)}>
        {activeTasks.length === 0 ? (
          <p>{t('nav.noActiveTasks')}</p>
        ) : (
          <div className="rows">
            {activeTasks.map((task) => (
              <div className="row" style={{ gridTemplateColumns: 'minmax(0,1fr) auto' }} key={task.localId}>
                <div className="ellipsis">
                  <b style={{ display: 'block', fontSize: 14 }} className="ellipsis">
                    {task.name}
                  </b>
                  <small>
                    {Math.round(task.percentage)}% · {formatBytes(task.uploadedBytes)} /{' '}
                    {formatBytes(task.size)}
                  </small>
                </div>
                <div className="line task-actions">
                  <span className={'status ' + (task.state === 'error' ? 'bad' : 'wait')}>
                    {getTaskLabel(task.state, locale)}
                  </span>
                  {task.state === 'uploading' ? (
                    <button onClick={() => pauseTask(task.sid, task.localId)}>{t('common.pause')}</button>
                  ) : (
                    (task.state.startsWith('paused') || task.state === 'error') && (
                      <button onClick={() => resumeTask(task.sid, task.localId)}>{t('common.resume')}</button>
                    )
                  )}
                  {task.state !== 'verifying' && (
                    <button className="neg" onClick={() => cancelTask(task.sid, task.localId)}>
                      {t('common.cancel')}
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </DialogSheet>

      {toast &&
        createPortal(
          <div className={`sf-toast ${toast.tone === 'danger' ? 'danger' : ''}`} role="status">
            <span>{toast.message}</span>
            {toast.actionLabel && toast.onAction && (
              <button
                type="button"
                onClick={() => {
                  toast.onAction?.()
                  dismissToast()
                }}
              >
                {toast.actionLabel}
              </button>
            )}
          </div>,
          Array.from(document.querySelectorAll('dialog[open]')).at(-1) || document.body,
        )}
    </>
  )
}

function readCurrentRoute(): AppRoute {
  if (IS_DEMO_MODE) {
    const raw = window.location.hash.replace(/^#/, '') || '/'
    const qIdx = raw.indexOf('?')
    const pathname = qIdx >= 0 ? raw.slice(0, qIdx) : raw
    const search = qIdx >= 0 ? raw.slice(qIdx) : ''
    return parseRoute(pathname || '/', search)
  }
  return parseRoute(window.location.pathname, window.location.search)
}

export default function App() {
  const { t } = useI18n()
  const afterLogin = useRef<TransferMode>('send')
  const [route, setRoute] = useState<AppRoute>(() => readCurrentRoute())
  const [preview, setPreview] = useState(false)
  const previewNotice = preview && (
    <aside className="preview-notice" aria-label={t('app.previewLabel')}>
      <strong>{t('app.previewLabel')}</strong>
      <span>{t('app.previewDesc')}</span>
    </aside>
  )
  const [brandName, setBrandName] = useState('ShareFUN')
  const [brandSubtitle, setBrandSubtitle] = useState('')
  const [auth, setAuth] = useState<AuthMe>({ authenticated: false, setup_required: false, is_https: false })
  const [offline, setOffline] = useState(false)
  const [logoutError, setLogoutError] = useState(false)
  const [booting, setBooting] = useState(true)
  const [themePref, setThemePref] = useState<ThemePref>(() => {
    let saved: string | null = null
    try {
      saved = localStorage.getItem('sf_theme')
    } catch {
      /* Private browsing */
    }
    return saved === 'light' || saved === 'dark' || saved === 'system' ? saved : 'system'
  })
  const [dark, setDark] = useState<boolean>(() => applyThemeToDOM(themePref))
  const liveAnnounceRef = useRef<HTMLDivElement>(null)

  const announce = useCallback((text: string) => {
    if (liveAnnounceRef.current) {
      liveAnnounceRef.current.textContent = text
    }
  }, [])

  const navigate = useCallback((next: AppRoute, replace = false) => {
    const url = buildRoutePath(next)
    if (IS_DEMO_MODE) {
      const targetHash = `#${url}`
      if (window.location.hash === targetHash && !replace) return
      if (replace) window.history.replaceState(null, '', targetHash)
      else window.history.pushState(null, '', targetHash)
      setRoute(next)
      window.scrollTo({ top: 0, behavior: 'auto' })
      return
    }
    if (url === location.pathname + location.search && !replace) return
    if (replace) window.history.replaceState(null, '', url)
    else window.history.pushState(null, '', url)
    setRoute(next)
    window.scrollTo({ top: 0, behavior: 'auto' })
  }, [])

  useEffect(() => {
    const onPop = () => setRoute(readCurrentRoute())
    window.addEventListener('popstate', onPop)
    if (IS_DEMO_MODE) {
      window.addEventListener('hashchange', onPop)
    }
    return () => {
      window.removeEventListener('popstate', onPop)
      if (IS_DEMO_MODE) {
        window.removeEventListener('hashchange', onPop)
      }
    }
  }, [])

  useEffect(() => {
    setDark(applyThemeToDOM(themePref))
    try {
      localStorage.setItem('sf_theme', themePref)
    } catch {
      /* Keep the in-memory choice. */
    }
    if (themePref === 'system' && window.matchMedia) {
      const mq = window.matchMedia('(prefers-color-scheme: dark)')
      const onChange = () => setDark(applyThemeToDOM('system'))
      mq.addEventListener('change', onChange)
      return () => mq.removeEventListener('change', onChange)
    }
  }, [themePref])

  const toggleTheme = useCallback(() => {
    setThemePref((cur) => (resolveDark(cur) ? 'light' : 'dark'))
  }, [])

  const loadSession = useCallback(async () => {
    try {
      const [pub, me] = await Promise.all([api.publicInfo().catch(() => null), api.authMe()])
      if (pub) {
        setPreview(/-(local|preview)$/.test(pub.version))
        setBrandName(pub.brand_name || 'ShareFUN')
        setBrandSubtitle(pub.brand_subtitle || '')
      }
      setOffline(false)
      setAuth(me)
    } catch {
      setOffline(true)
    } finally {
      setBooting(false)
    }
  }, [])

  useEffect(() => {
    void loadSession()
  }, [loadSession])

  // Route guards: unauthenticated `/` renders WelcomePage; protected paths redirect cleanly
  useEffect(() => {
    if (booting || offline) return
    if (isGuestRoute(route) || route.kind === 'invite') return
    if (auth.setup_required) {
      if (route.kind !== 'setup' && route.kind !== 'welcome' && route.kind !== 'studio') {
        navigate({ kind: 'setup' }, true)
      }
      return
    }
    if (!auth.authenticated) {
      if (route.kind !== 'login' && route.kind !== 'welcome' && route.kind !== 'studio') {
        navigate({ kind: 'login' }, true)
      }
      return
    }
    if (route.kind === 'login' || route.kind === 'setup') {
      navigate({ kind: 'studio', mode: afterLogin.current }, true)
      return
    }
    if (route.kind === 'members' && auth.role !== 'owner') {
      navigate({ kind: 'studio', mode: 'send' }, true)
    }
  }, [booting, offline, auth, route, navigate])

  const showWelcome =
    !booting && !offline && (route.kind === 'welcome' || (!auth.authenticated && route.kind === 'studio'))

  useEffect(() => {
    const suffix = showWelcome
      ? t('title.welcome')
      : route.kind === 'studio'
        ? route.mode === 'receive'
          ? t('title.receive')
          : route.mode === 'relay'
            ? t('title.relay')
            : t('title.send')
        : route.kind === 'files'
          ? t('title.files')
          : route.kind === 'members'
            ? t('title.members')
            : route.kind === 'settings'
              ? t('title.settings')
              : route.kind === 'invite'
                ? t('title.invite')
                : route.kind === 'login'
                  ? t('title.login')
                  : route.kind === 'setup'
                    ? t('title.setup')
                    : t('title.guest')
    document.title = `${brandName} · ${suffix}`
  }, [brandName, route, showWelcome, t])

  const handleLogout = useCallback(async () => {
    try {
      await api.logout()
    } catch {
      setLogoutError(true)
      return
    }
    setLogoutError(false)
    setAuth({ authenticated: false, setup_required: false, is_https: auth.is_https })
    navigate({ kind: 'login' }, true)
  }, [auth.is_https, navigate])

  const handleSessionRevoked = useCallback(() => {
    void loadSession().then(() => {
      navigate({ kind: 'login' }, true)
    })
  }, [loadSession, navigate])

  // Public Guest & Invite Routes
  if (isGuestRoute(route) || route.kind === 'invite') {
    return (
      <>
        {previewNotice}
        <div ref={liveAnnounceRef} className="sr-only" aria-live="polite" />
        <header className="sf-header">
          <div className="brand">
            <BrandMark size={35} />
            <span>{brandName}</span>
          </div>
          <div className="right">
            <LocaleSwitcher variant="pill" />
            <button
              type="button"
              className="icon"
              aria-label={t('common.toggleTheme')}
              title={t('common.toggleTheme')}
              onClick={toggleTheme}
            >
              {dark ? <Sun /> : <Moon />}
            </button>
          </div>
        </header>
        <main>
          {route.kind === 'invite' ? (
            <InviteActivatePage
              key={route.token}
              token={route.token}
              dark={dark}
              onActivated={async () => {
                await loadSession()
                navigate({ kind: 'studio', mode: 'send' }, true)
              }}
              onGoLogin={() => navigate({ kind: 'login' }, true)}
            />
          ) : (
            <GuestPage key={route.token} prefix={route.prefix} token={route.token} dark={dark} />
          )}
        </main>
        <footer className="sf-footer">
          <span>
            {brandName}
            {brandSubtitle ? ` ${brandSubtitle}` : ''}
          </span>
        </footer>
      </>
    )
  }

  if (offline && !auth.authenticated)
    return (
      <main>
        <section className="empty">
          <BrandMark />
          <h2>{t('app.offlineTitle')}</h2>
          <p>{t('app.offlineDesc')}</p>
          <button className="primary" onClick={() => void loadSession()}>
            {t('app.reconnect')}
          </button>
        </section>
      </main>
    )

  if (booting) {
    return (
      <main>
        <div className="empty" style={{ paddingTop: '24vh' }}>
          {t('app.booting', { brand: brandName })}
        </div>
      </main>
    )
  }

  if (showWelcome) {
    return (
      <>
        {previewNotice}
        <WelcomePage
          brandName={brandName}
          brandSubtitle={brandSubtitle}
          dark={dark}
          authenticated={auth.authenticated}
          setupRequired={auth.setup_required}
          onToggleTheme={toggleTheme}
          initialMode={route.kind === 'studio' ? route.mode : afterLogin.current}
          onPrimaryAction={(intent) => {
            afterLogin.current = intent
            const dest: AppRoute = auth.authenticated
              ? { kind: 'studio', mode: intent }
              : auth.setup_required
                ? { kind: 'setup' }
                : { kind: 'login' }
            if (
              document.startViewTransition &&
              !window.matchMedia('(prefers-reduced-motion: reduce)').matches &&
              !document.querySelector('.welcome-root[data-pause=true]') &&
              !document.documentElement.hasAttribute('data-departing')
            ) {
              const html = document.documentElement
              html.setAttribute('data-departing', '')
              try {
                const switchPage = document.startViewTransition(() => flushSync(() => navigate(dest)))
                void switchPage.finished.finally(() => html.removeAttribute('data-departing'))
                return
              } catch {
                html.removeAttribute('data-departing')
              }
            }
            navigate(dest)
          }}
        />
      </>
    )
  }

  if (route.kind === 'setup') {
    return (
      <main>
        <SetupPage
          dark={dark}
          brandName={brandName}
          onToggleTheme={toggleTheme}
          onBackWelcome={() => navigate({ kind: 'welcome' })}
          onCompleted={async () => {
            await loadSession()
            navigate({ kind: 'studio', mode: afterLogin.current }, true)
          }}
        />
      </main>
    )
  }

  if (route.kind === 'login' || !auth.authenticated) {
    return (
      <main>
        <LoginPage
          dark={dark}
          brandName={brandName}
          reasonCode={auth.reason}
          reasonMessage={auth.reason_message}
          isHttps={auth.is_https}
          onToggleTheme={toggleTheme}
          onBackWelcome={() => navigate({ kind: 'welcome' })}
          onSuccess={async () => {
            await loadSession()
            navigate({ kind: 'studio', mode: afterLogin.current }, true)
          }}
        />
      </main>
    )
  }

  return (
    <TransferStoreProvider
      key={auth.user_id}
      authenticated={auth.authenticated}
      userId={auth.user_id}
      onSessionRevoked={handleSessionRevoked}
      announce={announce}
    >
      <div ref={liveAnnounceRef} className="sr-only" aria-live="polite" />
      {previewNotice}
      {logoutError && (
        <div className="sync-banner" role="alert">
          {t('app.logoutUnconfirmed')}{' '}
          <button onClick={() => void handleLogout()}>{t('app.retryLogout')}</button>
        </div>
      )}
      {offline && (
        <div className="sync-banner" role="alert">
          {t('app.accountStale')} <button onClick={() => void loadSession()}>{t('common.retry')}</button>
        </div>
      )}
      <WorkspaceShell
        auth={auth}
        route={route}
        brandName={brandName}
        brandSubtitle={brandSubtitle}
        dark={dark}
        onToggleTheme={toggleTheme}
        onNavigate={navigate}
        onAuthChanged={loadSession}
        onLogout={handleLogout}
      />
    </TransferStoreProvider>
  )
}
