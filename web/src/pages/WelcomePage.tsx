import { useEffect, useRef, useState } from 'react'
import {
  ArrowDown,
  ArrowUpRight,
  ArrowUp,
  Send,
  Inbox,
  Shuffle,
  Sun,
  Moon,
  Check,
  Pause,
  Play,
} from 'lucide-react'
import type { TransferMode } from '../types'
import { useI18n } from '../lib/i18n'
import { BrandMark } from '../components/BrandMark'
import { LocaleSwitcher } from '../components/LocaleSwitcher'
import { WelcomeHeroCanvas } from '../components/WelcomeHeroCanvas'
import { SendFlowDemo } from '../components/welcome/SendFlowDemo'
import { ReceiveVaultDemo } from '../components/welcome/ReceiveVaultDemo'
import { RelayBridgeDemo } from '../components/welcome/RelayBridgeDemo'
import { WelcomeTrustStrip } from '../components/welcome/WelcomeTrustStrip'
import './welcome.css'

const modes = ['send', 'receive', 'relay'] as const
const icons = { send: Send, receive: Inbox, relay: Shuffle }
const demos = { send: SendFlowDemo, receive: ReceiveVaultDemo, relay: RelayBridgeDemo }

export function WelcomePage({
  brandName,
  brandSubtitle,
  dark,
  authenticated,
  setupRequired,
  onToggleTheme,
  onPrimaryAction,
  demo = false,
  initialMode = 'send',
}: {
  brandName: string
  brandSubtitle: string
  dark: boolean
  authenticated: boolean
  setupRequired: boolean
  onToggleTheme: () => void
  onPrimaryAction: (mode: TransferMode) => void
  demo?: boolean
  initialMode?: TransferMode
}) {
  const { t, locale } = useI18n()
  const [mode, select] = useState<TransferMode>(initialMode)
  const [paused, setPaused] = useState(false)
  const [awake, setAwake] = useState(false)
  const root = useRef<HTMLDivElement>(null)
  const index = modes.indexOf(mode)
  const full = demo
    ? t('welcome.ctaExplore')
    : authenticated
      ? t('welcome.ctaWorkspace')
      : setupRequired
        ? t('welcome.ctaSetup')
        : t('welcome.ctaLogin')
  const mini = demo
    ? t('welcome.demoButton')
    : authenticated
      ? t('welcome.ctaWorkspaceShort')
      : setupRequired
        ? t('welcome.ctaSetupShort')
        : t('welcome.ctaLoginShort')
  const go = () => {
    if (demo) {
      jump('flows')
      return
    }
    onPrimaryAction(mode)
  }
  function jump(id: string) {
    const el = document.getElementById(id)
    if (!el) return
    el.focus({ preventScroll: true })
    el.scrollIntoView({
      block: 'start',
      behavior: paused || matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth',
    })
  }
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || e.isComposing || e.repeat || !['1', '2', '3'].includes(e.key))
        return
      if ((e.target as HTMLElement)?.closest('input,textarea,select,[contenteditable],dialog,[role=menu]'))
        return
      select(modes[Number(e.key) - 1])
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  }, [])
  useEffect(() => {
    const host = root.current!,
      stage = host.querySelector<HTMLElement>('.loom-stage')!,
      scene = host.querySelector<HTMLElement>('.loom-scene')!
    const mq = matchMedia('(prefers-reduced-motion: reduce)')
    let raf = 0
    function read() {
      raf = 0
      const r = stage.getBoundingClientRect()
      const p =
        paused || mq.matches
          ? 0
          : Math.min(1, Math.max(0, -r.top / Math.max(1, r.height - scene.offsetHeight)))
      const q = p * p * (3 - 2 * p)
      scene.style.setProperty('--pull', String(q))
      scene.style.setProperty('--rush', String(Math.min(1, q * 2.6)))
      host.classList.toggle('scrolled', r.top < -24)
      const cover = scene.querySelector<HTMLElement>('.loom-base')!
      if (cover.inert !== q > 0.38) cover.inert = q > 0.38
    }
    function schedule() {
      if (!raf) raf = requestAnimationFrame(read)
    }
    const obs = new IntersectionObserver(
      (entries) =>
        entries.forEach((e) => {
          if (e.isIntersecting) {
            e.target.setAttribute('data-seen', '')
            if (e.target.id === 'flows') setAwake(true)
            obs.unobserve(e.target)
          }
        }),
      { rootMargin: '0px 0px -6% 0px' },
    )
    host.querySelectorAll('[data-reveal]').forEach((el) => obs.observe(el))
    read()
    window.addEventListener('scroll', schedule, { passive: true })
    window.addEventListener('resize', schedule)
    mq.addEventListener('change', schedule)
    return () => {
      obs.disconnect()
      cancelAnimationFrame(raf)
      window.removeEventListener('scroll', schedule)
      window.removeEventListener('resize', schedule)
      mq.removeEventListener('change', schedule)
    }
  }, [paused])
  const selector = (location: string) => (
    <div
      className={'loom-switch ' + location}
      role="group"
      aria-label={t('mode.groupLabel')}
      style={{ '--index': index } as React.CSSProperties}
    >
      <i aria-hidden="true" />
      {modes.map((m, i) => {
        const Glyph = icons[m]
        return (
          <button
            key={m}
            aria-pressed={mode === m}
            aria-keyshortcuts={String(i + 1)}
            onClick={() => select(m)}
          >
            <Glyph size={16} />
            {t(`mode.${m}.short`)}
          </button>
        )
      })}
    </div>
  )
  const Demo = demos[mode]
  const title = brandName || 'ShareFUN'
  const logotype = (
    <span
      className="loom-word"
      style={
        {
          '--len': Math.max(1, [...title].reduce((n, c) => n + (/[^\x00-\x7F]/.test(c) ? 1.65 : 1), 0) / 8),
        } as React.CSSProperties
      }
    >
      {title}
    </span>
  )
  return (
    <div className="welcome-root" ref={root} data-pause={paused} data-mode={mode}>
      <header className="loom-header">
        <button className="loom-brand" onClick={() => jump('opening')}>
          <BrandMark size={32} />
          <span>{title}</span>
        </button>
        <nav aria-label={t('nav.mainLabel')}>
          <button onClick={() => jump('flows')}>{t('welcome.navFlows')}</button>
          <button onClick={() => jump('architecture')}>{t('welcome.navArch')}</button>
        </nav>
        <div className="loom-tools">
          <LocaleSwitcher variant="pill" />
          <button className="loom-icon" aria-label={t('common.toggleTheme')} onClick={onToggleTheme}>
            {dark ? <Sun /> : <Moon />}
          </button>
          <button className="loom-action" onClick={go}>
            <span>{mini}</span>
            <ArrowUpRight />
          </button>
        </div>
      </header>
      <main className="loom-main">
        <section id="opening" tabIndex={-1} className="loom-stage">
          <div className="loom-scene">
            <div className="loom-print">
              <h1>{logotype}</h1>
              <div className="loom-roll">
                <WelcomeHeroCanvas mode={mode} dark={dark} paused={paused} />
              </div>
              <div className="loom-over" aria-hidden="true">
                {logotype}
              </div>
            </div>
            <div className="loom-base">
              <div className="loom-caption" aria-live="polite">
                <div key={mode + locale}>
                  <h2>{t(`welcome.${mode}.title`)}</h2>
                  <p>{t(`welcome.modeDesc.${mode}`)}</p>
                </div>
              </div>
              {selector('on-cover')}
              <div className="loom-explore">
                <button
                  aria-label={paused ? t('welcome.play') : t('welcome.pause')}
                  className="loom-pause"
                  onClick={() => setPaused((p) => !p)}
                >
                  {paused ? <Play /> : <Pause />}
                </button>
                <button
                  className="loom-scroll"
                  onClick={() => jump('flows')}
                  aria-label={t('welcome.ctaExplore')}
                >
                  <ArrowDown />
                </button>
              </div>
            </div>
            <div className="loom-bridge" aria-hidden="true">
              <span>{t('welcome.headline')}</span>
            </div>
          </div>
        </section>
        <section id="flows" tabIndex={-1} className="loom-chapter" data-reveal="">
          <div className="loom-width">
            <div className="loom-chapter-heading">
              <h2>{t('welcome.flowsHeading')}</h2>
              {selector('in-tour')}
            </div>
            <div className="loom-tutorial">
              <div className="loom-instruction" key={mode + locale}>
                <div className="loom-count">
                  <span>0{index + 1}</span>
                  <i />
                  {t(`welcome.${mode}.kicker`)}
                </div>
                <h3>{t(`welcome.${mode}.title`)}</h3>
                <p>{t(`welcome.${mode}.desc`)}</p>
                {[t(`welcome.${mode}.point1`), t(`welcome.${mode}.point2`)].map((point) => (
                  <div className="loom-point" key={point}>
                    <Check size={17} />
                    {point}
                  </div>
                ))}
                {!demo && (
                  <button className="loom-action" onClick={go}>
                    {full}
                    <ArrowUpRight />
                  </button>
                )}
              </div>
              <div className="loom-preview">
                <strong>
                  <i />
                  {t('welcome.demoNote')}
                </strong>
                <div key={mode} className="loom-work">
                  {awake && <Demo />}
                </div>
              </div>
            </div>
          </div>
        </section>
        <WelcomeTrustStrip primaryLabel={full} onPrimaryAction={go} />
      </main>
      <footer className="loom-end">
        <div>
          <BrandMark size={26} />
          <span>{title} 2.0</span>
        </div>
        <small>{brandSubtitle || t('welcome.footerTag')}</small>
        <button onClick={() => jump('opening')} aria-label={t('welcome.top')}>
          <ArrowUp size={19} />
        </button>
      </footer>
    </div>
  )
}
