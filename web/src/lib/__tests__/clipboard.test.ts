import assert from 'node:assert/strict'
import test from 'node:test'
import type { SpaceDTO, SpaceLinkDTO } from '../../types'
import { copyToClipboard, getQuickLink } from '../clipboard.ts'

const url = 'https://example.test/s/文档?x=1&y=2'

test('copy invokes secure write immediately and never reports success before the promise settles', async (t) => {
  const writes: string[] = []
  let resolve!: () => void
  const pending = new Promise<void>((done) => { resolve = done })
  const globals = {
    window: { isSecureContext: true },
    navigator: { clipboard: { writeText: (value: string) => { writes.push(value); return pending } } },
  }
  install(t, globals)
  assert.equal(await copyToClipboard(''), false)
  const attempt = copyToClipboard(url)
  assert.deepEqual(writes, [url])
  resolve()
  assert.equal(await attempt, true)
})

function install(t: test.TestContext, props: Record<string, unknown>) {
  for (const [name, value] of Object.entries(props)) {
    const old = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { value, configurable: true })
    t.after(() => {
      if (old) Object.defineProperty(globalThis, name, old)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
}

for (const mode of ['http', 'denied', 'no-event', 'throws', 'returns-false']) {
  test(`copy fallback in modal: ${mode}`, async (t) => {
    const writes: string[] = []
    let listener: (event: unknown) => void
    let mounted = false
    class Button {
      isConnected = true
      closest() { return dialog }
      focus() { doc.activeElement = this }
    }
    const trigger = new Button()
    const dialog = { appendChild: () => { mounted = true } }
    const field = {
      style: {}, value: '', select() {},
      focus() { if (mounted) doc.activeElement = this },
      addEventListener: (_: string, fn: typeof listener) => { listener = fn },
      setSelectionRange: (start: number, end: number) => assert.deepEqual([start, end], [0, url.length]),
      remove() { mounted = false },
    }
    const doc = {
      activeElement: trigger as unknown,
      createElement: () => field,
      execCommand: (command: string) => {
        assert.equal(command, 'copy')
        assert.equal(doc.activeElement, field)
        if (mode === 'throws') throw Error('not permitted')
        if (mode === 'no-event') return true
        listener({
          clipboardData: { setData: (type: string, value: string) => {
            assert.equal(type, 'text/plain')
            writes.push(value)
          }},
          preventDefault() {},
        })
        return mode !== 'returns-false'
      },
    }
    install(t, {
      document: doc, HTMLElement: Button, window: { isSecureContext: mode === 'denied' },
      navigator: { clipboard: { writeText: () => Promise.reject(Error('denied')) } },
    })
    const ok = await copyToClipboard(url, trigger as unknown as HTMLButtonElement)
    assert.equal(ok, mode === 'http' || mode === 'denied')
    if (ok) assert.deepEqual(writes, [url])
    assert.equal(mounted, false)
    assert.equal(doc.activeElement, trigger)
  })
}

test('quick copy selects the correct capability and rejects ambiguous, paused or unusable links', () => {
  const download = { url, role: 'download' } as SpaceLinkDTO
  const upload = { url: 'https://example.test/u/file', role: 'upload' } as SpaceLinkDTO
  const both = { url: 'https://example.test/x/file', role: 'both' } as SpaceLinkDTO
  const space = { status: 'active', mode: 'send', intake_state: 'open', links: [download] } as SpaceDTO
  assert.equal(getQuickLink(space), download)
  assert.equal(getQuickLink({ ...space, links: [download, download] }), undefined)
  assert.equal(getQuickLink({ ...space, links: [{ ...download, revoked: true }] }), undefined)
  assert.equal(getQuickLink({ ...space, links: [{ ...download, paused: true }] }), undefined)
  assert.equal(getQuickLink({ ...space, status: 'paused' }), undefined)
  assert.equal(getQuickLink({ ...space, expires_at: 1 }), undefined)
  assert.equal(getQuickLink({ ...space, trashed_at: 1 }), undefined)
  assert.equal(getQuickLink({ ...space, mode: 'receive' }), undefined)
  assert.equal(getQuickLink({ ...space, mode: 'receive', links: [upload] }), upload)
  assert.equal(getQuickLink({ ...space, mode: 'receive', links: [upload], intake_state: 'closed' }), undefined)
  assert.equal(getQuickLink({ ...space, mode: 'relay', links: [download, upload] }), undefined)
  assert.equal(getQuickLink({ ...space, mode: 'relay', links: [upload] }), undefined)
  assert.equal(getQuickLink({ ...space, mode: 'relay', bidirectional: true, links: [both] }), both)
})

test('a late permission denial for A must not run fallback after B has been copied', async (t) => {
  let rejectA!: (reason: Error) => void
  let clipboard = ''
  const pending = new Promise<void>((_, reject) => {rejectA = reject})
  install(t, {
    window: { isSecureContext: true },
    navigator: {clipboard:{writeText: async (value:string) => {
      if (value==='A') return pending
      clipboard = value
    }}},
    document: {createElement: () => {throw new Error('stale fallback')}},
  })
  let current = 'A'
  const first=copyToClipboard('A', undefined, ()=>current==='A')
  current='B'
  assert.equal(await copyToClipboard('B'), true)
  rejectA(new Error('denied'))
  assert.equal(await first,false)
  assert.equal(clipboard,'B')
})
