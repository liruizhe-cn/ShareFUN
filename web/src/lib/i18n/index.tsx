import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react'
import zhCN from './locales/zh-CN'
import en from './locales/en'
import zhTW from './locales/zh-TW'
import ja from './locales/ja'
import {
  LOCALES,
  type I18nContextValue,
  type Locale,
  type LocaleDict,
  type MessageKey,
  type MessageParams,
  type TranslateFn,
} from './types'

export { LOCALES }
export type { I18nContextValue, Locale, LocaleDict, MessageKey, MessageParams, TranslateFn }

const STORAGE_KEY = 'sf_locale'

const DICTIONARIES: Record<Locale, LocaleDict> = {
  'zh-CN': zhCN,
  en,
  'zh-TW': zhTW,
  ja,
}

export function isLocale(v: unknown): v is Locale {
  return v === 'zh-CN' || v === 'en' || v === 'zh-TW' || v === 'ja'
}

export function pluralEn(count: number, singular: string, plural = `${singular}s`): string {
  return count === 1 ? singular : plural
}

const TOKEN_RE = /\{([^{}]+)\}/g

export function interpolate(template: string, params?: Record<string, string | number>): string {
  if (!params) return template
  return template.replace(TOKEN_RE, (raw, expr: string) => {
    const parts = expr.split('|')
    const key = parts[0]
    const value = params[key]
    if (value === undefined || value === null) return raw
    if (parts.length === 3) {
      return Number(value) === 1 ? parts[1] : parts[2]
    }
    return String(value)
  })
}

export function matchBrowserLocale(languages?: readonly string[]): Locale {
  if (!languages?.length) return 'en'
  for (const raw of languages) {
    const tag = raw.trim().toLowerCase().replace(/_/g, '-')
    if (!tag) continue
    if (
      tag === 'zh-tw' ||
      tag === 'zh-hk' ||
      tag === 'zh-mo' ||
      tag === 'zh-hant' ||
      tag.startsWith('zh-hant-') ||
      tag.startsWith('zh-tw-') ||
      tag.startsWith('zh-hk-') ||
      tag.startsWith('zh-mo-')
    ) {
      return 'zh-TW'
    }
    if (tag === 'zh' || tag.startsWith('zh-')) return 'zh-CN'
    if (tag === 'ja' || tag.startsWith('ja-')) return 'ja'
    if (tag === 'en' || tag.startsWith('en-')) return 'en'
  }
  return 'en'
}

export function resolveInitialLocale(): Locale {
  if (typeof window === 'undefined') return 'zh-CN'
  try {
    const saved = localStorage.getItem(STORAGE_KEY)
    if (isLocale(saved)) return saved
  } catch {
    /* private browsing */
  }
  if (typeof navigator !== 'undefined') {
    const langs = navigator.languages?.length
      ? navigator.languages
      : navigator.language
        ? [navigator.language]
        : []
    return matchBrowserLocale(langs)
  }
  return 'en'
}

export function getLocaleOption(locale: Locale) {
  return LOCALES.find((item) => item.code === locale) || LOCALES[0]
}

let activeLocale: Locale = resolveInitialLocale()

export function getActiveLocale(): Locale {
  return activeLocale
}

export function setActiveLocale(next: Locale) {
  activeLocale = next
}

export function applyLocaleToDOM(locale: Locale) {
  if (typeof document === 'undefined') return
  const meta = getLocaleOption(locale)
  document.documentElement.lang = meta.htmlLang
  document.documentElement.setAttribute('data-locale', locale)
}

export function createTranslator(locale: Locale): TranslateFn {
  const dict = DICTIONARIES[locale] || DICTIONARIES['zh-CN']
  return <K extends MessageKey>(key: K, ...args: MessageParams<K>): string => {
    const template = dict[key] ?? DICTIONARIES['zh-CN'][key] ?? String(key)
    const params = args[0] as Record<string, string | number> | undefined
    return interpolate(template, params)
  }
}

export function translateActive<K extends MessageKey>(key: K, ...args: MessageParams<K>): string {
  return createTranslator(activeLocale)(key, ...args)
}

const I18nContext = createContext<I18nContextValue | null>(null)

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(() => {
    const initial = resolveInitialLocale()
    activeLocale = initial
    applyLocaleToDOM(initial)
    return initial
  })

  const setLocale = useCallback((next: Locale) => {
    activeLocale = next
    applyLocaleToDOM(next)
    setLocaleState(next)
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch {
      /* ignore storage errors */
    }
  }, [])

  useEffect(() => {
    activeLocale = locale
    applyLocaleToDOM(locale)
  }, [locale])

  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === STORAGE_KEY && isLocale(e.newValue)) {
        activeLocale = e.newValue
        applyLocaleToDOM(e.newValue)
        setLocaleState(e.newValue)
      }
    }
    window.addEventListener('storage', onStorage)
    return () => window.removeEventListener('storage', onStorage)
  }, [])

  const t = useMemo(() => createTranslator(locale), [locale])
  const value = useMemo<I18nContextValue>(() => ({ locale, setLocale, t }), [locale, setLocale, t])

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext)
  if (!ctx) {
    return {
      locale: activeLocale,
      setLocale: () => {},
      t: createTranslator(activeLocale),
    }
  }
  return ctx
}
