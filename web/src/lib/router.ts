import type { TransferMode } from '../types'

export type AppRoute =
  | { kind: 'welcome' }
  | { kind: 'studio'; mode: TransferMode }
  | { kind: 'files'; view: 'all' | 'trash'; spaceId?: string }
  | { kind: 'members' }
  | { kind: 'settings' }
  | { kind: 'login' }
  | { kind: 'setup' }
  | { kind: 'invite'; token: string }
  | { kind: 'guest'; prefix: 's' | 'r' | 'u' | 'd' | 'x'; token: string }

function routeToken(segment:string) {
  try { return decodeURIComponent(segment) } catch { return '' }
}

export function parseRoute(pathname: string, search = ''): AppRoute {
  const clean = pathname.replace(/\/+$/, '') || '/'
  const guestMatch = clean.match(/^\/([srudx])\/([^/]+)$/)
  if (guestMatch) {
    return {
      kind: 'guest',
      prefix: guestMatch[1] as 's' | 'r' | 'u' | 'd' | 'x',
      token: routeToken(guestMatch[2]),
    }
  }
  const inviteMatch = clean.match(/^\/(?:invite|join|reset)\/([^/]+)$/)
  if (inviteMatch) {
    return {
      kind: 'invite',
      token: routeToken(inviteMatch[1]),
    }
  }
  if (clean === '/welcome') return { kind: 'welcome' }
  if (clean === '/setup') return { kind: 'setup' }
  if (clean === '/login') return { kind: 'login' }
  if (clean === '/members') return { kind: 'members' }
  if (clean === '/settings') return { kind: 'settings' }
  if (clean === '/files' || clean === '/library') {
    const sp = new URLSearchParams(search)
    const spaceId = sp.get('space') || undefined
    return { kind: 'files', view: 'all', spaceId }
  }
  if (clean === '/files/trash') {
    return { kind: 'files', view: 'trash' }
  }
  const detailMatch = clean.match(/^\/files\/([^/]+)$/)
  if (detailMatch && detailMatch[1] !== 'trash') {
    return { kind: 'files', view: 'all', spaceId: routeToken(detailMatch[1]) }
  }
  const sp = new URLSearchParams(search)
  const m = sp.get('mode')
  const mode: TransferMode = m === 'receive' || m === 'relay' ? m : 'send'
  return { kind: 'studio', mode }
}

export function buildRoutePath(route: AppRoute): string {
  switch (route.kind) {
    case 'welcome':
      return '/welcome'
    case 'studio':
      return route.mode === 'send' ? '/' : `/?mode=${route.mode}`
    case 'files':
      if (route.view === 'trash') return '/files/trash'
      if (route.spaceId) return `/files/${encodeURIComponent(route.spaceId)}`
      return '/files'
    case 'members':
      return '/members'
    case 'settings':
      return '/settings'
    case 'login':
      return '/login'
    case 'setup':
      return '/setup'
    case 'invite':
      return `/invite/${encodeURIComponent(route.token)}`
    case 'guest':
      return `/${route.prefix}/${encodeURIComponent(route.token)}`
  }
}

export function isGuestRoute(route: AppRoute): route is Extract<AppRoute, { kind: 'guest' }> {
  return route.kind === 'guest'
}
