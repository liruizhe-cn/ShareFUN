import test from 'node:test'
import assert from 'node:assert/strict'
import { shareMessage } from '../shareMessage'
import type { SpaceDTO, SpaceLinkDTO } from '../../types'
const a = { url: 'https://local.example/u/upload', role: 'upload' } as SpaceLinkDTO
const b = { url: 'https://local.example/d/download', role: 'download' } as SpaceLinkDTO
const relay = {
  title: '海岸线',
  mode: 'relay',
  status: 'active',
  intake_state: 'open',
  links: [a, b],
  has_passcode: true,
  file_count: 1,
  ready_count: 0,
  uploading_count: 1,
} as SpaceDTO
test('relay message preserves side, readiness and explicit passcode consent', () => {
  const msg = shareMessage(relay, a)
  assert.ok(msg.includes(a.url) && !msg.includes(b.url) && msg.includes('另行'))
  const download = shareMessage(relay, b, 'sample')
  assert.ok(
    download.includes(b.url) &&
      !download.includes(a.url) &&
      download.includes('sample') &&
      download.includes('就绪后'),
  )
  assert.equal(shareMessage(relay, { ...a, revoked: true }), '')
})
