import type { LocalUploadTask } from '../types'
import { translateActive } from './i18n'

type ProgressItem = Pick<LocalUploadTask, 'state' | 'size' | 'uploadedBytes'>

/** Batch progress counts committed files too, until the last active upload finishes. */
export function computeBatchProgress(tasks: readonly ProgressItem[]): number | undefined {
  let active = false
  let done = 0
  let total = 0
  for (const task of tasks) {
    if (task.state === 'cancelled') continue
    if (task.state === 'queued' || task.state === 'uploading' || task.state === 'verifying') active = true
    // An empty file still needs a successful server response.
    const size = Math.max(1, task.size)
    total += size
    done += task.state === 'ready' ? size : Math.max(0, Math.min(task.size, task.uploadedBytes))
  }
  return active && total > 0 ? Math.min(0.99, done / total) : undefined
}

/**
 * Truthful transfer percentage calculation:
 * - Strictly returns 100 ONLY when state === 'ready' (after server commits & verifies).
 * - Never rounds 99.6% up to 100% — floors and caps at 99% while uploading or verifying.
 */
export function computeTransferPercentage(
  uploadedBytes: number,
  totalBytes: number,
  state: LocalUploadTask['state'],
): number {
  if (state === 'ready') return 100
  if (state === 'verifying') return 99
  if (!Number.isFinite(uploadedBytes) || uploadedBytes <= 0) return 0
  if (!Number.isFinite(totalBytes) || totalBytes <= 0) return 0
  const raw = Math.floor((uploadedBytes / totalBytes) * 100)
  return Math.min(99, Math.max(0, raw))
}

export function computeAriaProgress(
  uploadedBytes: number,
  totalBytes: number,
  state: LocalUploadTask['state'],
): { valueNow?: number; valueText: string } {
  if (state === 'ready') return { valueNow: 100, valueText: translateActive('task.ready') }
  if (state === 'verifying') return { valueNow: undefined, valueText: translateActive('studio.verifyingLabel') }
  const pct = computeTransferPercentage(uploadedBytes, totalBytes, state)
  if (state === 'paused' || state === 'paused_offline' || state === 'paused_background') {
    return { valueNow: pct, valueText: `${translateActive('task.paused')} ${pct}%` }
  }
  if (state === 'error') return { valueNow: pct, valueText: `${translateActive('task.error')} ${pct}%` }
  return { valueNow: pct, valueText: `${pct}%` }
}
