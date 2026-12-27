import { build } from 'esbuild'
import { readFile, writeFile } from 'node:fs/promises'
const result = await build({
  entryPoints: ['preview/Welcome.tsx'],
  bundle: true,
  write: false,
  jsx: 'automatic',
  platform: 'browser',
  target: 'es2022',
  outfile: 'welcome.js',
  minify: true,
  external: ['/fonts/*'],
  define: { 'process.env.NODE_ENV': '"production"' },
})
const entry = (ext) => result.outputFiles.find((x) => x.path.endsWith(ext)).text
const data = async (path) => (await readFile('public/' + path)).toString('base64')
const font = 'fonts/manrope-latin-wght-normal.woff2'
const css = entry('.css').replace('/' + font, 'data:font/woff2;base64,' + (await data(font)))
const html = `<!DOCTYPE html><html lang="zh-Hans"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; img-src data:; style-src 'unsafe-inline'; font-src data:"><title>ShareFUN 2.0 · Welcome</title><link rel="icon" href="data:image/svg+xml;base64,${await data('sharefun.svg')}"><style>${css}</style></head><body><div id="root"></div><script>${entry('.js').replaceAll('</script', '<\\/script')}</script><!-- ${(await readFile('public/fonts/LICENSE', 'utf8')).replaceAll('--', '—')} --></body></html>`
await writeFile(process.argv[2] || '../ShareFUN-2.0-Welcome.html', html)
