import React, { useEffect, useLayoutEffect, useId, useRef } from 'react'
import { X } from 'lucide-react'
import { useI18n } from '../lib/i18n'

interface DialogSheetProps {
  open: boolean
  title: string
  onClose: () => void
  children: React.ReactNode
  wide?: boolean
}

export function DialogSheet({ open, title, onClose, children, wide = false }: DialogSheetProps) {
  const { t } = useI18n()
  const dlgRef = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  const dismiss = useRef(onClose)
  dismiss.current = onClose
  const closing = useRef<number | undefined>(undefined)
  const close = () => {
    const node = dlgRef.current
    if (!node || closing.current !== undefined) return
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      dismiss.current()
      return
    }
    node.setAttribute('data-closing', 'true')
    closing.current = window.setTimeout(() => {
      node.removeAttribute('data-closing')
      closing.current = undefined
      dismiss.current()
    }, 145)
  }

  useLayoutEffect(() => {
    const el = dlgRef.current
    if (!el) return
    if (open) {
      if (!el.open) {
        try {
          const anchor=document.activeElement
          el.showModal()
          if(!matchMedia('(prefers-reduced-motion: reduce)').matches){
            const art=document.querySelector('[data-transfer-art]')
            const source=el.querySelector('.sent-confirm')&&art?art:anchor
            if(source && source!==document.body && !el.contains(source)){
              const box=source.getBoundingClientRect()
              const dx=box.x+box.width/2-innerWidth/2,dy=box.y+box.height/2-innerHeight/2
              el.animate?.([{translate:(dx*0.18)+'px '+(dy*0.18)+'px',scale:'.94',opacity:.22},
                           {translate:'0 0',scale:'1',opacity:1}],{duration:310,easing:'cubic-bezier(.2,.78,.18,1)'})
            }
          }
        } catch {
          // fallback if already open
        }
      }
      el.scrollTop = 0
    } else if (el.open) {
      el.close()
    }
    return () => {
      window.clearTimeout(closing.current)
      closing.current = undefined
      el.removeAttribute('data-closing')
      if (el.open) el.close()
    }
  }, [open])

  // Long action sheets replace their body with a confirmation. Keep the
  // confirmation in view even when entered from the very last action.
  useLayoutEffect(() => {
    if (dlgRef.current) dlgRef.current.scrollTop = 0
  }, [title])

  useEffect(() => {
    const el = dlgRef.current
    if (!el) return
    const handleCancel = (e: Event) => {
      e.preventDefault()
      close()
    }
    el.addEventListener('cancel', handleCancel)
    return () => el.removeEventListener('cancel', handleCancel)
  }, [onClose])

  if (!open) {
    return <dialog ref={dlgRef} className={wide ? 'sf-dlg wide-dlg' : 'sf-dlg'} aria-labelledby={titleId} />
  }

  return (
    <dialog
      ref={dlgRef}
      className={wide ? 'sf-dlg wide-dlg' : 'sf-dlg'}
      aria-labelledby={titleId}
      onClick={(e) => {
        const el = dlgRef.current
        if (!el || e.target !== el) return
        const r = el.getBoundingClientRect()
        if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) {
          close()
        }
      }}
    >
      <div className="between dlg-head">
        <h2 id={titleId}>{title}</h2>
        <button type="button" className="icon" onClick={close} aria-label={t('common.close')} title={t('common.close')}>
          <X />
        </button>
      </div>
      {children}
    </dialog>
  )
}
