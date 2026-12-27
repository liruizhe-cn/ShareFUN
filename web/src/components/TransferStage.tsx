import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Inbox, Send, Shuffle } from 'lucide-react'
import { TransferSilk } from './TransferSilk'
import { FileThumb, inferThumbKindFromName } from './FileThumb'
import { useI18n, type TranslateFn } from '../lib/i18n'
import { getTaskLabel } from '../lib/transferView'
import type { LocalUploadTask, TransferMode } from '../types'

export function getModeMeta(t: TranslateFn): Record<TransferMode, { short: string; title: string; primary: string }> {
  return {
    send: { short: t('mode.send.short'), title: t('mode.send.title'), primary: t('mode.send.primary') },
    receive: { short: t('mode.receive.short'), title: t('mode.receive.title'), primary: t('mode.receive.primary') },
    relay: { short: t('mode.relay.short'), title: t('mode.relay.title'), primary: t('mode.relay.primary') },
  }
}

const ModeGlyph = { send: Send, receive: Inbox, relay: Shuffle }

type Props = {
  mode: TransferMode
  allowedModes: TransferMode[]
  dark: boolean
  dragging?: boolean
  overallUploadProgress?: number
  activePercent?: number
  activeName?: string
  activeState?: LocalUploadTask['state']
  onModeChange: (mode: TransferMode) => void
  children: ReactNode
}

export function TransferStage({
  mode,
  allowedModes,
  dark,
  dragging,
  overallUploadProgress,
  activeName,
  activePercent,
  activeState,
  onModeChange,
  children,
}: Props) {
  const { locale, t } = useI18n()
  const modeMeta = getModeMeta(t)
  const tabsRef = useRef<HTMLDivElement>(null)
  const tabBtnRefs = useRef<Partial<Record<TransferMode, HTMLButtonElement | null>>>({})
  const [indicator, setIndicator] = useState({ x: 0, width: 0 })

  const syncIndicator = useCallback(() => {
    const btn = tabBtnRefs.current[mode]
    if (!btn) return
    setIndicator({ x: btn.offsetLeft, width: btn.offsetWidth })
  }, [mode])

  useLayoutEffect(() => {
    syncIndicator()
  }, [syncIndicator, allowedModes.length, locale])

  useEffect(() => {
    const obs = new ResizeObserver(syncIndicator)
    if (tabsRef.current) obs.observe(tabsRef.current)
    return () => obs.disconnect()
  }, [syncIndicator])

  return (
    <section
      className={dragging ? 'hero drag' : 'hero'}
      data-mode={mode}
      data-arrived={activeState === 'ready' || undefined}
    >
      <div className="stage">
        {allowedModes.length > 0 && (
          <div className="tabs" role="group" aria-label={t('mode.groupLabel')} ref={tabsRef}>
            {allowedModes.map((m) => {
              const Glyph = ModeGlyph[m]
              return (
                <button
                  key={m}
                  ref={(el) => {
                    tabBtnRefs.current[m] = el
                  }}
                  type="button"
                  className={mode === m ? 'active' : ''}
                  aria-pressed={mode === m}
                  onClick={() => onModeChange(m)}
                >
                  <Glyph />
                  {modeMeta[m].short}
                </button>
              )
            })}
            <i
              style={{ transform: `translateX(${indicator.x}px)`, width: indicator.width }}
              aria-hidden="true"
            />
          </div>
        )}

        <div className="art" data-transfer-art="">
          <TransferSilk mode={mode} dark={dark} dragging={dragging} progress={overallUploadProgress} />
          {dragging && <span className="drop-label">{t('mode.dropLabel')}</span>}
          {activeName && !dragging && (
            <div key={activeName} className="silk-payload" data-state={activeState}>
              <FileThumb kind={inferThumbKindFromName(activeName)} />
              <span className="ellipsis">{activeName}</span>
              <b>
                {activeState === 'uploading' && activePercent != null
                  ? Math.min(99, Math.floor(activePercent)) + '%'
                  : activeState
                    ? getTaskLabel(activeState, locale)
                    : ''}
              </b>
            </div>
          )}
        </div>

        {children}
      </div>
    </section>
  )
}
