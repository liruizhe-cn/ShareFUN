import { useCallback, useEffect, useRef, useState } from 'react'

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(', ')

/**
 * Traps keyboard Tab focus inside a dialog/drawer, handles Escape to close,
 * and reliably restores focus to the trigger element when closed.
 */
export function useFocusTrap(
  open: boolean,
  containerRef: React.RefObject<HTMLElement | null>,
  onClose?: () => void,
) {
  const previousFocusRef = useRef<HTMLElement | null>(null)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose

  useEffect(() => {
    if (!open) return
    previousFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null

    const el = containerRef.current
    if (el) {
      const focusables = Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
        (node) => node.offsetParent !== null || node.getClientRects().length > 0,
      )
      if (focusables.length > 0) {
        focusables[0].focus({ preventScroll: true })
      } else {
        el.focus({ preventScroll: true })
      }
    }

    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        onCloseRef.current?.()
        return
      }
      if (e.key !== 'Tab') return
      const container = containerRef.current
      if (!container) return
      const focusables = Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
        (node) => node.offsetParent !== null || node.getClientRects().length > 0,
      )
      if (focusables.length === 0) {
        e.preventDefault()
        return
      }
      const first = focusables[0]
      const last = focusables[focusables.length - 1]
      const active = document.activeElement
      if (e.shiftKey) {
        if (active === first || !container.contains(active)) {
          e.preventDefault()
          last.focus()
        }
      } else {
        if (active === last || !container.contains(active)) {
          e.preventDefault()
          first.focus()
        }
      }
    }

    document.addEventListener('keydown', handleKeyDown, true)
    return () => {
      document.removeEventListener('keydown', handleKeyDown, true)
      const prev = previousFocusRef.current
      if (prev && prev.isConnected) {
        requestAnimationFrame(() => prev.focus({ preventScroll: true }))
      }
    }
  }, [open, containerRef])
}

/**
 * Announces phase transitions politely for screen readers (never raw byte ticks).
 */
export function usePhaseAnnouncer() {
  const [message, setMessage] = useState('')
  const timerRef = useRef<number | null>(null)

  const announce = useCallback((text: string) => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current)
    setMessage('')
    timerRef.current = window.setTimeout(() => {
      setMessage(text)
    }, 30)
  }, [])

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current)
    }
  }, [])

  return { message, announce }
}
