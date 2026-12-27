import assert from 'node:assert/strict'
import test from 'node:test'
import { computeTransferPercentage, computeAriaProgress } from '../progress.ts'
import { parseRoute, buildRoutePath } from '../router.ts'
import { assertByteStringHeaders, TusUploadController } from '../uploader.ts'

test('computeTransferPercentage clamps below 100 until ready', () => {
  assert.equal(computeTransferPercentage(999, 1000, 'uploading'), 99)
  assert.equal(computeTransferPercentage(1000, 1000, 'uploading'), 99)
  assert.equal(computeTransferPercentage(1000, 1000, 'verifying'), 99)
  assert.equal(computeTransferPercentage(1000, 1000, 'ready'), 100)
  assert.equal(computeAriaProgress(1000, 1000, 'verifying').valueNow, undefined)
})

test('router parseRoute and buildRoutePath round-trip cleanly', () => {
  assert.deepEqual(parseRoute('/'), { kind: 'studio', mode: 'send' })
  assert.deepEqual(parseRoute('/', '?mode=relay'), { kind: 'studio', mode: 'relay' })
  assert.deepEqual(parseRoute('/files/trash'), { kind: 'files', view: 'trash' })
  assert.deepEqual(parseRoute('/files/abc123'), { kind: 'files', view: 'all', spaceId: 'abc123' })
  assert.deepEqual(parseRoute('/u/sf_cu_token123'), { kind: 'guest', prefix: 'u', token: 'sf_cu_token123' })
  assert.equal(buildRoutePath({ kind: 'files', view: 'trash' }), '/files/trash')
  assert.equal(buildRoutePath({ kind: 'studio', mode: 'receive' }), '/?mode=receive')
})

test('assertByteStringHeaders rejects non-ASCII headers and accepts ASCII tokens', () => {
  assert.deepEqual(assertByteStringHeaders({ 'X-ShareFun-Guest-Session': 'abc_123' }), {
    'X-ShareFun-Guest-Session': 'abc_123',
  })
  assert.throws(() => assertByteStringHeaders({ 'X-ShareFun-Uploader-Name': '张伟' }), /Non-ByteString/)
})

test('TusUploadController sync cancel/pause during async fingerprint never calls start() and keeps headers ByteString-safe', async () => {
  let startCalls = 0
  let capturedHeaders: Record<string, string> = {}
  let capturedMeta: Record<string, string> = {}

  const fakeFile = new File(['中文文件内容测试'], '测试原片.mov', { type: 'video/quicktime' })

  const ctrl = new TusUploadController(
    {
      spaceId: 'sp1',
      isAdmin: false,
      guestSessionToken: 'sess_ascii_123',
      uploaderName: '张伟',
      uploaderNote: '第一行\n第二行中文备注',
    },
    () => {},
    undefined,
    {
      uploadFactory: (_file, opts) => {
        capturedHeaders = (opts.headers || {}) as Record<string, string>
        capturedMeta = (opts.metadata || {}) as Record<string, string>
        return {
          url: null,
          start: () => {
            startCalls++
          },
          abort: () => {},
          findPreviousUploads: async () => {
            await new Promise((r) => setTimeout(r, 25))
            return []
          },
          resumeFromPreviousUpload: () => {},
        }
      },
      verifyRemoteOffset: async () => null,
    },
  )

  // Add file and IMMEDIATELY cancel synchronously before fingerprint/findPreviousUploads resolves
  const [id1] = ctrl.addFiles([{ file: fakeFile, relPath: '' }])
  ctrl.cancel(id1)

  // Add second file and IMMEDIATELY pause synchronously
  const [id2] = ctrl.addFiles([{ file: fakeFile, relPath: '' }])
  ctrl.pause(id2)

  await new Promise((r) => setTimeout(r, 60))
  assert.equal(startCalls, 0, 'cancelled/paused tasks must NEVER invoke upload.start() after async prep resolves')

  // Resume id2 -> now start() MUST be called once, with Unicode strictly in metadata and NOT in HTTP headers!
  ctrl.resume(id2)
  await new Promise((r) => setTimeout(r, 60))
  assert.equal(startCalls, 1)
  assert.equal(capturedHeaders['X-ShareFun-Uploader-Name'], undefined)
  assert.equal(capturedHeaders['X-ShareFun-Uploader-Note'], undefined)
  assert.equal(capturedMeta.uploaderName, '张伟')
  assert.equal(capturedMeta.uploaderNote, '第一行\n第二行中文备注')

  ctrl.destroy()
})

