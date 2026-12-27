// This tab's latest completed group only. Never persist file names or capabilities.
const batches = new Map<string, { bytes: number; count: number; seconds: number }>()
export function rememberBatch(id: string, bytes: number, count: number, seconds: number) {
  if (!count || seconds <= 0) return
  batches.delete(id)
  batches.set(id, { bytes, count, seconds })
  if (batches.size > 60) batches.delete(batches.keys().next().value!)
}
export const lastBatch = (id: string) => batches.get(id)
export const clearBatches = () => batches.clear()
