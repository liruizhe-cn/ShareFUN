import { build } from 'esbuild'
import { writeFile } from 'node:fs/promises'
const files = (
  await build({
    entryPoints: ['preview/Preview.tsx'],
    write: false,
    bundle: true,
    minify: true,
    platform: 'browser',
    jsx: 'automatic',
    format: 'iife',
    target: 'es2022',
    outfile: 'preview.js',
    define: { 'process.env.NODE_ENV': '"production"' },
  })
).outputFiles
const entry = (end) => files.find((f) => f.path.endsWith(end)).text
const html = `<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1,viewport-fit=cover">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:;">
<link rel="icon" href="data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCA2NCA2NCIgZmlsbD0ibm9uZSI+PGRlZnM+PGxpbmVhckdyYWRpZW50IGlkPSJmb2xkIiB4MT0iMjAiIHkxPSIyNyIgeDI9IjQxIiB5Mj0iNDAiIGdyYWRpZW50VW5pdHM9InVzZXJTcGFjZU9uVXNlIj48c3RvcCBzdG9wLWNvbG9yPSIjQTRCQ0ZGIi8+PHN0b3Agb2Zmc2V0PSIxIiBzdG9wLWNvbG9yPSJ3aGl0ZSIvPjwvbGluZWFyR3JhZGllbnQ+PC9kZWZzPjxyZWN0IHdpZHRoPSI2NCIgaGVpZ2h0PSI2NCIgcng9IjE1IiBmaWxsPSIjMDc0NERGIi8+PHBhdGggZD0iTTE3IDMxLjNDOS4yIDIyLjYgMTcuNiAxMCAzMCAxMEg1NUw0Ny40IDIwLjZIMzFDMjguMyAyMC42IDI1LjggMjIuNSAyMy41IDI0LjhMMTcgMzEuM1oiIGZpbGw9IndoaXRlIi8+PHBhdGggZD0iTTE3IDMxLjNMMjMuNSAyNC44TDQyLjMgMzAuNkM1Ni44IDM1IDQ5LjMgNTQgMzQgNTRIOUwxNy4yIDQzLjFIMzMuN0MzNi4yIDQzLjEgMzguOSA0MS45IDQwLjYgNDBMMjEuNSAzNEMxOS40IDMzLjMgMTggMzIuMyAxNyAzMS4zWiIgZmlsbD0idXJsKCNmb2xkKSIvPjwvc3ZnPg=="><title>ShareFUN 2.0 · 交互预览</title><style>${entry('.css')}</style>
</head><body><div id="root"></div><script>${entry('.js').replaceAll('</script', '<\\/script')}</script></body></html>`
await writeFile(process.argv[2] || '../ShareFUN-2.0-Preview.html', html)
