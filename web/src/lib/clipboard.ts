import type { SpaceDTO, SpaceLinkDTO } from '../types'

/** Use the API directly in the click handler. Safari can lose user activation across awaits. */
export async function copyToClipboard(
  text: string,
  trigger?: HTMLElement,
  stillCurrent: () => boolean = () => true,
): Promise<boolean> {
  if (!text?.trim()) return false
  try {
    if (window.isSecureContext && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Clipboard access can be denied even in a secure context.
  }
  // A denied A write may finish after a successful B click. In that case
  // running the legacy path here would overwrite B despite the UI showing B.
  if (!stillCurrent() || (trigger && !trigger.isConnected)) return false

  // showModal() makes all siblings inert. On Safari clicking a button may not
  // focus it, so prefer the trigger's dialog over document.activeElement.
  const previous = document.activeElement
  const host = (trigger ?? previous)?.closest('dialog[open]') ?? document.body
  const field = document.createElement('textarea')
  field.value = text
  field.readOnly = true
  field.tabIndex = -1
  field.style.cssText =
    'position:fixed;top:0;left:0;width:1px;height:1px;min-height:0;padding:0;opacity:0;pointer-events:none;font-size:16px;user-select:text;-webkit-user-select:text'
  let wroteText = false
  field.addEventListener(
    'copy',
    (event) => {
      if (!event.clipboardData) return
      // A true execCommand result alone can mean an empty selection was copied.
      event.clipboardData.setData('text/plain', text)
      event.preventDefault()
      wroteText = true
    },
    { once: true },
  )
  try {
    host.appendChild(field)
    field.focus({ preventScroll: true })
    if (document.activeElement !== field) return false
    field.select()
    field.setSelectionRange(0, text.length)
    return document.execCommand('copy') && wroteText
  } catch {
    return false
  } finally {
    field.remove()
    if (previous instanceof HTMLElement && previous.isConnected) previous.focus({ preventScroll: true })
  }
}

export function canShareLink(space: SpaceDTO, link: SpaceLinkDTO): boolean {
  if (space.status !== 'active' || space.trashed_at || link.revoked || link.paused || !link.url?.trim())
    return false
  if (space.expires_at && space.expires_at * 1000 <= Date.now()) return false
  if (link.role === 'upload' && (space.intake_state !== 'open' || space.one_time_consumed)) return false
  if (link.role === 'download' && (space.ready_count ?? 0) > 0 && space.downloadable_count === 0) return false
  if (space.mode === 'receive') return link.role === 'upload'
  if (space.mode === 'send') return link.role === 'download'
  return space.bidirectional ? link.role === 'both' : link.role === 'upload' || link.role === 'download'
}

/** Never infer which side of a split relay the owner meant, even if just one link is active. */
export function getQuickLink(space: SpaceDTO): SpaceLinkDTO | undefined {
  if (space.mode === 'relay' && !space.bidirectional) return
  if (space.mode === 'send' && space.ready_count === 0) return
  const links = space.links?.filter((link) => canShareLink(space, link))
  return links?.length === 1 ? links[0] : undefined
}
