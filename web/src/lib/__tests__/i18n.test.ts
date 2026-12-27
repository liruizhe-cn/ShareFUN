import assert from 'node:assert/strict'
import test from 'node:test'
import zhCN from '../i18n/locales/zh-CN'
import en from '../i18n/locales/en'
import zhTW from '../i18n/locales/zh-TW'
import ja from '../i18n/locales/ja'
import { LOCALES, createTranslator, interpolate, matchBrowserLocale, pluralEn } from '../i18n'
import { ERROR_CODE_MAP, translateError } from '../i18n/errors'
import { ApiError } from '../api'
import { formatDateTime, formatETA, formatRelativeExpiry, formatRelativeTime } from '../format'
import type { Locale, LocaleDict } from '../i18n/types'

const ALL_LOCALES: Record<Locale, LocaleDict> = {
  'zh-CN': zhCN,
  en,
  'zh-TW': zhTW,
  ja,
}

function extractPlaceholders(str: string): string[] {
  let depth = 0
  for (const ch of str) {
    if (ch === '{') depth++
    else if (ch === '}') depth--
    assert.ok(depth >= 0 && depth <= 1, `Unbalanced braces in translation: ${JSON.stringify(str)}`)
  }
  assert.equal(depth, 0, `Unclosed brace in translation: ${JSON.stringify(str)}`)

  const names = new Set<string>()
  for (const match of str.matchAll(/\{([^{}]+)\}/g)) {
    const parts = match[1].split('|')
    assert.ok(
      parts.length === 1 || parts.length === 3,
      `Invalid placeholder/plural token "{${match[1]}}" in ${JSON.stringify(str)}`,
    )
    if (parts.length === 3) {
      assert.ok(parts[1].length > 0 && parts[2].length > 0, `Empty plural form in "{${match[1]}}"`)
    }
    assert.match(parts[0], /^[a-zA-Z0-9_]+$/, `Invalid placeholder name "${parts[0]}"`)
    names.add(parts[0])
  }
  return [...names].sort()
}

test('100% key parity and non-empty values across all 4 locales', () => {
  const baseKeys = Object.keys(zhCN).sort()
  assert.ok(baseKeys.length > 350, `Expected rich dictionary, got ${baseKeys.length} keys`)
  assert.deepEqual(
    LOCALES.map((l) => l.code),
    ['zh-CN', 'en', 'zh-TW', 'ja'],
  )

  for (const [locale, dict] of Object.entries(ALL_LOCALES)) {
    const keys = Object.keys(dict).sort()
    const missing = baseKeys.filter((k) => !(k in dict))
    const extra = keys.filter((k) => !(k in zhCN))
    assert.deepEqual(missing, [], `[${locale}] missing keys: ${missing.join(', ')}`)
    assert.deepEqual(extra, [], `[${locale}] unexpected extra keys: ${extra.join(', ')}`)

    for (const k of baseKeys) {
      const val = dict[k as keyof LocaleDict]
      assert.equal(typeof val, 'string', `[${locale}] ${k} must be a string`)
      assert.ok(val.trim().length > 0, `[${locale}] ${k} must not be empty`)
    }
  }
})

test('100% placeholder parity and balanced syntax across all 4 locales', () => {
  const baseKeys = Object.keys(zhCN) as Array<keyof LocaleDict>
  for (const key of baseKeys) {
    const expected = extractPlaceholders(zhCN[key])
    for (const locale of ['en', 'zh-TW', 'ja'] as const) {
      const actual = extractPlaceholders(ALL_LOCALES[locale][key])
      assert.deepEqual(
        actual,
        expected,
        `[${locale}] placeholder mismatch for "${key}": expected ${JSON.stringify(expected)}, got ${JSON.stringify(actual)}`,
      )
    }
  }
})

test('English locale contains no stray CJK characters', () => {
  for (const [key, val] of Object.entries(en)) {
    assert.equal(
      /[\u4e00-\u9fff\u3040-\u30ff]/.test(val),
      false,
      `[en] key "${key}" contains CJK characters: ${JSON.stringify(val)}`,
    )
  }
})

