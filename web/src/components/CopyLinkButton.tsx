import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Check, Copy, Link2, KeyRound } from 'lucide-react'
import type { SpaceDTO } from '../types'
import { copyToClipboard, getQuickLink } from '../lib/clipboard'
import { useI18n } from '../lib/i18n'
import { useTransferStore } from '../lib/transferStore'
import { DialogSheet } from './DialogSheet'
import './CopyLinkButton.css'

function ManualCopy({
  url,
  title,
  kind = 'link',
  onClose,
}: {
  url: string
  title: string
  kind?: 'link' | 'passcode' | 'message'
  onClose: () => void
}) {
  const { t } = useI18n()
  const field = useRef<HTMLTextAreaElement>(null)
  const select = () => {
    const el = field.current
    if (!el) return
    el.focus({ preventScroll: true })
    el.select()
    el.setSelectionRange(0, el.value.length)
  }
  useEffect(() => {
    const frame = requestAnimationFrame(select)
    return () => cancelAnimationFrame(frame)
  }, [url])
  const subject =
    kind === 'passcode'
      ? t('copy.subjectPasscode')
      : kind === 'message'
        ? t('copy.subjectMessage')
        : t('copy.subjectLink')
  return createPortal(
    <DialogSheet open title={t('copy.manualTitle', { subject })} onClose={onClose}>
      <p>{t('copy.manualGuide')}</p>
      <label className="sf-label manual-copy">
        {title}
        <textarea ref={field} value={url} readOnly rows={3} spellCheck={false} dir="ltr" onClick={select} />
      </label>
      <div className="acts">
        <button type="button" className="alt" onClick={onClose}>
          {t('copy.closeWindow')}
        </button>
        <button type="button" className="primary" onClick={select}>
          {t('copy.selectAll', { subject })}
        </button>
      </div>
    </DialogSheet>,
    document.body,
  )
}

interface CopyProps {
  url: string
  label?: string
  title?: string
  kind?: 'link' | 'passcode' | 'message'
  iconOnly?: boolean
  disabled?: boolean
  expiresAt?: number | null
  onCopied?: () => void
  onAttempt?: () => void
  copiedLabel?: string
}

let currentAttempt = 0

export function CopyLinkButton(props: CopyProps) {
  return <CopyAction key={JSON.stringify([props.url, props.expiresAt, !!props.disabled])} {...props} />
}

function CopyAction({
  url,
  label,
  title,
  kind = 'link',
  iconOnly = false,
  disabled,
  expiresAt,
  onCopied,
  onAttempt,
  copiedLabel,
}: CopyProps) {
  const { t } = useI18n()
  const resolvedLabel = label ?? t('copy.defaultLabel')
  const resolvedTitle = title ?? resolvedLabel
  const [feedback, setFeedback] = useState<'copied' | 'manual' | 'expired' | null>(null)
  const button = useRef<HTMLButtonElement>(null)
  const timer = useRef<number | undefined>(undefined)

  useEffect(() => {
    const clear = () => {
      window.clearTimeout(timer.current)
      setFeedback(null)
    }
    if (feedback === 'copied') {
      timer.current = window.setTimeout(clear, 1800)
      window.addEventListener('sharefun:copy', clear)
    }
    return () => {
      window.clearTimeout(timer.current)
      window.removeEventListener('sharefun:copy', clear)
    }
  }, [feedback])

  const copy = async (source: HTMLButtonElement) => {
    const attempt = ++currentAttempt
    onAttempt?.()
    window.dispatchEvent(new Event('sharefun:copy'))
    if (expiresAt && expiresAt * 1000 <= Date.now()) {
      setFeedback('expired')
      return
    }
    const current = () =>
      attempt === currentAttempt && button.current === source && source.isConnected && !source.disabled
    const ok = await copyToClipboard(url, source, current)
    if (!current()) return
    setFeedback(ok ? 'copied' : 'manual')
    if (ok) onCopied?.()
  }

  const copied = feedback === 'copied'
  const visibleLabel = copied
    ? (copiedLabel ?? t('common.copied'))
    : feedback === 'expired'
      ? t('copy.expired')
      : resolvedLabel
  return (
    <>
      <button
        key={url}
        ref={button}
        type="button"
        className={iconOnly ? 'icon copy-link' : 'primary copy-link'}
        disabled={disabled || !url?.trim() || feedback === 'expired'}
        title={feedback && feedback !== 'manual' ? visibleLabel : resolvedTitle}
        aria-label={iconOnly && !feedback ? resolvedTitle : visibleLabel}
        aria-live="polite"
        data-copied={copied || undefined}
        onClick={(event) => void copy(event.currentTarget)}
      >
        {copied ? <Check /> : iconOnly ? kind === 'passcode' ? <KeyRound /> : <Link2 /> : <Copy />}
        {!iconOnly && visibleLabel}
      </button>
      {feedback === 'manual' && (
        <ManualCopy url={url} title={resolvedTitle} kind={kind} onClose={() => setFeedback(null)} />
      )}
    </>
  )
}

export function QuickLinkButton({ space, onManage }: { space: SpaceDTO; onManage: () => void }) {
  const { t } = useI18n()
  const { showToast } = useTransferStore()
  if (space.trashed_at || space.status === 'expired' || space.status === 'revoked') return null
  const link = getQuickLink(space)
  if (!link) {
    const label =
      space.mode === 'relay' && !space.bidirectional ? t('copy.viewRelayLinks') : t('copy.manageLinks')
    return (
      <button type="button" className="icon" aria-label={label} title={label} onClick={onManage}>
        <Link2 />
      </button>
    )
  }
  const name =
    link.role === 'both'
      ? t('copy.linkBoth')
      : link.role === 'upload'
        ? t('copy.linkUpload')
        : t('copy.linkDownload')
  return (
    <CopyLinkButton
      key={link.id}
      iconOnly
      url={link.url}
      title={t('copy.copyNamed', { name })}
      expiresAt={space.expires_at}
      onCopied={() => showToast(t('copy.copiedToast', { name }), { tone: 'success', durationMs: 1800 })}
    />
  )
}
