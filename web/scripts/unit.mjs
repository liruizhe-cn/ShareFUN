import { build } from 'esbuild'
import { spawnSync } from 'node:child_process'
import { mkdtemp, readdir, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const suite = 'src/lib/__tests__'
const cases = (await readdir(suite)).filter((name) => name.endsWith('.test.ts')).sort()
const outdir = await mkdtemp(join(tmpdir(), 'sharefun-test-'))
try {
  await build({
    entryPoints: cases.map((name) => join(suite, name)),
    platform: 'node',
    format: 'cjs',
    bundle: true,
    outdir,
  })
  const result = spawnSync(
    process.execPath,
    ['--test', ...cases.map((name) => join(outdir, name.replace(/\.ts$/, '.js')))],
    { stdio: 'inherit' },
  )
  if (result.error) throw result.error
  process.exitCode = result.status ?? 1
} finally {
  await rm(outdir, { recursive: true, force: true })
}
