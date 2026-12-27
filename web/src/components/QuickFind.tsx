import { useEffect, useRef, useState } from 'react'
import {
  ArrowDownLeft,
  ArrowUpRight,
  FolderOpen,
  Repeat2,
  Search,
  Users,
  CornerDownLeft,
  Settings2,
} from 'lucide-react'
import type { AuthMe, SpaceDTO } from '../types'
import { api } from '../lib/api'
import { useI18n } from '../lib/i18n'
import type { AppRoute } from '../lib/router'
import { DialogSheet } from './DialogSheet'
import { FileThumb, inferThumbKindForSpace } from './FileThumb'
import { useTransferStore } from '../lib/transferStore'
import { statusOf } from '../lib/transferView'

export function QuickFind({
  auth,
  close,
  go,
}: {
  auth: AuthMe
  close: () => void
  go: (route: AppRoute) => void
}) {
  const { locale, t } = useI18n()
  const { recentSpaces } = useTransferStore()
  const [query, setQuery] = useState('')
  const [index, setIndex] = useState(0)
  const [results, setResults] = useState<SpaceDTO[]>([])
  const [message, setMessage] = useState('')
  const input = useRef<HTMLInputElement>(null)
  const term = query.trim()
  const termLower = term.toLowerCase()

  useEffect(() => {
    input.current?.focus()
  }, [])

  useEffect(() => {
    if (!term) return
    let stale = false
    const timer = setTimeout(() => {
      api
        .adminListSpaces({ q: term, limit: 8, include_links: true })
        .then((res) => {
          if (!stale) {
            setResults(res.spaces || [])
            setMessage('')
          }
        })
        .catch(() => {
          if (!stale) setMessage(t('quickfind.searchFailed'))
        })
    }, 150)
    return () => {
      stale = true
      clearTimeout(timer)
    }
  }, [term, t])

  const caps = auth.capabilities
  const items: { label: string; icon: React.ReactNode; route: AppRoute; info?: string }[] = []
  const action = (allowed: boolean | undefined, label: string, icon: React.ReactNode, route: AppRoute) => {
    if (allowed && label.toLowerCase().includes(termLower)) items.push({ label, icon, route })
  }
  action(caps?.can_send, t('mode.send.title'), <ArrowUpRight />, { kind: 'studio', mode: 'send' })
  action(caps?.can_receive, t('mode.receive.title'), <ArrowDownLeft />, { kind: 'studio', mode: 'receive' })
  action(caps?.can_relay, t('mode.relay.title'), <Repeat2 />, { kind: 'studio', mode: 'relay' })
  action(true, t('library.title'), <FolderOpen />, { kind: 'files', view: 'all' })
  action(auth.role === 'owner', t('nav.manageMembers'), <Users />, { kind: 'members' })
  action(true, t('quickfind.accountSettings'), <Settings2 />, { kind: 'settings' })
  const split = items.length
  for (const s of term ? results : recentSpaces.slice(0, 3)) {
    items.push({
      label: s.title || t('common.unnamedTransfer'),
      icon: <FileThumb kind={inferThumbKindForSpace(s)} />,
      info: statusOf(s, Date.now(), locale).text,
      route: { kind: 'files', view: 'all', spaceId: s.id },
    })
  }
  const select = (n: number) => {
    if (items[n]) {
      close()
      go(items[n].route)
    }
  }
  const step = (delta: number) => {
    if (!items.length) return
    const next = (index + delta + items.length) % items.length
    setIndex(next)
    document.getElementById('opt-' + next)?.scrollIntoView({ block: 'nearest' })
  }

  return (
    <DialogSheet open title={t('nav.quickFind')} onClose={close} wide>
      <div className="search finder">
        <Search />
        <input
          ref={input}
          type="search"
          role="combobox"
          aria-label={t('quickfind.placeholder')}
          autoComplete="off"
          aria-controls="choices"
          aria-expanded="true"
          aria-activedescendant={items[index] ? 'opt-' + index : undefined}
          placeholder={t('quickfind.placeholder')}
          value={query}
          onChange={(e) => {
            if (e.target.value.trim() === term) {
              setQuery(e.target.value)
              return
            }
            setQuery(e.target.value)
            setIndex(0)
            setResults([])
            setMessage(e.target.value.trim() ? t('quickfind.searching') : '')
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
              e.preventDefault()
              step(e.key === 'ArrowDown' ? 1 : -1)
            }
            if (e.key === 'Enter') {
              e.preventDefault()
              select(index)
            }
          }}
        />
      </div>
      <div id="choices" role="listbox" aria-label={t('quickfind.resultsAria')}>
        {items.map((item, i) => (
          <button
            role="option"
            aria-selected={i === index}
            type="button"
            key={i}
            id={'opt-' + i}
            className={split > 0 && i === split ? 'choice separate' : 'choice'}
            onMouseMove={() => setIndex(i)}
            onClick={() => select(i)}
          >
            {item.icon}
            <span className="ellipsis">{item.label}</span>
            <small>{item.info}</small>
            {i === index && <CornerDownLeft />}
          </button>
        ))}
      </div>
      {items.length === 0 && <p role="status">{message || t('quickfind.empty')}</p>}
    </DialogSheet>
  )
}
