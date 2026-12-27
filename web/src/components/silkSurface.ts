import type { TransferMode } from '../types'

// Each edge uses four joined cubic curves. Matching control points keep folds
// continuous during a direct transition, including Send ↔ Relay.
const edges = {
  send: [
    [
      25, 213, 159, 218, 119, 43, 258, 43, 375, 43, 338, 397, 499, 397, 635, 397, 601, 101, 727, 40, 727, 40,
      727, 40, 727, 40,
    ],
    [
      89, 369, 228, 365, 191, 248, 312, 245, 409, 243, 443, 152, 552, 153, 642, 154, 616, 210, 690, 146, 690,
      146, 690, 146, 690, 146,
    ],
  ],
  receive: [
    [
      61, 94, 152, 45, 207, 211, 317, 288, 418, 360, 635, 323, 689, 167, 718, 83, 602, 39, 527, 107, 394, 227,
      324, 416, 144, 314,
    ],
    [
      100, 213, 215, 173, 192, 347, 333, 381, 486, 418, 599, 306, 649, 228, 690, 164, 587, 101, 522, 174, 443,
      263, 260, 293, 82, 250,
    ],
  ],
  relay: [
    [
      41, 206, 46, 13, 236, -10, 398, 197, 518, 350, 658, 401, 718, 248, 761, 139, 563, -40, 359, 244, 234, 418,
      29, 386, 41, 206,
    ],
    [
      121, 249, 128, 153, 211, 108, 346, 245, 516, 393, 648, 370, 642, 220, 637, 127, 555, 95, 414, 247, 265,
      406, 108, 350, 121, 249,
    ],
  ],
}

export type Weights = Record<TransferMode, number>
export interface SilkFrame extends Weights {
  x: number
  y: number
  grip: number
  unfold: number
  light: number
  progress?: number
  sheen?: number
}

export interface WelcomePacket {
  strandV: number
  u: number
  speed: number
  radius: number
  tailSpan: number
  color: 'cobalt' | 'emerald'
  burst?: boolean
}

export interface WelcomePulse {
  u: number
  strandV: number
  age: number
}

export interface WelcomeSilkOptions {
  breathT: number
  strands: number
  quality: 'high' | 'low'
  packets: WelcomePacket[]
  pulses: WelcomePulse[]
  reducedMotion: boolean
}

export function shape(mode: TransferMode): Weights {
  return { send: +(mode === 'send'), receive: +(mode === 'receive'), relay: +(mode === 'relay') }
}

const tau = 2 * Math.PI
const clamp = (v: number) => Math.min(1, Math.max(0, v))
const ramp = (x: number, c: number, w: number) => Math.exp(-(((x - c) / w) ** 2))
const palette = [
  [12, 21, 91],
  [24, 32, 150],
  [24, 49, 206],
  [36, 81, 232],
  [41, 117, 254],
  [98, 163, 254],
  [176, 219, 255],
  [216, 238, 255],
]
const night = [
  [17, 18, 74],
  [29, 28, 143],
  [38, 62, 208],
  [57, 92, 251],
  [76, 144, 255],
  [113, 200, 255],
  [190, 244, 255],
  [226, 242, 255],
]

function makeLut(table: number[][]) {
  const lut = new Uint32Array(2048)
  for (let j = 0; j < 2048; j++) {
    const pos = (j * 6.99999) / 2047,
      k = pos | 0,
      t = pos - k,
      a = table[k],
      b = table[k + 1]
    const channel = (i: number) => Math.round(a[i] + (b[i] - a[i]) * t)
    lut[j] = (255 << 24) | (channel(2) << 16) | (channel(1) << 8) | channel(0)
  }
  return lut
}
const colours = [makeLut(palette), makeLut(night)]
const cache = new WeakMap<CanvasRenderingContext2D, { image: ImageData; pixels: Uint32Array }>()

