import { useEffect, useState } from 'react'
import { Check, Copy, KeyRound, Play, RotateCcw, WifiOff } from 'lucide-react'
import { useI18n } from '../../lib/i18n'

const TOTAL_CHUNKS = 16

export function SendFlowDemo() {
  const { t } = useI18n()
  const samples = [
    { id: 'mov', name: t('welcome.send.sample1'), size: '18.4 GB', slug: 'k9x2-master' },
    { id: 'raw', name: t('welcome.send.sample2'), size: '6.2 GB', slug: 'm4p7-tokyo' },
    { id: 'zip', name: t('welcome.send.sample3'), size: '840 MB', slug: 'q2v9-brand' },
  ] as const

  const [sampleIdx, setSampleIdx] = useState(0)
  const [doneChunks, setDoneChunks] = useState(11)
  const [offline, setOffline] = useState(false)
  const [passcodeOn, setPasscodeOn] = useState(true)
  const [copied, setCopied] = useState(false)

  const current = samples[sampleIdx]
  const finished = doneChunks >= TOTAL_CHUNKS

  useEffect(() => {
    if (offline || finished) return
    const timer = window.setInterval(() => {
      setDoneChunks((prev) => (prev < TOTAL_CHUNKS ? prev + 1 : prev))
    }, 520)
    return () => window.clearInterval(timer)
  }, [offline, finished])

  const selectSample = (idx: number) => {
    setSampleIdx(idx)
    setOffline(false)
    setDoneChunks(3)
    setCopied(false)
  }

  const handleCopy = () => {
    setCopied(true)
    window.setTimeout(() => setCopied(false), 1800)
  }

  return (
    <div className="wf-workbench" aria-label={t('welcome.send.demoHeader')}>
      <div className="wf-wb-head">
        <span className="wf-wb-title">{t('welcome.send.demoHeader')}</span>
        <span className={`wf-state-badge ${offline ? 'bad' : finished ? 'good' : 'live'}`}>
          <i />
          {offline
            ? t('welcome.send.statusOffline', { done: doneChunks })
            : finished
              ? t('welcome.send.statusDone')
              : t('welcome.send.statusLive')}
        </span>
      </div>

      <div className="wf-sample-chips" role="group" aria-label={t('welcome.send.demoHeader')}>
        {samples.map((s, idx) => (
          <button
            key={s.id}
            type="button"
            className={idx === sampleIdx ? 'wf-chip active' : 'wf-chip'}
            aria-pressed={idx === sampleIdx}
            onClick={() => selectSample(idx)}
          >
            <span className="ellipsis">{s.name}</span>
            <small>{s.size}</small>
          </button>
        ))}
      </div>

      <div className="wf-chunk-grid" role="img" aria-label={t('welcome.send.chunksStatus', { done: doneChunks, total: TOTAL_CHUNKS, size: current.size })}>
        {Array.from({ length: TOTAL_CHUNKS }, (_, i) => {
          const state =
            i < doneChunks
              ? finished
                ? 'verified'
                : offline
                  ? 'locked'
                  : 'committed'
              : i === doneChunks && !offline && !finished
                ? 'active'
                : 'idle'
          return <span key={i} className={`wf-chunk ${state}`} />
        })}
      </div>

      <div className="wf-chunk-meta">
        <span>{t('welcome.send.chunksStatus', { done: doneChunks, total: TOTAL_CHUNKS, size: current.size })}</span>
        <div className="wf-inline-controls">
          {finished ? (
            <button
              type="button"
              className="wf-mini-btn"
              onClick={() => {
                setOffline(false)
                setDoneChunks(2)
              }}
            >
              <RotateCcw size={14} />
              {t('welcome.send.btnRestart')}
            </button>
          ) : offline ? (
            <button type="button" className="wf-mini-btn primary-mini" onClick={() => setOffline(false)}>
              <Play size={14} />
              {t('welcome.send.btnResume')}
            </button>
          ) : (
            <button type="button" className="wf-mini-btn" onClick={() => setOffline(true)}>
              <WifiOff size={14} />
              {t('welcome.send.btnDrop')}
            </button>
          )}
        </div>
      </div>

      <div className="wf-link-drawer">
        <div className="wf-link-row">
          <div className="wf-link-meta">
            <small>{t('welcome.send.linkReady')}</small>
            <code dir="ltr">https://files.example.com/s/{current.slug}</code>
          </div>
          <div className="wf-link-actions">
            <button
              type="button"
              className={passcodeOn ? 'wf-pass-pill active' : 'wf-pass-pill'}
              aria-pressed={passcodeOn}
              onClick={() => setPasscodeOn((v) => !v)}
            >
              <KeyRound size={13} />
              {t('welcome.send.passcodeToggle')}
              {passcodeOn ? ' · 8429' : ''}
            </button>
            <button
              type="button"
              className={copied ? 'wf-copy-btn copied' : 'wf-copy-btn'}
              onClick={handleCopy}
            >
              {copied ? <Check size={15} /> : <Copy size={15} />}
              {copied ? t('welcome.send.copiedDemo') : t('welcome.send.copyDemo')}
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
