import { useEffect, useRef } from 'react'
import type { TransferMode } from '../types'
import { weave } from './welcome/weave'

export function WelcomeHeroCanvas({
  mode,
  dark,
  paused,
}: {
  mode: TransferMode
  dark: boolean
  paused: boolean
}) {
  const ref = useRef<HTMLCanvasElement>(null)
  const change = useRef<() => void>(() => {})
  const target = useRef({ mode, dark, paused })
  useEffect(() => {
    target.current = { mode, dark, paused }
    change.current()
  }, [mode, dark, paused])
  useEffect(() => {
    const el = ref.current,
      ctx = el?.getContext('2d')
    if (!ctx || !el) return
    const motion = matchMedia('(prefers-reduced-motion: reduce)')
    const parent = el.closest<HTMLElement>('.loom-scene')!
    let active = true,
      raf = 0,
      prev = 0,
      clock = 0,
      age = 0,
      beat = -2,
      dragX = 0,
      dragY = 0,
      mx = 0,
      my = 0,
      quality = 160
    let origin = 0.5
    let receive = +(target.current.mode === 'receive'),
      relay = +(target.current.mode === 'relay')
    function wake() {
      if (active && !raf && !document.hidden) raf = requestAnimationFrame(draw)
    }
    function draw(now: number) {
      raf = 0
      if (!active || document.hidden) return
      const calm = motion.matches || target.current.paused
      const dt = Math.min(0.05, (now - prev) / 1000)
      const urgent =
        age < 1.4 ||
        clock - beat < 1.25 ||
        Math.abs(mx - dragX) + Math.abs(my - dragY) > 0.1 ||
        Math.abs(receive - +(target.current.mode === 'receive')) +
          Math.abs(relay - +(target.current.mode === 'relay')) >
          0.005
      if (!calm && !urgent && dt < 0.031) {
        wake()
        return
      }
      prev = now
      clock += dt
      age += dt
      const k = calm ? 1 : 1 - Math.exp(-dt * 6)
      mx += (dragX - mx) * k
      my += (dragY - my) * k
      receive += (+(target.current.mode === 'receive') - receive) * k
      relay += (+(target.current.mode === 'relay') - relay) * k
      const since = clock - beat
      const before = performance.now()
      weave(
        ctx!,
        {
          receive,
          relay,
          night: target.current.dark,
          x: calm ? 0 : mx,
          y: calm ? 0 : my,
          time: motion.matches ? 0 : clock,
          entry: calm ? 1 : 1 - Math.pow(1 - Math.min(1, age / 1.3), 4),
          pulse: !calm && since < 1.25 ? since - 0.1 : -1,
          origin,
        },
        quality,
      )
      if (performance.now() - before > 17 && quality > 96) quality -= 16
      if (!calm) wake()
    }
    function fit() {
      const dpi = Math.min(1.75, devicePixelRatio, 2200 / el!.clientWidth)
      el!.width = Math.max(1, Math.round(el!.clientWidth * dpi))
      el!.height = Math.max(1, Math.round(el!.clientHeight * dpi))
      wake()
    }
    const move = (e: PointerEvent) => {
      if (motion.matches || e.pointerType === 'touch') return
      const box = parent.getBoundingClientRect()
      dragX = ((e.clientX - box.left) / box.width) * 2 - 1
      dragY = ((e.clientY - box.top) / box.height) * 2 - 1
    }
    const pulse = (e: PointerEvent) => {
      if (!(e.target as Element).closest('button,a') && !motion.matches) {
        const rect = el.getBoundingClientRect()
        origin = (e.clientX - rect.left) / rect.width
        beat = clock - 0.1
        wake()
      }
    }
    const reset = () => {
      dragX = dragY = 0
    }
    const size = new ResizeObserver(fit)
    const view = new IntersectionObserver(([v]) => {
      active = v.isIntersecting
      if (active) wake()
    })
    change.current = () => {
      age = 2
      origin = target.current.mode === 'receive' ? 1 : 0
      beat = clock
      wake()
    }
    view.observe(el)
    size.observe(el)
    fit()
    parent.addEventListener('pointermove', move)
    parent.addEventListener('pointerleave', reset)
    parent.addEventListener('pointerdown', pulse)
    document.addEventListener('visibilitychange', wake)
    motion.addEventListener('change', wake)
    return () => {
      cancelAnimationFrame(raf)
      view.disconnect()
      size.disconnect()
      parent.removeEventListener('pointermove', move)
      parent.removeEventListener('pointerleave', reset)
      parent.removeEventListener('pointerdown', pulse)
      document.removeEventListener('visibilitychange', wake)
      motion.removeEventListener('change', wake)
      change.current = () => {}
    }
  }, [])
  return <canvas className="loom-silk" ref={ref} aria-hidden="true" />
}
