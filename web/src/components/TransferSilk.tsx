import { useEffect, useRef } from 'react'
import type { TransferMode } from '../types'
import { paintSilk, shape, type SilkFrame } from './silkSurface'

type Props = { mode: TransferMode; dark: boolean; dragging?: boolean; progress?: number; className?: string }

export function TransferSilk({ mode, dark, dragging = false, progress, className }: Props) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const frame = useRef<SilkFrame>({ ...shape(mode), x: 0, y: 0, grip: 0, unfold: 0, light: -1 })
  const update = useRef<((next: Props) => void) | null>(null)

  useEffect(() => {
    const el = canvas.current
    const ctx = el?.getContext('2d')
    const owner = el?.parentElement
    if (!el || !ctx || !owner) return
    const motion = matchMedia('(prefers-reduced-motion: reduce)')
    const controls = ['send', 'receive', 'relay', 'grip', 'unfold', 'light'] as const
    const f = frame.current
    let target = { ...f, unfold: 1, light: 0, grip: +dragging, progress }
    let from = { ...f },
      night = dark,
      start = performance.now(),
      duration = 650
    let id = 0,
      visible = true,
      last = start
    // The highlight travels only while a shape is changing. Resting frames
    // are entirely still. The mark for a transfer never runs ahead of its data.
    let sweep = 0
    let targetWidth = 960
    let lowCost = false
    const resize = (width: number) => {
      if (el.width !== width) {
        el.width = width
        el.height = Math.round((width * 440) / 760)
      }
    }
    const paint = () => {
      if (!id && visible && !document.hidden) id = requestAnimationFrame(tick)
    }
    function tick(t: number) {
      id = 0
      if (!ctx || !visible || document.hidden) return
      const k = motion.matches ? 1 : Math.min(1, Math.max(0, (t - start) / duration))
      const ease = k === 1 ? 1 : 1 - Math.pow(1 - k, 4) * (1 + 3.4 * k)
      for (const key of controls) f[key] = from[key] + (target[key] - from[key]) * ease
      const approach = motion.matches ? 1 : 1 - Math.exp(-Math.min(60, Math.max(0, t - last)) / 62)
      let moving = false
      for (const key of ['x', 'y'] as const) {
        f[key] += (target[key] - f[key]) * approach
        if (Math.abs(target[key] - f[key]) < 0.002) f[key] = target[key]
        else moving = true
      }
      f.sheen = motion.matches || k === 1 ? undefined : sweep + (1 - sweep) * k
      // Approach only confirmed bytes. Pauses and resets take effect immediately.
      if (
        !motion.matches &&
        target.progress != null &&
        f.progress != null &&
        target.progress < 1 &&
        target.progress - f.progress > 0.002
      ) {
        f.progress += (target.progress - f.progress) * approach
        moving = true
      } else f.progress = target.progress
      last = t
      const live = k < 1 || moving
      resize(live ? Math.min(lowCost ? 680 : 940, targetWidth) : targetWidth)
      const before = performance.now()
      paintSilk(ctx, f, night)
      if (live && performance.now() - before > 10) lowCost = true
      if (live) paint()
    }
    const fit = () => {
      const r = el.getBoundingClientRect()
      const width = Math.round(
        Math.min(
          1460,
          Math.max(
            480,
            Math.min(r.width, (r.height * 760) / 440) * Math.min(2.5, Math.max(2, devicePixelRatio)),
          ),
        ),
      )
      targetWidth = width
      paint()
    }
    const leave = () => {
      target.x = target.y = 0
      paint()
    }
    const move = (e: PointerEvent) => {
      if (e.pointerType !== 'mouse' || motion.matches || target.grip) return
      const r = el.getBoundingClientRect()
      if (!r.width || !r.height) return
      const x = ((e.clientX - r.left) / r.width) * 2 - 1,
        y = ((e.clientY - r.top) / r.height) * 2 - 1
      if (Math.abs(x) > 1 || Math.abs(y) > 1) return leave()
      target.x = x
      target.y = y
      paint()
    }
    const pull = (e: DragEvent) => {
      if (!target.grip || motion.matches) return
      const rect = el.getBoundingClientRect()
      target.x = Math.max(-1.45, Math.min(1.45, ((e.clientX - rect.left) / Math.max(1, rect.width)) * 2 - 1))
      target.y = Math.max(-1.45, Math.min(1.45, ((e.clientY - rect.top) / Math.max(1, rect.height)) * 2 - 1))
      paint()
    }
    window.addEventListener('dragover', pull)
    update.current = (next) => {
      const grip = Number(!!next.dragging)
      if (target[next.mode] !== 1 || target.grip !== grip) {
        start = performance.now()
        sweep = f.sheen != null && f.sheen < 0.67 ? f.sheen : 0
        from = { ...f }
        duration = target.grip !== grip ? 240 : 540
        target = { ...target, ...shape(next.mode), grip, x: 0, y: 0 }
      }
      target.progress = next.progress
      night = next.dark
      paint()
    }
    const size = new ResizeObserver(fit)
    const observer = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting
      paint()
    })
    size.observe(el)
    observer.observe(el)
    motion.addEventListener('change', leave)
    document.addEventListener('visibilitychange', paint)
    owner.addEventListener('pointermove', move)
    owner.addEventListener('pointerleave', leave)
    fit()
    return () => {
      cancelAnimationFrame(id)
      observer.disconnect()
      size.disconnect()
      owner.removeEventListener('pointermove', move)
      owner.removeEventListener('pointerleave', leave)
      motion.removeEventListener('change', leave)
      document.removeEventListener('visibilitychange', paint)
      window.removeEventListener('dragover', pull)
      update.current = null
    }
  }, [])
  useEffect(() => update.current?.({ mode, dark, dragging, progress }), [mode, dark, dragging, progress])
  return <canvas ref={canvas} aria-hidden="true" className={className} width={1520} height={880} />
}