import type { UploadOptions, PreviousUpload, DetailedError } from 'tus-js-client'
import { computeBatchProgress } from '../progress.ts'
import { friendlyTusError, loadInterruptedHints } from '../uploader.ts'

async function until(check: () => boolean) {
  for (let i = 0; i < 200; i++) {
    if (check()) return
    await new Promise((resolve) => setTimeout(resolve, 5))
  }
  assert.fail('timed out waiting for upload state')
}

const item = (name = '原片.jpg') => ({ file: new File(['1234567890'], name), relPath: '' })
const previous = (id: string, created: string): PreviousUpload => ({
  size: 10,
  uploadUrl: '/api/v1/tus/' + id,
  parallelUploadUrls: null,
  metadata: {},
  creationTime: created,
  urlStorageKey: id,
})

test('weighted batch progress keeps completed files, excludes cancellations and cannot round to 100', () => {
  const large = { state: 'ready', size: 900, uploadedBytes: 900 } as const
  const small = { state: 'uploading', size: 100, uploadedBytes: 0 } as const
  assert.equal(computeBatchProgress([large, small]), 0.9)
  assert.equal(computeBatchProgress([large, small, { ...large, state: 'cancelled' }]), 0.9)
  assert.equal(computeBatchProgress([large, { ...small, state: 'verifying', uploadedBytes: 100 }]), 0.99)
  assert.equal(computeBatchProgress([large]), undefined)
  assert.equal(computeBatchProgress([{ ...small, size: 0 }]), 0)
  assert.equal(computeBatchProgress([]), undefined)
})

test('folder selection preserves directory and filename, including Unicode; resume is idempotent', async (t) => {
  const front = item('夕暮れ.jpg')
  Object.defineProperty(front.file, 'webkitRelativePath', { value: '旅行/东京/夕暮れ.jpg' })
  const starts: UploadOptions[] = []
  const ctrl = new TusUploadController(
    { spaceId: 'album', isAdmin: true }, () => {}, undefined, {
      uploadFactory: (_, opts) => ({
        url: null,
        findPreviousUploads: async () => [],
        resumeFromPreviousUpload() {},
        start() { starts.push(opts) },
        abort() {},
      }),
    },
  )
  t.after(() => ctrl.destroy())
  const [id] = ctrl.addFiles([{ ...front, relPath: '旅行/东京' }])
  await until(() => starts.length === 1)
  assert.equal(starts[0].metadata?.relativePath, '旅行/东京/夕暮れ.jpg')
  ctrl.pause(id)
  ctrl.resume(id)
  ctrl.resume(id)
  await until(() => starts.length === 2)
  starts[0].onProgress?.(10, 10)
  starts[0].onError?.(new Error('delayed error'))
  assert.equal(ctrl.getTasks()[0].state, 'uploading')
  assert.equal(ctrl.getTasks()[0].uploadedBytes, 0)
  starts[1].onSuccess?.({} as never)
  starts[1].onError?.(new Error('late callback after success'))
  assert.equal(ctrl.getTasks()[0].state, 'ready')
  assert.equal(ctrl.getTasks()[0].percentage, 100)
  assert.equal(starts.length, 2)
})

