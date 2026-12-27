import { verifyPasteDetail, type Intent, type VerifyResult } from '../lib/copyIntent'
import { useEffect, useState } from 'react'
import {
  ArrowDownToLine,
  ArrowUpFromLine,
  ArrowUpRight,
  Ellipsis,
  Pause,
  Play,
  QrCode,
  RefreshCw,
  Repeat2,
  Unlink,
  FileText,
  Share2,
  Check,
  ClipboardCheck,
} from 'lucide-react'
import type { SpaceDTO, SpaceLinkDTO } from '../types'
import { canShareLink } from '../lib/clipboard'
import { createTranslator, getActiveLocale, useI18n, type Locale } from '../lib/i18n'
import { shareMessage, roomDescription } from '../lib/shareMessage'
import { fileCounts } from '../lib/transferView'
import { CopyLinkButton } from './CopyLinkButton'
import './Handoff.css'

type Action = 'pause' | 'resume' | 'rotate' | 'revoke'
type Props = {
  space: SpaceDTO
  busy: boolean
  passcode?: string
  onAction: (link: SpaceLinkDTO, action: Action) => void
  onQR: (title: string, url: string, onCopy: () => void) => void
}

export function linkLabel(space: SpaceDTO, link: SpaceLinkDTO, locale: Locale = getActiveLocale()) {
  const t = createTranslator(locale)
  if (link.role === 'both') return t('handoff.labelBoth')
  if (space.mode !== 'relay') return link.role === 'upload' ? t('handoff.labelReceive') : t('handoff.labelDownload')
  return link.role === 'upload' ? t('handoff.labelRelayA') : t('handoff.labelRelayB')
}

export function RelayPath({ space }: { space: SpaceDTO }) {
  const { t } = useI18n()
  const { ready, pending, downloads, downloadable } = fileCounts(space)
  const status = (role: 'upload' | 'download') => {
    const link = space.links.find((l) => l.role === role && !l.revoked)
    if (!link || space.status === 'revoked' || (role === 'upload' && space.intake_state === 'closed'))
      return t('handoff.relayStateClosed')
    if (link.paused || space.status === 'paused' || (role === 'upload' && space.intake_state === 'paused'))
      return t('handoff.relayStatePaused')
    if (role === 'upload')
      return pending
        ? t('handoff.relayStateUploading')
        : ready
          ? t('handoff.relayStateSubmitted')
          : t('handoff.relayStateCanUpload')
    if (!downloadable && ready) return t('handoff.relayStateLimitReached')
    if (downloads > 0) return t('handoff.relayStateAccessed')
    return downloadable ? t('handoff.relayStateCanDownload') : t('handoff.relayStateNoFiles')
  }
  return (
    <div className="relay-path" aria-label={t('handoff.relayPathAria')}>
      <div>
        <b>{t('handoff.relayAHead')}</b>
        <small>{status('upload')}</small>
      </div>
      <svg width="100%" height="24" viewBox="0 0 50 24" preserveAspectRatio="none" aria-hidden>
        <path d="M0 12H50" />
        {(pending > 0 || ready > 0) && <path className="flow" d="M0 12H50" />}
      </svg>
      <div>
        <b>{t('studio.readyCount', { count: ready })}</b>
        <small>{pending ? t('handoff.relayPending', { count: pending }) : t('handoff.relayHub')}</small>
      </div>
      <svg width="100%" height="24" viewBox="0 0 50 24" preserveAspectRatio="none" aria-hidden>
        <path d="M0 12H50" />
        {downloads > 0 && <path className="flow" d="M0 12H50" />}
      </svg>
      <div>
        <b>{t('handoff.relayBHead')}</b>
        <small>{status('download')}</small>
      </div>
    </div>
  )
}