function triangle(
  data: Uint32Array,
  lut: Uint32Array,
  w: number,
  h: number,
  ax: number,
  ay: number,
  al: number,
  bx: number,
  by: number,
  bl: number,
  cx: number,
  cy: number,
  cl: number,
) {
  let t: number
  if (ay > by) {
    t = ay
    ay = by
    by = t
    t = ax
    ax = bx
    bx = t
    t = al
    al = bl
    bl = t
  }
  if (by > cy) {
    t = cy
    cy = by
    by = t
    t = cx
    cx = bx
    bx = t
    t = cl
    cl = bl
    bl = t
  }
  if (ay > by) {
    t = ay
    ay = by
    by = t
    t = ax
    ax = bx
    bx = t
    t = al
    al = bl
    bl = t
  }
  const top = Math.max(0, Math.ceil(ay)),
    bottom = Math.min(h, Math.ceil(cy))
  if (top >= bottom) return
  const dx = (cx - ax) / (cy - ay),
    dl = (cl - al) / (cy - ay)
  const dx1 = (bx - ax) / (by - ay),
    dl1 = (bl - al) / (by - ay),
    dx2 = (cx - bx) / (cy - by),
    dl2 = (cl - bl) / (cy - by)
  const mid = Math.ceil(by)
  for (let y = top; y < bottom; y++) {
    let x1 = ax + (y - ay) * dx,
      l1 = al + (y - ay) * dl
    let x2 = y < mid ? ax + (y - ay) * dx1 : bx + (y - by) * dx2,
      l2 = y < mid ? al + (y - ay) * dl1 : bl + (y - by) * dl2
    if (x2 < x1) {
      t = x1
      x1 = x2
      x2 = t
      t = l1
      l1 = l2
      l2 = t
    }
    const a = Math.max(0, Math.ceil(x1)),
      b = Math.min(w, Math.ceil(x2))
    if (a >= b) continue
    const d = (l2 - l1) / (x2 - x1)
    let val = l1 + (a - x1) * d
    for (let index = w * y + a, end = w * y + b; index < end; index++, val += d) data[index] = lut[val | 0]
  }
}

function buildBlendEdges(f: SilkFrame): [number[], number[]] {
  return [0, 1].map((side) =>
    edges.send[side].map(
      (v, i) => v * f.send + edges.receive[side][i] * f.receive + edges.relay[side][i] * f.relay,
    ),
  ) as [number[], number[]]
}

function evalPoints(a: number[], b: number[], f: SilkFrame, v: number, breathT = 0): Float32Array {
  const p = new Float32Array(26)
  const bow = Math.sin(v * Math.PI),
    roll = Math.sin(v * tau)
  const phi1 = 0.65 * breathT
  const phi2 = 1.12 * breathT
  const breathe = breathT !== 0
  for (let i = 0; i < 26; i += 2) {
    const s = i / 24
    const phase = (s + (i >= 18 ? f.send * (1 - s) : 0)) * tau
    const local = f.grip * ramp(s, 0.5 + f.x * 0.32, 0.22)
    const x = a[i] + (b[i] - a[i]) * v + local * (f.x * 50 + (0.5 - v) * 26),
      y = a[i + 1] + (b[i + 1] - a[i + 1]) * v + local * (f.y * 34 + 14)
    const z = Math.sin(phase + 0.55) * bow
    const waveX = breathe ? 3.8 * bow * Math.sin(phi1 + s * tau * 0.85) : 0
    const waveY = breathe
      ? (6.0 * Math.sin(phi1 + s * tau) + 2.3 * Math.cos(phi2 - s * tau * 1.3 + v * 2.1)) * bow
      : 0
    p[i] =
      380 +
      (x - 380) * (0.73 + 0.27 * f.unfold) +
      (21 * bow + 5 * roll) * (1 - 0.92 * f.relay) * Math.sin(phase) +
      f.x * z * 16 +
      waveX
    p[i + 1] =
      220 +
      (y - 220) * (0.43 + 0.57 * f.unfold) +
      Math.sin(phase + 0.22) * roll * 7 * (1 - 0.88 * f.relay) +
      Math.sin(phase * 2 + 2 * v) * ((1 - f.unfold) * 44 + f.y * 15 + f.grip * 25) +
      f.x * bow * 13 +
      waveY
  }
  return p
}

export function evalRibbonCubic(p: Float32Array, uNorm: number, segCount: number): { x: number; y: number } {
  const u = clamp(uNorm) * segCount
  const j = Math.floor(Math.min(segCount - 0.00001, u))
  const t = u - j
  const k = j * 6
  const a0 = (1 - t) ** 3
  const a1 = 3 * (1 - t) ** 2 * t
  const a2 = 3 * (1 - t) * t * t
  const a3 = t ** 3
  return {
    x: a0 * p[k] + a1 * p[k + 2] + a2 * p[k + 4] + a3 * p[k + 6],
    y: a0 * p[k + 1] + a1 * p[k + 3] + a2 * p[k + 5] + a3 * p[k + 7],
  }
}

