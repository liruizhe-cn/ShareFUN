export interface MobileEnv {
  isIOS: boolean
  isAndroid: boolean
  isMobile: boolean
  isWeChat: boolean
  isRestrictedInApp: boolean
  isCoarseOnly: boolean
  supportsDirectoryInput: boolean
}

export function detectMobileEnv(): MobileEnv {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent || '' : ''
  const isIOS =
    /iPhone|iPad|iPod/i.test(ua) ||
    (typeof navigator !== 'undefined' && navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  const isAndroid = /Android/i.test(ua)
  const isWeChat = /MicroMessenger/i.test(ua)
  const isRestrictedInApp = isWeChat || /QQ\/|AlipayClient|Weibo|DingTalk/i.test(ua)
  const isCoarseOnly =
    typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(hover: none) and (pointer: coarse)').matches
      : isIOS || isAndroid
  const supportsDirectoryInput = !isIOS && !isWeChat && !isAndroid
  return {
    isIOS,
    isAndroid,
    isMobile: isIOS || isAndroid,
    isWeChat,
    isRestrictedInApp,
    isCoarseOnly,
    supportsDirectoryInput,
  }
}

/**
 * Tracks soft keyboard height via visualViewport WITHOUT shrinking #root height,
 * and restores scroll offset cleanly when iOS Safari dismisses the keyboard.
 */
export function initMobileViewportSync(): () => void {
  const vv = typeof window !== 'undefined' ? window.visualViewport : null
  if (!vv) return () => {}
  let rafId = 0
  let wasOpen = false
  let savedScrollY = 0

  const update = () => {
    cancelAnimationFrame(rafId)
    rafId = requestAnimationFrame(() => {
      const kbHeight = Math.max(0, window.innerHeight - vv.height - vv.offsetTop)
      const isKbOpen = kbHeight > 120
      const root = document.documentElement
      root.style.setProperty('--kb-height', `${Math.round(kbHeight)}px`)
      root.dataset.kbOpen = String(isKbOpen)
      if (isKbOpen && !wasOpen) {
        savedScrollY = window.scrollY
      } else if (!isKbOpen && wasOpen) {
        const activeTag = document.activeElement?.tagName
        if (activeTag !== 'INPUT' && activeTag !== 'TEXTAREA') {
          window.scrollTo({ top: savedScrollY, behavior: 'auto' })
        }
      }
      wasOpen = isKbOpen
    })
  }

  vv.addEventListener('resize', update)
  vv.addEventListener('scroll', update)
  update()
  return () => {
    cancelAnimationFrame(rafId)
    vv.removeEventListener('resize', update)
    vv.removeEventListener('scroll', update)
  }
}

export class WakeLockController {
  private sentinel: WakeLockSentinel | null = null
  public active = false
  public supported = typeof navigator !== 'undefined' && 'wakeLock' in navigator && window.isSecureContext

  async request(): Promise<boolean> {
    if (!this.supported) return false
    try {
      this.sentinel = await navigator.wakeLock.request('screen')
      this.active = true
      this.sentinel.addEventListener('release', () => {
        this.active = false
      })
      return true
    } catch {
      this.active = false
      return false
    }
  }

  async release(): Promise<void> {
    if (this.sentinel && !this.sentinel.released) {
      await this.sentinel.release().catch(() => {})
    }
    this.sentinel = null
    this.active = false
  }
}

export interface DroppedFileItem {
  file: File
  relPath: string
}

export interface DropExtractionResult {
  files: DroppedFileItem[]
  skipped: number
  skippedNames: string[]
}

/**
 * Recursively traverses dropped folders (looping readEntries until empty to bypass Chromium/Safari 100-entry cap)
 * and explicitly reports any unreadable/skipped entries instead of silently dropping them.
 */
export async function extractFilesFromDataTransfer(dt: DataTransfer): Promise<DropExtractionResult> {
  const items = dt.items ? Array.from(dt.items) : []
  const hasEntries = items.some(
    (it) => typeof (it as unknown as { webkitGetAsEntry?: () => unknown }).webkitGetAsEntry === 'function',
  )

  if (!hasEntries) {
    return {
      files: Array.from(dt.files || []).map((f) => ({
        file: f,
        relPath: (f as File & { webkitRelativePath?: string }).webkitRelativePath || '',
      })),
      skipped: 0,
      skippedNames: [],
    }
  }

  const out: DroppedFileItem[] = []
  let skipped = 0
  const skippedNames: string[] = []

  const walk = async (entry: FileSystemEntry, parentPath: string): Promise<void> => {
    if (entry.isFile) {
      const fileEntry = entry as FileSystemFileEntry
      await new Promise<void>((resolve) => {
        fileEntry.file(
          (file) => {
            const rel = parentPath ? `${parentPath}/${file.name}` : file.name
            out.push({ file, relPath: parentPath ? rel : '' })
            resolve()
          },
          () => {
            skipped++
            if (skippedNames.length < 5) skippedNames.push(entry.name)
            resolve()
          },
        )
      })
    } else if (entry.isDirectory) {
      const dirEntry = entry as FileSystemDirectoryEntry
      const reader = dirEntry.createReader()
      const nextParent = parentPath ? `${parentPath}/${dirEntry.name}` : dirEntry.name
      while (true) {
        const res = await new Promise<{ entries: FileSystemEntry[]; failed: boolean }>((resolve) => {
          reader.readEntries(
            (entries) => resolve({ entries, failed: false }),
            () => resolve({ entries: [], failed: true }),
          )
        })
        if (res.failed) {
          skipped++
          if (skippedNames.length < 5) skippedNames.push(dirEntry.name)
          break
        }
        if (res.entries.length === 0) break
        for (const child of res.entries) {
          await walk(child, nextParent)
        }
      }
    }
  }

  // Read every item synchronously inside the drop event. Some providers
  // expose webkitGetAsEntry but return null for an otherwise valid file.
  const entries: FileSystemEntry[] = []
  for (const item of items) {
    if (item.kind !== 'file') continue
    const entry = item.webkitGetAsEntry?.()
    if (entry) {
      entries.push(entry)
      continue
    }
    const file = item.getAsFile()
    if (file) out.push({ file, relPath: file.webkitRelativePath || '' })
    else skipped++
  }
  for (const entry of entries) await walk(entry, '')
  return { files: out, skipped, skippedNames }
}

export function detectWeChatBrowser(): boolean {
  return detectMobileEnv().isWeChat
}

export function extractFilesFromInput(fileList: FileList | null): DroppedFileItem[] {
  if (!fileList) return []
  return Array.from(fileList).map((f) => {
    const wrp = (f as File & { webkitRelativePath?: string }).webkitRelativePath || ''
    return { file: f, relPath: wrp }
  })
}
