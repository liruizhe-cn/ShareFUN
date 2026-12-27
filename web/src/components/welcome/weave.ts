/** Screen-space projection of a folded textile. Each longitudinal section
 * carries its own tension, highlight and travel. No bitmap displacement. */
export type Weave = {
  receive: number
  relay: number
  x: number
  y: number
  time: number
  entry: number
  pulse: number
  origin: number
  night: boolean
}
const { sin, cos, PI, max, min, exp } = Math
const sat = (x: number) => max(0, min(1, x))
const bell = (x: number, w: number) => exp((-x * x) / (w * w))
const dyes = [
  [2, 8, 64],
  [7, 19, 135],
  [9, 43, 206],
  [20, 78, 238],
  [43, 121, 255],
  [117, 179, 255],
  [209, 237, 255],
  [252, 255, 255],
]
const palette = Array.from({ length: 512 }, (_, i) => {
  const v = (i / 512) * (dyes.length - 1),
    k = Math.floor(v)
  return 'rgb(' + dyes[k].map((a, j) => Math.round(a + (dyes[k + 1][j] - a) * (v - k))).join(',') + ')'
})
export function weave(ctx: CanvasRenderingContext2D, f: Weave, lanes: number) {
  const { receive: r, relay: b, x, y, time: t, entry, pulse, night } = f
  const canvas = ctx.canvas
  ctx.setTransform(canvas.width / 1000, 0, 0, canvas.height / 600, 0, 0)
  ctx.clearRect(0, 0, 1000, 600)
  const s = sin(t * 0.78),
    h = cos(t * 0.64),
    lift = (1 - entry) * 132
  const offset = x * 22 + s * 5
  const path = (v: number) => {
    const bow = sin(PI * v),
      bend = bow * (17 + 6 * s),
      fall = lift * (v - 0.5) * 1.8
    const l = x * 6 + y * 18 + fall,
      m = y * 12 + fall * 0.58
    const yy = (u: number) =>
      pulse < 0 ? 0 : 14 * bell(Math.abs(u - f.origin) - pulse, 0.1) * sin(v * PI + 0.5)
    const p = new Path2D()
    p.moveTo(-40, 332 + v * 144 + 10 * r - 76 * b + l + 22 * s)
    p.bezierCurveTo(
      85 + offset,
      323 + v * 127 + 96 * r - 9 * b + l,
      109 + offset,
      213 + 155 * v + 144 * r - 60 * b + bend + yy(0.2) + l,
      242 + offset,
      213 + 116 * v + 133 * r - 12 * b + l + bend + yy(0.28),
    )
    p.bezierCurveTo(
      378 + offset,
      213 + 77 * v + 122 * r + 35 * b + l + bend,
      402 - offset,
      411 - 99 * v - 228 * r + 24 * b + m + 8 * h + yy(0.42),
      571 - offset + v * 43,
      411 - 101 * v - 174 * r - 28 * b + m + 8 * h - bend + yy(0.57),
    )
    p.bezierCurveTo(
      781 - offset,
      411 - 104 * v - 125 * r - 99 * b + m - 8 * s - bend + yy(0.78),
      786 + offset,
      83 + v * 156 + 325 * r - 30 * b + l - 18 * h + yy(0.9),
      1040,
      96 + v * 154 + 240 * r + 225 * b + l - 18 * h,
    )
    return p
  }
  // The sheen travels across the warp. Palette and gradients are evaluated
  // per strand rather than per screen pixel, so high DPI stays affordable.
  const gloss = sin(0.6 * t) * 0.045 + x * 0.045
  const steps = 28
  const width = max(1.1, 225 / lanes)
  ctx.lineJoin = 'round'
  for (let n = 0; n <= lanes; n++) {
    const v = n / lanes,
      uv = v * PI,
      trough = sin(uv * 2 + 0.8)
    const spread = sin(uv) * 0.054,
      fringe = n === 0 || n === lanes
    const grain = 0.018 * sin(n * 81.43) + 0.01 * cos(n * 14.18)
    const shade = ctx.createLinearGradient(0, 0, 1000, 0)
    for (let k = 0; k <= steps; k++) {
      const u = k / steps
      const crest = 0.12 + 0.15 * sin(uv + 1.7) + gloss + 0.24 * r
      const gleam = 0.72 + 0.155 * cos(uv + 1.08) + gloss - 0.16 * b
      const warp = 0.075 * sin(uv * 2.4 + u * 9 + 0.35 * h) + 0.058 * cos(uv * 4.2 - u * 6 + 0.3 * s)
      const occlusion =
        0.26 * bell(u - 0.363 - 0.055 * v + 0.08 * r, 0.085) + 0.135 * bell(u - 0.79 + 0.12 * v, 0.078)
      const light =
        0.49 +
        0.1 * cos(u * 18 - uv + gloss * 10) +
        warp +
        grain +
        spread -
        0.135 * v -
        0.024 * trough +
        0.33 * bell(u - crest, 0.065) +
        0.35 * bell(u - gleam, 0.085) +
        0.16 * bell(u - 0.91 + 0.07 * v, 0.049) -
        occlusion +
        (pulse < 0 ? 0 : 0.32 * bell(Math.abs(u - f.origin) - pulse, 0.055)) +
        (fringe ? 0.27 : 0) +
        (night ? 0.035 : 0) -
        0.2 * r * bell(u - 0.5, 0.22)
      shade.addColorStop(u, palette[Math.round(511 * sat(light))])
    }
    ctx.strokeStyle = shade
    ctx.lineWidth = fringe ? 1.1 : width
    ctx.globalAlpha = fringe ? 0.84 : 0.88
    ctx.stroke(path(v))
  }
  // A small number of loose filaments express the silhouette at its edges.
  ctx.lineWidth = 0.53
  for (let i = 1; i <= 11; i++) {
    ctx.globalAlpha = (12 - i) * 0.018
    ctx.strokeStyle = night ? '#95cfff' : '#237aff'
    ctx.stroke(path(-i * 0.006))
    ctx.stroke(path(1 + i * 0.004))
  }
  ctx.globalAlpha = 1
}