export function LinkHandoff({ space, busy, passcode, onAction, onQR }: Props) {
  const { locale, t } = useI18n()
  const [intent, setIntent] = useState<Intent | null>(null)
  const [notice, setNotice] = useState('')
  const [expanded, setExpanded] = useState('')
  const [message, setMessage] = useState('')
  const [include, setInclude] = useState(false)
  const [check, setCheck] = useState<VerifyResult | null>(null)
  const [verify, setVerify] = useState(false)

  const split = space.mode === 'relay' && !space.bidirectional
  const links = space.links
    .filter((l) => !l.revoked)
    .sort((a, b) => Number(a.role === 'download') - Number(b.role === 'download'))
  const { ready, downloadable } = fileCounts(space)
  const stamp = links.map((l) => l.id + ':' + canShareLink(space, l)).join('|')

  useEffect(() => {
    setCheck(null)
    setIntent(null)
    setExpanded('')
    setInclude(false)
    setMessage('')
  }, [stamp, locale])

  const textFor = (l: SpaceLinkDTO) =>
    shareMessage(space, l, include && message === l.id ? passcode : undefined, locale)

  function choose(link: SpaceLinkDTO, doc = false) {
    setCheck(null)
    setNotice('')
    const baseLabel = linkLabel(space, link, locale)
    setIntent({
      id: link.id,
      text: doc ? textFor(link) : link.url,
      label: doc ? t('handoff.messageSuffix', { label: baseLabel }) : baseLabel,
    })
  }

  async function share(link: SpaceLinkDTO) {
    setNotice('')
    if (!canShareLink(space, link)) {
      setNotice(t('handoff.shareExpiredNotice'))
      return
    }
    try {
      await navigator.share({ title: space.title, text: shareMessage(space, link, undefined, locale) })
    } catch (e) {
      if ((e as Error).name !== 'AbortError') setNotice(t('handoff.systemShareUnavailable'))
    }
  }

  function test(e: React.ClipboardEvent) {
    e.preventDefault()
    const pasted = e.clipboardData.getData('text/plain').replace(/\r\n/g, '\n')
    const valid = links
      .filter((l) => canShareLink(space, l))
      .flatMap((l) => {
        const lbl = linkLabel(space, l, locale)
        return [
          { id: l.id, text: l.url, label: lbl },
          { id: l.id, text: textFor(l), label: t('handoff.messageSuffix', { label: lbl }) },
        ]
      })
    setCheck(verifyPasteDetail(pasted, intent, valid, locale))
  }

  return (
    <>
      {split && <RelayPath space={space} />}
      <div className={'handoff' + (split ? ' handoff-split' : '')}>
        {links.map((link) => {
          const up = link.role === 'upload',
            both = link.role === 'both',
            label = linkLabel(space, link, locale)
          const available = canShareLink(space, link)
          const open = expanded === link.id
          const Glyph = both ? Repeat2 : up ? ArrowUpFromLine : ArrowDownToLine
          const instructions = link.paused
            ? t('handoff.instPaused')
            : !available
              ? ready && !downloadable && link.role === 'download'
                ? t('handoff.instExhausted')
                : t('handoff.instUnavailable')
              : both
                ? roomDescription(space, locale)
                : up
                  ? split
                    ? t('handoff.instSplitUpload')
                    : t('handoff.instReceiveUpload')
                  : !ready
                    ? t('handoff.instNotReady')
                    : !downloadable
                      ? t('handoff.instMaxDownloads')
                      : split
                        ? t('handoff.instSplitDownload')
                        : t('handoff.instGuestDownload')
          return (
            <section key={link.id} className="handoff-side" data-role={link.role} aria-label={label}>
              <div className="handoff-role">
                <span className="handoff-direction">
                  <Glyph size={19} />
                </span>
                <div>
                  <b>{label}</b>
                  <small>{instructions}</small>
                </div>
                <button
                  type="button"
                  className="icon"
                  aria-label={t('handoff.manageLinkAria', { label })}
                  title={t('handoff.manageLinkAria', { label })}
                  aria-expanded={open}
                  disabled={busy}
                  onClick={() => {
                    setExpanded(open ? '' : link.id)
                    setMessage('')
                    setInclude(false)
                  }}
                >
                  <Ellipsis />
                </button>
              </div>
              {available && (
                <>
                  <div className="handoff-actions">
                    <CopyLinkButton
                      url={link.url}
                      label={
                        split
                          ? up
                            ? t('handoff.copyRelayA')
                            : t('handoff.copyRelayB')
                          : t('copy.copyNamed', { name: label })
                      }
                      title={t('copy.copyNamed', { name: label })}
                      disabled={busy}
                      expiresAt={space.expires_at}
                      onAttempt={() => choose(link)}
                    />
                    <button
                      className="icon"
                      type="button"
                      title={
                        typeof navigator.share === 'function' ? t('handoff.systemShare') : t('handoff.shareCopy')
                      }
                      aria-label={t('handoff.shareLinkAria', { label })}
                      disabled={busy}
                      onClick={() => {
                        if (typeof navigator.share === 'function') void share(link)
                        else {
                          setMessage(link.id)
                          setInclude(false)
                          setExpanded(open && message === link.id ? '' : link.id)
                        }
                      }}
                    >
                      <Share2 />
                    </button>
                  </div>
                  {open && (
                    <div className="link-extras">
                      <div className="handoff-url" dir="ltr">
                        {link.url}
                      </div>
                      <div className="extra-tools">
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => onQR(label, link.url, () => choose(link))}
                        >
                          <QrCode />
                          {t('handoff.qrCode')}
                        </button>
                        <a href={link.path} target="_blank" rel="noopener noreferrer">
                          <ArrowUpRight />
                          {t('handoff.openLink')}
                        </a>
                      </div>
                      <div className="message-tools">
                        <CopyLinkButton
                          url={textFor(link)}
                          kind="message"
                          label={t('handoff.copyShareMessage')}
                          title={t('handoff.shareMessageTitle', { label })}
                          disabled={busy}
                          expiresAt={space.expires_at}
                          onAttempt={() => choose(link, true)}
                        />
                        <button
                          type="button"
                          aria-expanded={message === link.id}
                          onClick={() => {
                            setCheck(null)
                            setInclude(false)
                            setMessage(message === link.id ? '' : link.id)
                          }}
                        >
                          <FileText size={15} />
                          {message === link.id ? t('studio.collapse') : t('handoff.previewMessage')}
                        </button>
                      </div>
                      {message === link.id && (
                        <div className="message-copy">
                          <div dir="auto">{textFor(link)}</div>
                          {space.has_passcode && passcode && (
                            <label>
                              <input
                                type="checkbox"
                                checked={include}
                                onChange={(e) => {
                                  setCheck(null)
                                  setInclude(e.target.checked)
                                }}
                              />
                              {t('handoff.includePasscode')}
                            </label>
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </>
              )}
              {(open || link.paused) && (
                <div className="handoff-options">
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      setExpanded('')
                      onAction(link, link.paused ? 'resume' : 'pause')
                    }}
                  >
                    {link.paused ? <Play /> : <Pause />}
                    {link.paused ? t('handoff.resumeLink') : t('handoff.pauseLink')}
                  </button>
                  {open && !link.paused && (
                    <button type="button" disabled={busy} onClick={() => onAction(link, 'rotate')}>
                      <RefreshCw />
                      {t('handoff.rotateLink')}
                    </button>
                  )}
                  {open && (
                    <button
                      type="button"
                      disabled={busy}
                      className="neg"
                      onClick={() => onAction(link, 'revoke')}
                    >
                      <Unlink />
                      {t('handoff.revokeLink')}
                    </button>
                  )}
                </div>
              )}
            </section>
          )
        })}
      </div>
      {notice && <small role="status">{notice}</small>}
      {links.some((l) => canShareLink(space, l)) && (
        <div className="clipboard-proof">
          <button
            type="button"
            aria-expanded={verify}
            onClick={() => {
              setCheck(null)
              setVerify(!verify)
            }}
          >
            <ClipboardCheck size={16} />
            {verify ? t('handoff.hideVerify') : t('handoff.verifyClipboard')}
          </button>
          {verify && (
            <>
              <input
                type="text"
                placeholder={t('handoff.pastePlaceholder')}
                aria-label={t('handoff.pasteAria')}
                autoComplete="off"
                onPaste={test}
                onChange={() => {}}
                value=""
              />
              <small role="status" data-error={check?.error || undefined}>
                {check?.ok && <Check size={15} />}
                {check?.message ||
                  (intent
                    ? t('handoff.verifyPending', { label: intent.label })
                    : t('handoff.verifyPrivacyNote'))}
              </small>
            </>
          )}
        </div>
      )}
    </>
  )
}
