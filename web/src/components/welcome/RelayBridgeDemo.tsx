import { useState } from 'react'
import {
  ArrowDown,
  ArrowLeftRight,
  ArrowUp,
  CheckCircle2,
  Download,
  PauseCircle,
  PlayCircle,
  Upload,
} from 'lucide-react'
import { useI18n } from '../../lib/i18n'

export function RelayBridgeDemo() {
  const { t } = useI18n()
  const [pausedA, setPausedA] = useState(false)
  const [bidirectional, setBidirectional] = useState(false)
  const [readyCount, setReadyCount] = useState(3)
  const [totalGB, setTotalGB] = useState(12.6)
  const [downloadingB, setDownloadingB] = useState(false)
  const [feedback, setFeedback] = useState<'none' | 'blocked' | 'downloaded'>('none')

  const simulateUploadA = () => {
    if (pausedA && !bidirectional) {
      setFeedback('blocked')
      return
    }
    setFeedback('none')
    setReadyCount((c) => c + 1)
    setTotalGB((g) => Number((g + 2.4).toFixed(1)))
  }

  const simulateDownloadB = () => {
    setFeedback('downloaded')
    setDownloadingB(true)
    window.setTimeout(() => setDownloadingB(false), 1200)
  }

  const aActive = bidirectional || !pausedA

  return (
    <div className="wf-workbench">
      <div className="wf-wb-head">
        <div className="wf-mode-pill-group" role="group" aria-label={t('handoff.relayPathAria')}>
          <button
            type="button"
            className={!bidirectional ? 'wf-seg active' : 'wf-seg'}
            aria-pressed={!bidirectional}
            onClick={() => {
              setBidirectional(false)
              setFeedback('none')
            }}
          >
            {t('welcome.relay.modeSplit')}
          </button>
          <button
            type="button"
            className={bidirectional ? 'wf-seg active' : 'wf-seg'}
            aria-pressed={bidirectional}
            onClick={() => {
              setBidirectional(true)
              setPausedA(false)
              setFeedback('none')
            }}
          >
            {t('welcome.relay.modeBidir')}
          </button>
        </div>
      </div>

      <div className={`wf-bridge ${pausedA && !bidirectional ? 'a-paused' : ''} ${bidirectional ? 'is-bidir' : ''}`}>
        {/* Node A */}
        <div className={`wf-node node-a ${aActive ? 'live' : 'paused'}`}>
          <span className="wf-node-glyph">
            {bidirectional ? <ArrowLeftRight size={17} /> : aActive ? <ArrowUp size={17} /> : <PauseCircle size={17} />}
          </span>
          <b>{bidirectional ? t('welcome.relay.nodeABidir') : t('welcome.relay.nodeA')}</b>
          <code dir="ltr">{bidirectional ? '/x/room-8k2' : '/u/cam-a9f2'}</code>
          <small>{aActive ? t('welcome.relay.stateActiveUp') : t('welcome.relay.statePausedUp')}</small>
        </div>

        {/* Conduit A -> Hub */}
        <div className={`wf-conduit conduit-a ${aActive ? 'flowing' : 'frozen'}`} aria-hidden="true">
          <svg viewBox="0 0 80 28" preserveAspectRatio="none">
            <line x1="2" y1="14" x2="78" y2="14" className="wf-track" />
            <line x1="2" y1="14" x2="78" y2="14" className="wf-stream" />
          </svg>
        </div>

        {/* Center Hub */}
        <div className="wf-node node-hub">
          <b>{t('welcome.relay.hubReady', { count: readyCount, size: `${totalGB} GB` })}</b>
          <small>{t('welcome.relay.hubAuto')}</small>
          {downloadingB && (
            <div className="wf-b-bar" aria-hidden="true">
              <i />
            </div>
          )}
        </div>

        {/* Conduit Hub -> B */}
        <div className="wf-conduit conduit-b flowing" aria-hidden="true">
          <svg viewBox="0 0 80 28" preserveAspectRatio="none">
            <line x1="2" y1="14" x2="78" y2="14" className="wf-track" />
            <line x1="2" y1="14" x2="78" y2="14" className="wf-stream" />
          </svg>
        </div>

        {/* Node B */}
        <div className="wf-node node-b live">
          <span className="wf-node-glyph">
            {bidirectional ? <ArrowLeftRight size={17} /> : <ArrowDown size={17} />}
          </span>
          <b>{bidirectional ? t('welcome.relay.nodeBBidir') : t('welcome.relay.nodeB')}</b>
          <code dir="ltr">{bidirectional ? '/x/room-8k2' : '/d/edit-b4c8'}</code>
          <small>{t('welcome.relay.stateActiveDown')}</small>
        </div>
      </div>

      <div className="wf-bridge-controls">
        {!bidirectional && (
          <button
            type="button"
            role="switch"
            aria-checked={pausedA}
            className={pausedA ? 'wf-pause-switch active' : 'wf-pause-switch'}
            onClick={() => {
              setPausedA((v) => !v)
              setFeedback('none')
            }}
          >
            {pausedA ? <PlayCircle size={16} /> : <PauseCircle size={16} />}
            <span>{pausedA ? t('welcome.relay.togglePauseAActive') : t('welcome.relay.togglePauseA')}</span>
          </button>
        )}
        <button type="button" className="wf-mini-btn" onClick={simulateUploadA}>
          <Upload size={14} />
          {t('welcome.relay.btnUploadA')}
        </button>
        <button type="button" className="wf-mini-btn emerald-mini" onClick={simulateDownloadB}>
          <Download size={14} />
          {t('welcome.relay.btnDownloadB')}
        </button>
      </div>

      <div
        className={`wf-bridge-proof ${
          feedback === 'blocked' ? 'warn' : pausedA && !bidirectional ? 'verified' : ''
        }`}
        role="status"
      >
        {pausedA && !bidirectional && feedback !== 'blocked' && <CheckCircle2 size={16} />}
        <span>
          {feedback === 'blocked'
            ? t('welcome.relay.blockedUploadNotice')
            : feedback === 'downloaded'
              ? t('welcome.relay.downloadedNotice')
              : bidirectional
                ? t('welcome.relay.bidirProof')
                : pausedA
                  ? t('welcome.relay.pauseProof', { count: readyCount })
                  : t('welcome.relay.activeProof')}
        </span>
      </div>
    </div>
  )
}
