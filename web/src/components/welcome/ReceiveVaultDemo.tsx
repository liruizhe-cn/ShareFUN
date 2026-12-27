import { useState } from 'react'
import { CheckCircle2, Eye, Lock, Plus, ShieldCheck } from 'lucide-react'
import { useI18n } from '../../lib/i18n'

type Perspective = 'owner' | 'a' | 'b' | 'c'

interface Submission {
  id: string
  guestKey: 'a' | 'b' | 'c' | 'extra'
  sender: string
  filename: string
  size: string
}

export function ReceiveVaultDemo() {
  const { t } = useI18n()
  const [perspective, setPerspective] = useState<Perspective>('a')
  const [extraCount, setExtraCount] = useState(0)

  const baseItems: Submission[] = [
    { id: 'a', guestKey: 'a', sender: t('welcome.receive.senderA'), filename: t('welcome.receive.fileA'), size: '4.1 GB' },
    { id: 'b', guestKey: 'b', sender: t('welcome.receive.senderB'), filename: t('welcome.receive.fileB'), size: '18 MB' },
    { id: 'c', guestKey: 'c', sender: t('welcome.receive.senderC'), filename: t('welcome.receive.fileC'), size: '3.4 MB' },
  ]

  const items: Submission[] = [
    ...baseItems,
    ...Array.from({ length: extraCount }, (_, i) => ({
      id: `extra-${i + 1}`,
      guestKey: 'extra' as const,
      sender: t('welcome.receive.senderNew', { n: i + 4 }),
      filename: t('welcome.receive.fileNew', { n: i + 1 }),
      size: `${(1.2 + i * 0.7).toFixed(1)} GB`,
    })),
  ]

  const hiddenCount = perspective === 'owner' ? 0 : items.length - 1

  const perspectives: Array<{ id: Perspective; label: string }> = [
    { id: 'owner', label: t('welcome.receive.viewOwner') },
    { id: 'a', label: t('welcome.receive.viewGuestA') },
    { id: 'b', label: t('welcome.receive.viewGuestB') },
    { id: 'c', label: t('welcome.receive.viewGuestC') },
  ]

  return (
    <div className="wf-workbench">
      <div className="wf-wb-head">
        <code className="wf-url-chip" dir="ltr">
          /r/studio-raw-inbox
        </code>
        <span className="wf-state-badge good">
          <ShieldCheck size={14} />
          {t('welcome.receive.demoBadge')}
        </span>
      </div>

      <div className="wf-perspective-bar" role="tablist" aria-label={t('welcome.receive.demoBadge')}>
        {perspectives.map((p) => (
          <button
            key={p.id}
            type="button"
            role="tab"
            aria-selected={perspective === p.id}
            className={perspective === p.id ? 'wf-persp-btn active' : 'wf-persp-btn'}
            onClick={() => setPerspective(p.id)}
          >
            {p.label}
          </button>
        ))}
      </div>

      <div className="wf-vault-list">
        {items.map((item) => {
          const isVisible = perspective === 'owner' || perspective === item.guestKey
          const isOwn = perspective !== 'owner' && perspective === item.guestKey
          return (
            <div
              key={item.id}
              className={`wf-vault-row ${isVisible ? (isOwn ? 'own' : 'open') : 'shielded'}`}
            >
              <div className="wf-vault-content" aria-hidden={!isVisible}>
                <b className="ellipsis">{item.filename}</b>
                <small>
                  {item.sender} · {item.size}
                </small>
              </div>
              {isVisible ? (
                <span className={`wf-vault-tag ${isOwn ? 'own' : 'owner'}`}>
                  {isOwn ? <CheckCircle2 size={14} /> : <Eye size={14} />}
                  {isOwn ? t('welcome.receive.ownTag') : t('welcome.receive.ownerVisible')}
                </span>
              ) : (
                <div className="wf-shield-veil" role="status">
                  <Lock size={14} />
                  <span>{t('welcome.receive.shieldLabel')}</span>
                </div>
              )}
            </div>
          )
        })}
      </div>

      <div className="wf-vault-footer">
        <small>
          {perspective === 'owner'
            ? t('welcome.receive.captionOwner', { count: items.length })
            : t('welcome.receive.captionGuest', { hidden: hiddenCount })}
        </small>
        <button
          type="button"
          className="wf-mini-btn"
          disabled={extraCount >= 2}
          onClick={() => setExtraCount((n) => Math.min(2, n + 1))}
        >
          <Plus size={14} />
          {t('welcome.receive.btnSimulate')}
        </button>
      </div>
    </div>
  )
}
