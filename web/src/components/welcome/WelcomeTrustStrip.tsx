import { ArrowRight, Boxes, FileArchive, Link2, ReceiptText, Server, Users } from 'lucide-react'
import { useI18n } from '../../lib/i18n'

export function WelcomeTrustStrip({
  primaryLabel,
  onPrimaryAction,
}: {
  primaryLabel: string
  onPrimaryAction: () => void
}) {
  const { t } = useI18n()

  const pillars = [
    { icon: Link2, title: t('welcome.pillar1.title'), desc: t('welcome.pillar1.desc'), kind: 'link' },
    { icon: Boxes, title: t('welcome.pillar2.title'), desc: t('welcome.pillar2.desc'), kind: 'chunks' },
    { icon: FileArchive, title: t('welcome.pillar3.title'), desc: t('welcome.pillar3.desc'), kind: 'zip' },
    { icon: Users, title: t('welcome.pillar4.title'), desc: t('welcome.pillar4.desc'), kind: 'members' },
    { icon: Server, title: t('welcome.pillar5.title'), desc: t('welcome.pillar5.desc'), kind: 'binary' },
    {
      icon: ReceiptText,
      title: t('welcome.pillar6.title'),
      desc: t('welcome.pillar6.desc'),
      kind: 'receipt',
    },
  ] as const

  return (
    <section id="architecture" tabIndex={-1} data-reveal="" className="welcome-arch">
      <div className="loom-width loom-trust">
        <div className="welcome-section-head">
          <span className="welcome-kicker">{t('welcome.archEyebrow')}</span>
          <h2>{t('welcome.archHeading')}</h2>
        </div>

        <div className="welcome-pillar-grid">
          {pillars.map((item) => {
            const Icon = item.icon
            return (
              <details key={item.kind} className={`welcome-pillar pillar-${item.kind}`}>
                <summary>
                  <span className="pillar-icon" aria-hidden="true">
                    <Icon size={20} />
                  </span>
                  <b>{item.title}</b>
                  <i aria-hidden="true" />
                </summary>
                <p>{item.desc}</p>
              </details>
            )
          })}
        </div>
      </div>
      <div className="welcome-closing" data-reveal="">
        <h2>{t('welcome.closingTitle')}</h2>
        <p>{t('welcome.closingDesc')}</p>
        <button type="button" className="loom-action" onClick={onPrimaryAction}>
          <span>{primaryLabel}</span>
          <ArrowRight size={18} />
        </button>
      </div>
    </section>
  )
}