test('interpolation and English pluralization handle 0, 1, many', () => {
  assert.equal(interpolate('Hello {name}', { name: 'Mori' }), 'Hello Mori')
  assert.equal(interpolate('{count} {count|file|files}', { count: 0 }), '0 files')
  assert.equal(interpolate('{count} {count|file|files}', { count: 1 }), '1 file')
  assert.equal(interpolate('{count} {count|file|files}', { count: 12 }), '12 files')
  assert.equal(pluralEn(1, 'day'), 'day')
  assert.equal(pluralEn(2, 'day'), 'days')
})

test('browser language resolution maps zh-HK/MO/TW -> zh-TW, zh* -> zh-CN, ja* -> ja, else en', () => {
  assert.equal(matchBrowserLocale(['zh-TW']), 'zh-TW')
  assert.equal(matchBrowserLocale(['zh-HK']), 'zh-TW')
  assert.equal(matchBrowserLocale(['zh-MO']), 'zh-TW')
  assert.equal(matchBrowserLocale(['zh-Hant-HK']), 'zh-TW')
  assert.equal(matchBrowserLocale(['zh-CN']), 'zh-CN')
  assert.equal(matchBrowserLocale(['zh-SG']), 'zh-CN')
  assert.equal(matchBrowserLocale(['zh']), 'zh-CN')
  assert.equal(matchBrowserLocale(['ja-JP']), 'ja')
  assert.equal(matchBrowserLocale(['ja']), 'ja')
  assert.equal(matchBrowserLocale(['en-US']), 'en')
  assert.equal(matchBrowserLocale(['fr-FR', 'de-DE']), 'en')
  assert.equal(matchBrowserLocale(['fr-FR', 'zh-HK', 'en-US']), 'zh-TW')
  assert.equal(matchBrowserLocale(['de-DE', 'ja-JP']), 'ja')
})

test('backend ApiError.code mapping covers valid keys and never leaks Chinese to English/Japanese', () => {
  for (const [code, key] of Object.entries(ERROR_CODE_MAP)) {
    assert.ok(key in zhCN, `ERROR_CODE_MAP[${code}] references unknown key "${key}"`)
  }
  const tEn = createTranslator('en')
  const tJa = createTranslator('ja')

  const suspended = new ApiError(403, 'USER_SUSPENDED', '此账号已被管理员停用')
  assert.equal(/[\u4e00-\u9fff]/.test(translateError(suspended, tEn)), false)
  assert.notEqual(translateError(suspended, tJa), suspended.message)

  const wrongCur = new ApiError(401, 'INVALID_PASSWORD', '当前密码不正确')
  const badLen = new ApiError(400, 'INVALID_PASSWORD', '密码长度需为 8-128 位')
  assert.notEqual(translateError(wrongCur, tEn), translateError(badLen, tEn))

  const unknown = new ApiError(418, 'FUTURE_CUSTOM_ERR', 'Custom server detail')
  assert.equal(translateError(unknown, tEn), 'Custom server detail')
})

test('localized formatters produce valid output across all 4 locales', () => {
  const nowSec = Math.floor(Date.now() / 1000)
  for (const locale of ['zh-CN', 'en', 'zh-TW', 'ja'] as const) {
    assert.ok(formatETA(null, locale).length > 0)
    assert.ok(formatETA(0.3, locale).length > 0)
    assert.ok(formatETA(95, locale).length > 0)
    assert.ok(formatRelativeExpiry(null, locale).length > 0)
    assert.ok(formatRelativeExpiry(nowSec - 10, locale).length > 0)
    assert.ok(formatRelativeExpiry(nowSec + 90000, locale).length > 0)
    assert.ok(formatRelativeTime(nowSec - 5, locale).length > 0)
    assert.ok(formatRelativeTime(nowSec - 90000, locale).length > 0)
    assert.ok(formatDateTime(nowSec, locale).length > 0)
    assert.equal(formatDateTime(null, locale), '—')
  }
  assert.equal(/[\u4e00-\u9fff]/.test(formatETA(95, 'en')), false)
  assert.equal(/[\u4e00-\u9fff]/.test(formatRelativeExpiry(nowSec + 90000, 'en')), false)
})