export function paintSilk(ctx: CanvasRenderingContext2D, f: SilkFrame, dark: boolean) {
  const { width: w, height: h } = ctx.canvas
  ctx.setTransform(w / 760, 0, 0, h / 440, 0, 0)
  ctx.clearRect(0, 0, 760, 440)
  ctx.save()
  ctx.translate(380 + f.x * 13, 220 + f.y * 10)
  ctx.rotate(0.033 * f.x - 0.058 * f.grip)
  ctx.scale(1 - 0.065 * f.grip, 1 + 0.026 * f.grip)
  ctx.translate(-380, -220)
  const [a, b] = buildBlendEdges(f)
  const points = (v: number) => evalPoints(a, b, f, v, 0)

  const coord = f.progress == null ? null : clamp(f.progress)
  const cursor = f.sheen == null ? null : f.sheen * (1 - f.receive) + (1 - f.sheen) * f.receive
  let buffer = cache.get(ctx)
  if (!buffer || buffer.image.width !== w || buffer.image.height !== h) {
    const image = ctx.createImageData(w, h)
    buffer = { image, pixels: new Uint32Array(image.data.buffer) }
    cache.set(ctx, buffer)
  }
  const data = buffer.pixels,
    lut = colours[+dark]
  data.fill(0)
  const moving = cursor !== null
  const n = moving ? 24 : 36
  const steps = moving ? 28 : 44
  const paths = Array.from({ length: n + 1 }, (_, i) => points(i / n))
  let prev = new Float32Array((n + 1) * 3),
    row = new Float32Array(prev.length)
  const rotation = 0.033 * f.x - 0.058 * f.grip
  const cs = Math.cos(rotation),
    sn = Math.sin(rotation)
  const length = f.send > 0.999 ? 3 : 4
  for (let seg = 0; seg < length; seg++) {
    const i = seg * 6
    for (let k = seg ? 1 : 0; k <= steps; k++) {
      const t = k / steps,
        u = (seg + t) / 4
      const a0 = (1 - t) ** 3,
        a1 = 3 * t * (1 - t) ** 2,
        a2 = 3 * t * t * (1 - t),
        a3 = t ** 3
      const angle = tau * u + 0.36 * f.x + 0.21 * f.y
      const roll = Math.sin(angle * 2 - 0.82 + f.receive * 1.5) + 0.24 * Math.sin(angle * 3)
      const shadow =
        ramp(u, 0.32, 0.074) * f.send * 0.29 +
        ramp(u, 0.365, 0.094) * f.receive * 0.26 +
        (ramp(u, 0.238, 0.064) + ramp(u, 0.98, 0.054) * 0.45 + ramp(u, -0.02, 0.054) * 0.45) * f.relay * 0.24
      const motion = cursor === null ? 0 : 0.19 * Math.sin(cursor * Math.PI) * ramp(u, cursor, 0.085)
      const travel = coord === null ? 0 : 0.3 * ramp(u, coord * (1 - f.send * 0.25), 0.035)
      const highlight = 0.55 + 0.53 * Math.cos(angle * 2 + 0.25 * f.x)
      for (let q = 0; q <= n; q++) {
        const v = q / n,
          p = paths[q],
          j = q * 3
        const x = (a0 * p[i] + a1 * p[i + 2] + a2 * p[i + 4] + a3 * p[i + 6] - 380) * (1 - 0.065 * f.grip)
        const y = (a0 * p[i + 1] + a1 * p[i + 3] + a2 * p[i + 5] + a3 * p[i + 7] - 220) * (1 + 0.026 * f.grip)
        row[j] = (380 + f.x * 13 + x * cs - y * sn) * (w / 760) - 0.5
        row[j + 1] = (220 + f.y * 10 + y * cs + x * sn) * (h / 440) - 0.5
        const face = 0.47 + 0.15 * Math.cos(angle * 3 - 0.4 + v * 1.8) + 0.078 * Math.cos(v * 5 + angle * 2)
        const spec =
          ramp(v, 0.26 + 0.39 * roll + 0.2 * f.y, 0.13) * 0.12 + ramp(v, 0.62 + 0.43 * roll, 0.34) * 0.14
        const fresnel = ramp(v, highlight, 0.043) * 0.056
        const key =
          ramp(u, 0.715 - 0.1 * v + 0.024 * f.x, 0.043) * 0.3 + ramp(u, 0.136 + 0.019 * v, 0.032) * 0.27
        const rim = q === 0 || q === n ? 0.095 : 0.003 * Math.sin(q * 2.38)
        row[j + 2] =
          2047 *
          clamp(
            face + 0.82 * spec + fresnel + key + rim - 0.08 - v * 0.132 - shadow + motion + travel + f.light * 0.11,
          )
        if (q && (k || seg)) {
          triangle(
            data,
            lut,
            w,
            h,
            prev[j - 3],
            prev[j - 2],
            prev[j - 1],
            prev[j],
            prev[j + 1],
            prev[j + 2],
            row[j - 3],
            row[j - 2],
            row[j - 1],
          )
          triangle(
            data,
            lut,
            w,
            h,
            prev[j],
            prev[j + 1],
            prev[j + 2],
            row[j - 3],
            row[j - 2],
            row[j - 1],
            row[j],
            row[j + 1],
            row[j + 2],
          )
        }
      }
      const swap = prev
      prev = row
      row = swap
    }
  }
  ctx.putImageData(buffer.image, 0, 0)
  ctx.beginPath()
  for (let i = 0; i <= 56; i++) {
    const p = points(i / 56)
    ctx.moveTo(p[0], p[1])
    for (let j = 2; j < 26; j += 6) ctx.bezierCurveTo(p[j], p[j + 1], p[j + 2], p[j + 3], p[j + 4], p[j + 5])
  }
  ctx.lineWidth = 0.47
  ctx.strokeStyle = 'rgba(206,246,255,.085)'
  ctx.stroke()
  if (coord != null) {
    const p = points(0.49)
    const pt = evalRibbonCubic(p, coord, 4 - f.send)
    const glow = ctx.createRadialGradient(pt.x, pt.y, 0, pt.x, pt.y, 32)
    glow.addColorStop(0, '#ffffff')
    glow.addColorStop(0.16, '#c4fcffea')
    glow.addColorStop(1, '#92dfff00')
    ctx.fillStyle = glow
    ctx.fillRect(pt.x - 32, pt.y - 32, 64, 64)
    ctx.beginPath()
    ctx.arc(pt.x, pt.y, 4, 0, tau)
    ctx.fillStyle = 'white'
    ctx.fill()
  }
  ctx.restore()
}

