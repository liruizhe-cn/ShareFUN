import { useEffect, useRef, useState } from 'react'
import { Check, ChevronDown, Globe } from 'lucide-react'
import { LOCALES, getLocaleOption, useI18n, type Locale } from '../lib/i18n'
import { DialogSheet } from './DialogSheet'
import './LocaleSwitcher.css'

export function LocaleSwitcher({
  variant = 'pill',
  className = '',
}: {
  variant?: 'pill' | 'icon' | 'inline'
  className?: string
}) {
  const { locale, setLocale, t } = useI18n()
  const [open, setOpen] = useState(false)
  const [mobile, setMobile] = useState(() =>
    typeof window !== 'undefined' ? window.matchMedia('(max-width: 740px)').matches : false,
  )
  const wrapRef = useRef<HTMLDivElement>(null)
  const current = getLocaleOption(locale)

  useEffect(() => {
    const mq = window.matchMedia('(max-width: 740px)')
    const sync = () => setMobile(mq.matches)
    mq.addEventListener('change', sync)
    return () => mq.removeEventListener('change', sync)
  }, [])

  useEffect(() => {
    if (!open || mobile) return
    const onPointerDown = (e: PointerEvent) => {
      if (!wrapRef.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    window.addEventListener('pointerdown', onPointerDown)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      window.removeEventListener('pointerdown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [open, mobile])

  const choose = (code: Locale) => {
    setLocale(code)
    setOpen(false)
  }

  if (variant === 'inline') {
    return (
      <div className={`locale-inline ${className}`.trim()} role="group" aria-label={t('common.switchLanguage')}>
        {LOCALES.map((opt) => (
          <button
            key={opt.code}
            type="button"
            className={opt.code === locale ? 'locale-chip active' : 'locale-chip'}
            aria-pressed={opt.code === locale}
            onClick={() => setLocale(opt.code)}
          >
            {opt.nativeLabel}
          </button>
        ))}
      </div>
    )
  }

  return (
    <div ref={wrapRef} className={`locale-switcher ${className}`.trim()}>
      <button
        type="button"
        className={variant === 'icon' ? 'icon locale-trigger-icon' : 'locale-trigger'}
        aria-label={`${t('common.switchLanguage')} (${current.nativeLabel})`}
        title={`${t('common.switchLanguage')} · ${current.nativeLabel}`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <Globe size={variant === 'icon' ? 19 : 17} />
        {variant === 'pill' && (
          <>
            <span className="locale-trigger-label">{current.shortLabel}</span>
            <ChevronDown size={14} className="locale-trigger-caret" />
          </>
        )}
      </button>

      {open && !mobile && (
        <div className="locale-menu" role="menu" aria-label={t('common.switchLanguage')}>
          {LOCALES.map((opt) => {
            const active = opt.code === locale
            return (
              <button
                key={opt.code}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                className={active ? 'locale-item active' : 'locale-item'}
                onClick={() => choose(opt.code)}
              >
                <span>{opt.nativeLabel}</span>
                {active && <Check size={16} />}
              </button>
            )
          })}
        </div>
      )}

      {mobile && (
        <DialogSheet open={open} title={t('common.language')} onClose={() => setOpen(false)}>
          <div className="locale-sheet-list" role="menu" aria-label={t('common.switchLanguage')}>
            {LOCALES.map((opt) => {
              const active = opt.code === locale
              return (
                <button
                  key={opt.code}
                  type="button"
                  role="menuitemradio"
                  aria-checked={active}
                  className={active ? 'wide locale-sheet-item active' : 'wide locale-sheet-item'}
                  onClick={() => choose(opt.code)}
                >
                  <span>{opt.nativeLabel}</span>
                  {active && <Check size={17} />}
                </button>
              )
            })}
          </div>
        </DialogSheet>
      )}
    </div>
  )
}