test('adapter startup exception frees a slot; a failed file never blocks the remaining queue', async (t) => {
  const starts: string[] = []
  const ctrl = new TusUploadController(
    { spaceId: 'receive', isAdmin: false, guestSessionToken: 'local-demo' }, () => {}, undefined, {
      uploadFactory: (file) => ({
        url: null,
        findPreviousUploads: async () => [],
        resumeFromPreviousUpload() {},
        start() {
          if (file.name === 'bad') throw new Error('file not readable')
          starts.push(file.name)
        },
        abort() {},
      }),
    },
  )
  t.after(() => ctrl.destroy())
  const ids = ctrl.addFiles(['bad', 'A', 'B', 'C', 'D'].map(item))
  await until(() => starts.length === 3)
  assert.equal(ctrl.getTasks()[0].state, 'error')
  assert.equal(ctrl.getTasks()[4].state, 'queued')
  ctrl.cancel(ids[1])
  await until(() => starts.length === 4)
  assert.deepEqual(starts.sort(), ['A', 'B', 'C', 'D'])
})

test('resume skips stale records and continues from the server offset without relying on storage', async (t) => {
  const calls: string[] = []
  const resumed: string[] = []
  const starts: UploadOptions[] = []
  const ctrl = new TusUploadController(
    { spaceId: 'relay', isAdmin: false, guestSessionToken: 'local-demo' }, () => {}, undefined, {
      uploadFactory: (_, opts) => ({
        url: null,
        findPreviousUploads: async () => starts.length ? [] : [
          previous('live', '2026-01-01'),
          previous('stale', '2026-01-02'),
        ],
        resumeFromPreviousUpload(prev) {
          this.url = prev.uploadUrl
          resumed.push(this.url!)
        },
        start() { starts.push(opts) },
        abort() {},
      }),
      verifyRemoteOffset: async (url, headers) => {
        assert.equal(headers['X-ShareFun-Guest-Session'], 'local-demo')
        calls.push(url)
        return url.endsWith('live') ? 6 : null
      },
    },
  )
  t.after(() => ctrl.destroy())
  const [id] = ctrl.addFiles([item()])
  await until(() => starts.length === 1)
  assert.equal(ctrl.getTasks()[0].resumedFromBytes, 6)
  starts[0].onProgress?.(9, 10)
  ctrl.pause(id)
  ctrl.resume(id)
  await until(() => starts.length === 2)
  assert.equal(ctrl.getTasks()[0].percentage, 60)
  assert.deepEqual(calls, ['/api/v1/tus/stale', '/api/v1/tus/live', '/api/v1/tus/live'])
  assert.deepEqual(resumed, ['/api/v1/tus/live', '/api/v1/tus/live'])
})

test('a transient HEAD failure never turns into a second upload, and cancelling aborts the next probe', async (t) => {
  let attempts = 0
  let starts = 0
  let aborted = false
  const ctrl = new TusUploadController(
    { spaceId: 'album', isAdmin: true }, () => {}, undefined, {
      uploadFactory: () => ({
        url: null,
        findPreviousUploads: async () => [previous('partial', '2026-01-01')],
        resumeFromPreviousUpload() {},
        start() { starts++ },
        abort() {},
      }),
      verifyRemoteOffset: async (_url, _headers, signal) => {
        attempts++
        if (attempts === 1) throw new Error('response code: 503')
        return new Promise((_, reject) => {
          signal.addEventListener('abort', () => {
            aborted = true
            reject(new Error('cancelled'))
          })
        })
      },
    },
  )
  t.after(() => ctrl.destroy())
  const [id] = ctrl.addFiles([item()])
  await until(() => ctrl.getTasks()[0].state === 'error')
  assert.match(ctrl.getTasks()[0].errorMessage!, /较忙/)
  ctrl.resume(id)
  await until(() => attempts === 2)
  ctrl.cancel(id)
  assert.equal(aborted, true)
  assert.equal(starts, 0)
  assert.equal(ctrl.getTasks().length, 0)
})

