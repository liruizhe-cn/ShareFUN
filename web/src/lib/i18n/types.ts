import type zhCN from './locales/zh-CN'

export type Locale = 'zh-CN' | 'en' | 'zh-TW' | 'ja'

export interface LocaleOption {
  code: Locale
  htmlLang: string
  nativeLabel: string
  shortLabel: string
}

export const LOCALES: readonly LocaleOption[] = [
  { code: 'zh-CN', htmlLang: 'zh-Hans', nativeLabel: '简体中文', shortLabel: '简' },
  { code: 'en', htmlLang: 'en', nativeLabel: 'English', shortLabel: 'EN' },
  { code: 'zh-TW', htmlLang: 'zh-Hant', nativeLabel: '繁體中文', shortLabel: '繁' },
  { code: 'ja', htmlLang: 'ja', nativeLabel: '日本語', shortLabel: 'JA' },
] as const

export type MessageKey = keyof typeof zhCN
export type LocaleDict = Record<MessageKey, string>

type BaseParam<Token extends string> = Token extends `${infer Name}|${string}` ? Name : Token

export type ExtractParams<S extends string> =
  S extends `${string}{${infer Token}}${infer Rest}`
    ? BaseParam<Token> | ExtractParams<Rest>
    : never

type KeysWithParams<K extends MessageKey> = ExtractParams<(typeof zhCN)[K]>

export type MessageParams<K extends MessageKey> =
  [KeysWithParams<K>] extends [never]
    ? []
    : [params: Record<KeysWithParams<K>, string | number>]

export type TranslateFn = <K extends MessageKey>(key: K, ...args: MessageParams<K>) => string

export interface I18nContextValue {
  locale: Locale
  setLocale: (next: Locale) => void
  t: TranslateFn
}
