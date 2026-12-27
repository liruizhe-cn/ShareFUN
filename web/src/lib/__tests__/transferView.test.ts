import assert from 'node:assert/strict'
import test from 'node:test'
import type { SpaceDTO, SpaceLinkDTO } from '../../types'
import { statusOf, fileCounts } from '../transferView.ts'

const down = { role: 'download', paused: false, revoked: false } as SpaceLinkDTO
const up = { ...down, role: 'upload' } as SpaceLinkDTO
const send = {
  status: 'active',
  mode: 'send',
  links: [down],
  file_count: 1,
  ready_count: 0,
  uploading_count: 1,
  intake_state: 'open',
} as SpaceDTO
const relay = { ...send, mode: 'relay', file_count: 0, uploading_count: 0, links: [up, down] } as SpaceDTO

test('reservations and verifying files are never advertised as ready', () => {
  assert.equal(statusOf(send).text, '上传中')
  assert.equal(statusOf({ ...send, uploading_count: 0, verifying_count: 1 }).text, '校验中')
  assert.equal(statusOf({ ...send, file_count: 2, ready_count: 1 }).text, '部分就绪')
  assert.equal(statusOf({ ...send, uploading_count: 0, ready_count: 1 }).text, '可下载')
  assert.equal(
    statusOf({ ...send, uploading_count: 0, ready_count: 1, downloadable_count: 0 }).text,
    '下载达限',
  )
  assert.equal(fileCounts({ ...send, uploading_count: 0, ready_count: undefined }).ready, 0)
})
test('relay reports the exact closed or paused side, including an empty inbox', () => {
  assert.equal(statusOf(relay).text, '待上传')
  assert.equal(statusOf({ ...relay, links: [down] }).text, '上传已关闭')
  assert.equal(statusOf({ ...relay, links: [{ ...up, revoked: true }, down] }).text, '上传已关闭')
  assert.equal(statusOf({ ...relay, links: [up], ready_count: 1, file_count: 1 }).text, '下载已关闭')
  assert.equal(statusOf({ ...relay, links: [{ ...up, paused: true }, down] }).text, '上传已暂停')
  assert.equal(statusOf({ ...relay, links: [up, { ...down, paused: true }] }).text, '下载已暂停')
  assert.equal(statusOf({ ...relay, links: [up], expires_at: 1 }, 2000).text, '已过期')
})