test('only server-confirmed progress is persisted and private storage errors do not block completion', async (t) => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'localStorage', original)
    else Reflect.deleteProperty(globalThis, 'localStorage')
  })
  let saved: string | null = null
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: { getItem: () => saved, setItem: (_: string, value: string) => { saved = value } },
  })
  let callbacks: UploadOptions
  const ctrl = new TusUploadController(
    { spaceId: 'album', isAdmin: true }, () => {}, undefined, {
      uploadFactory: (_, opts) => ({
        url: null,
        findPreviousUploads: async () => [],
        resumeFromPreviousUpload() {},
        start() { callbacks = opts },
        abort() {},
      }),
    },
  )
  t.after(() => ctrl.destroy())
  ctrl.addFiles([item()])
  await until(() => !!callbacks)
  callbacks!.onProgress?.(9, 10)
  assert.deepEqual(loadInterruptedHints('album'), [])
  callbacks!.onChunkComplete?.(6, 6, 10)
  assert.equal(loadInterruptedHints('album')[0].uploadedBytes, 6)
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    get: () => { throw new Error('storage blocked') },
  })
  callbacks!.onSuccess?.({} as never)
  assert.equal(ctrl.getTasks()[0].state, 'ready')
})

test('reconnecting resumes only offline uploads, keeping pauses and permanent errors intact', async (t) => {
  const win = new EventTarget()
  Object.defineProperty(globalThis, 'window', { configurable: true, value: win })
  t.after(() => Reflect.deleteProperty(globalThis, 'window'))
  const starts: Record<string, UploadOptions[]> = { A: [], B: [], C: [] }
  const ctrl = new TusUploadController(
    { spaceId: 'relay', isAdmin: false, guestSessionToken: 'local-demo' }, () => {}, undefined, {
      uploadFactory: (file, opts) => ({
        url: null,
        findPreviousUploads: async () => [],
        resumeFromPreviousUpload() {},
        start() { starts[file.name].push(opts) },
        abort() {},
      }),
    },
  )
  t.after(() => ctrl.destroy())
  const [a] = ctrl.addFiles(['A', 'B', 'C'].map(item))
  await until(() => Object.values(starts).every((arr) => arr.length === 1))
  const err = (status: number, body: string) => ({
    originalResponse: { getStatus: () => status, getBody: () => body },
  } as unknown as DetailedError)
  const retry = starts.C[0].onShouldRetry!
  assert.equal(retry(err(507, 'QUOTA_EXCEEDED_USER'), 0, {}), false)
  assert.equal(retry(err(409, 'ERR_ONE_TIME_CLAIMED'), 0, {}), false)
  assert.equal(retry(err(503, 'SERVER_BUSY'), 0, {}), true)
  ctrl.pause(a)
  starts.B[0].onError?.(new Error('response code: 403'))
  win.dispatchEvent(new Event('offline'))
  assert.deepEqual(ctrl.getTasks().map((task) => task.state), ['paused', 'error', 'paused_offline'])
  win.dispatchEvent(new Event('online'))
  await until(() => starts.C.length === 2)
  assert.deepEqual(ctrl.getTasks().map((task) => task.state), ['paused', 'error', 'uploading'])
  assert.equal(starts.A.length, 1)
  assert.equal(starts.B.length, 1)
})

test('errors use the HTTP response status and body, never coincidental digits in the upload URL', () => {
  assert.match(friendlyTusError(new Error('url: /api/v1/tus/ab507ff, response code: 403')), /权限/)
  assert.match(friendlyTusError(new Error('response code: 409, response text: ERR_OFFSET_MISMATCH')), /进度/)
  assert.match(friendlyTusError(new Error('response code: 409, response text: ERR_ONE_TIME_CLAIMED')), /占用/)
  assert.match(friendlyTusError(new Error('response code: 507, response text: QUOTA_EXCEEDED_USER')), /账户/)
  assert.throws(() => assertByteStringHeaders({ Authorization: 'abc\r\ndef' }))
})