export function paintWelcomeSilk(
  ctx: CanvasRenderingContext2D,
  f: SilkFrame,
  dark: boolean,
  opts: WelcomeSilkOptions,
) {
  const { width: w, height: h } = ctx.canvas
  ctx.setTransform(w / 760, 0, 0, h / 440, 0, 0)
  ctx.clearRect(0, 0, 760, 440)
  ctx.save()
  ctx.translate(380 + f.x * 13, 220 + f.y * 10)
  ctx.rotate(0.033 * f.x - 0.058 * f.grip)
  ctx.scale(1 - 0.065 * f.grip, 1 + 0.026 * f.grip)
  ctx.translate(-380, -220)

  const [a, b] = buildBlendEdges(f)
  const breath = opts.reducedMotion ? 0 : opts.breathT
  const points = (v: number, bt = breath) => evalPoints(a, b, f, v, bt)

  const cursor = f.sheen == null ? null : f.sheen * (1 - f.receive) + (1 - f.sheen) * f.receive
  let buffer = cache.get(ctx)
  if (!buffer || buffer.image.width !== w || buffer.image.height !== h) {
    const image = ctx.createImageData(w, h)
    buffer = { image, pixels: new Uint32Array(image.data.buffer) }
    cache.set(ctx, buffer)
  }
  const data = buffer.pixels
  const lut = colours[+dark]
  data.fill(0)

  const n = opts.quality === 'low' ? 20 : 32
  const steps = opts.quality === 'low' ? 24 : 38
  const paths = Array.from({ length: n + 1 }, (_, i) => points(i / n))
  let prev = new Float32Array((n + 1) * 3)
  let row = new Float32Array(prev.length)
  const rotation = 0.033 * f.x - 0.058 * f.grip
  const cs = Math.cos(rotation)
  const sn = Math.sin(rotation)
  const segCount = f.send > 0.999 ? 3 : 4

  for (let seg = 0; seg < segCount; seg++) {
    const i = seg * 6
    for (let k = seg ? 1 : 0; k <= steps; k++) {
      const t = k / steps
      const u = (seg + t) / 4
      const a0 = (1 - t) ** 3
      const a1 = 3 * t * (1 - t) ** 2
      const a2 = 3 * t * t * (1 - t)
      const a3 = t ** 3
      const angle = tau * u + 0.36 * f.x + 0.21 * f.y
      const roll = Math.sin(angle * 2 - 0.82 + f.receive * 1.5) + 0.24 * Math.sin(angle * 3)
      const shadow =
        ramp(u, 0.32, 0.074) * f.send * 0.29 +
        ramp(u, 0.365, 0.094) * f.receive * 0.26 +
        (ramp(u, 0.238, 0.064) + ramp(u, 0.98, 0.054) * 0.45 + ramp(u, -0.02, 0.054) * 0.45) * f.relay * 0.24
      const motion = cursor === null ? 0 : 0.22 * Math.sin(cursor * Math.PI) * ramp(u, cursor, 0.085)
      let pulseGlow = 0
      for (let pi = 0; pi < opts.pulses.length; pi++) {
        const pulse = opts.pulses[pi]
        const waveU = pulse.u + pulse.age * 0.55
        pulseGlow += (1 - pulse.age / 0.9) * 0.28 * ramp(u, waveU % 1, 0.055)
      }
      const highlight = 0.55 + 0.53 * Math.cos(angle * 2 + 0.25 * f.x)
      for (let q = 0; q <= n; q++) {
        const v = q / n
        const p = paths[q]
        const j = q * 3
        const x = (a0 * p[i] + a1 * p[i + 2] + a2 * p[i + 4] + a3 * p[i + 6] - 380) * (1 - 0.065 * f.grip)
        const y = (a0 * p[i + 1] + a1 * p[i + 3] + a2 * p[i + 5] + a3 * p[i + 7] - 220) * (1 + 0.026 * f.grip)
        row[j] = (380 + f.x * 13 + x * cs - y * sn) * (w / 760) - 0.5
        row[j + 1] = (220 + f.y * 10 + y * cs + x * sn) * (h / 440) - 0.5
        const face = 0.47 + 0.15 * Math.cos(angle * 3 - 0.4 + v * 1.8) + 0.078 * Math.cos(v * 5 + angle * 2)
        const spec =
          ramp(v, 0.26 + 0.39 * roll + 0.2 * f.y, 0.13) * 0.12 + ramp(v, 0.62 + 0.43 * roll, 0.34) * 0.14
        const fresnel = ramp(v, highlight, 0.043) * 0.06
        const key =
          ramp(u, 0.715 - 0.1 * v + 0.024 * f.x, 0.043) * 0.31 + ramp(u, 0.136 + 0.019 * v, 0.032) * 0.27
        const rim = q === 0 || q === n ? 0.1 : 0.003 * Math.sin(q * 2.38)
        row[j + 2] =
          2047 *
          clamp(
            face + 0.82 * spec + fresnel + key + rim - 0.08 - v * 0.132 - shadow + motion + pulseGlow + f.light * 0.12,
          )
        if (q && (k || seg)) {
          triangle(
            data,
            lut,
            w,
            h,
            prev[j - 3],
            prev[j - 2],
            prev[j - 1],
            prev[j],
            prev[j + 1],
            prev[j + 2],
            row[j - 3],
            row[j - 2],
            row[j - 1],
          )
          triangle(
            data,
            lut,
            w,
            h,
            prev[j],
            prev[j + 1],
            prev[j + 2],
            row[j - 3],
            row[j - 2],
            row[j - 1],
            row[j],
            row[j + 1],
            row[j + 2],
          )
        }
      }
      const swap = prev
      prev = row
      row = swap
    }
  }
  ctx.putImageData(buffer.image, 0, 0)

  // Pass 2: High-density 112-strand woven filaments (2 batched strokes)
  const totalStrands = Math.max(24, opts.strands)
  ctx.beginPath()
  for (let i = 0; i <= totalStrands; i += 2) {
    const p = points(i / totalStrands, breath)
    ctx.moveTo(p[0], p[1])
    for (let j = 2; j < 26; j += 6) ctx.bezierCurveTo(p[j], p[j + 1], p[j + 2], p[j + 3], p[j + 4], p[j + 5])
  }
  ctx.lineWidth = 0.48
  ctx.strokeStyle = dark ? 'rgba(210, 246, 255, 0.13)' : 'rgba(206, 246, 255, 0.095)'
  ctx.stroke()

  ctx.beginPath()
  for (let i = 1; i < totalStrands; i += 2) {
    const p = points(i / totalStrands, breath ? breath + 0.35 : 0)
    ctx.moveTo(p[0], p[1])
    for (let j = 2; j < 26; j += 6) ctx.bezierCurveTo(p[j], p[j + 1], p[j + 2], p[j + 3], p[j + 4], p[j + 5])
  }
  ctx.lineWidth = 0.34
  ctx.strokeStyle = dark ? 'rgba(145, 182, 255, 0.08)' : 'rgba(145, 182, 255, 0.055)'
  ctx.stroke()

  // Pass 3: Luminous traveling data-packets + tapered Bézier light trails
  const effectiveSegs = 4 - f.send
  for (let i = 0; i < opts.packets.length; i++) {
    const pkt = opts.packets[i]
    const p = points(pkt.strandV, breath)
    const dir = pkt.speed >= 0 ? 1 : -1
    const edgeFade = Math.min(1, pkt.u * 9, (1 - pkt.u) * 9)
    const alpha = Math.max(0, Math.min(1, f.relay > 0.6 ? 1 : edgeFade))
    if (alpha <= 0.02) continue

    const isEmerald = pkt.color === 'emerald' || (f.relay > 0.5 && pkt.u > 0.5)
    const trailSteps = 6
    const head = evalRibbonCubic(p, pkt.u, effectiveSegs)
    const tailU = clamp(pkt.u - dir * pkt.tailSpan)
    const tail = evalRibbonCubic(p, tailU, effectiveSegs)

    ctx.beginPath()
    ctx.moveTo(head.x, head.y)
    for (let s = 1; s <= trailSteps; s++) {
      const sampleU = clamp(pkt.u - dir * pkt.tailSpan * (s / trailSteps))
      const pt = evalRibbonCubic(p, sampleU, effectiveSegs)
      ctx.lineTo(pt.x, pt.y)
    }
    const grad = ctx.createLinearGradient(head.x, head.y, tail.x, tail.y)
    if (isEmerald) {
      grad.addColorStop(0, `rgba(225, 255, 242, ${(0.92 * alpha).toFixed(3)})`)
      grad.addColorStop(0.45, `rgba(122, 223, 188, ${(0.55 * alpha).toFixed(3)})`)
      grad.addColorStop(1, 'rgba(19, 113, 81, 0)')
    } else {
      grad.addColorStop(0, `rgba(255, 255, 255, ${(0.92 * alpha).toFixed(3)})`)
      grad.addColorStop(0.45, `rgba(155, 212, 255, ${(0.55 * alpha).toFixed(3)})`)
      grad.addColorStop(1, 'rgba(41, 117, 254, 0)')
    }
    ctx.lineCap = 'round'
    ctx.lineWidth = pkt.burst ? 3.2 : 2.3
    ctx.strokeStyle = grad
    ctx.stroke()

    const haloR = pkt.burst ? 32 : 22
    const glow = ctx.createRadialGradient(head.x, head.y, 0, head.x, head.y, haloR)
    glow.addColorStop(0, `rgba(255, 255, 255, ${(0.95 * alpha).toFixed(3)})`)
    glow.addColorStop(
      0.24,
      isEmerald
        ? `rgba(122, 223, 188, ${(0.78 * alpha).toFixed(3)})`
        : `rgba(166, 224, 255, ${(0.78 * alpha).toFixed(3)})`,
    )
    glow.addColorStop(1, isEmerald ? 'rgba(122, 223, 188, 0)' : 'rgba(146, 223, 255, 0)')
    ctx.fillStyle = glow
    ctx.fillRect(head.x - haloR, head.y - haloR, haloR * 2, haloR * 2)

    ctx.beginPath()
    ctx.arc(head.x, head.y, pkt.radius, 0, tau)
    ctx.fillStyle = `rgba(255, 255, 255, ${alpha.toFixed(3)})`
    ctx.fill()
  }

  // Pass 4: Interactive click/tap pulse rings
  for (let i = 0; i < opts.pulses.length; i++) {
    const pulse = opts.pulses[i]
    const k = clamp(pulse.age / 0.85)
    if (k >= 1) continue
    const p = points(pulse.strandV, breath)
    const pt = evalRibbonCubic(p, pulse.u, effectiveSegs)
    const r = 8 + k * 44
    ctx.beginPath()
    ctx.arc(pt.x, pt.y, r, 0, tau)
    ctx.lineWidth = 1.6 * (1 - k)
    ctx.strokeStyle = `rgba(206, 246, 255, ${(0.65 * (1 - k)).toFixed(3)})`
    ctx.stroke()
  }

  ctx.restore()
}
