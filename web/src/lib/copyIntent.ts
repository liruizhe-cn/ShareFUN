import { createTranslator, getActiveLocale, type Locale } from './i18n'

// Keep only the requested value in the open sheet. Never read or store the clipboard.
export type Intent = { id: string; text: string; label: string }
export type VerifyResult = { ok: boolean; error: boolean; message: string }

export function verifyPasteDetail(
  value: string,
  wanted: Intent | null,
  valid: Intent[],
  locale: Locale = getActiveLocale(),
): VerifyResult {
  const t = createTranslator(locale)
  const pasted = value.replace(/\r\n/g, '\n')
  const match = valid.find((x) => x.text === pasted && pasted.length)
  if (!wanted) {
    return {
      ok: false,
      error: !match,
      message: match
        ? t('verify.noTargetMatched', { label: match.label })
        : t('verify.unrecognized'),
    }
  }
  if (!valid.some((x) => x.id === wanted.id && x.text === wanted.text)) {
    return { ok: false, error: true, message: t('verify.outdated') }
  }
  if (match && match.id === wanted.id && wanted.text === pasted) {
    return { ok: true, error: false, message: t('verify.passed', { label: wanted.label }) }
  }
  return {
    ok: false,
    error: true,
    message: match
      ? t('verify.mismatchOther', { wanted: wanted.label, actual: match.label })
      : t('verify.mismatchUnknown', { wanted: wanted.label }),
  }
}

export function verifyPaste(
  value: string,
  wanted: Intent | null,
  valid: Intent[],
  locale: Locale = getActiveLocale(),
): string {
  return verifyPasteDetail(value, wanted, valid, locale).message
}
