import { useId } from 'react'
import type { SpaceDTO } from '../types'

export type FileThumbKind = 'image' | 'folder' | 'video' | 'doc'

export function inferThumbKindFromName(name: string, mime = ''): FileThumbKind {
  const m = mime.toLowerCase()
  const lower = name.toLowerCase()
  if (m.startsWith('image/') || /\.(jpg|jpeg|png|webp|heic|raw|dng|cr3|arw|gif|svg|avif)$/.test(lower)) {
    return 'image'
  }
  if (m.startsWith('video/') || /\.(mp4|mov|mkv|avi|webm|m4v|prores|r3d|braw)$/.test(lower)) {
    return 'video'
  }
  if (/\.(pdf|doc|docx|xls|xlsx|ppt|pptx|txt|md|csv|pages|numbers|key)$/.test(lower)) {
    return 'doc'
  }
  return 'folder'
}

export function inferThumbKindForSpace(space: SpaceDTO): FileThumbKind {
  if (space.files && space.files.length > 0) {
    if (space.files.length > 1) {
      const allImg = space.files.every((f) => inferThumbKindFromName(f.name, f.mime_type) === 'image')
      if (allImg) return 'image'
      return 'folder'
    }
    return inferThumbKindFromName(space.files[0].name, space.files[0].mime_type)
  }
  const title = (space.title || '').toLowerCase()
  if (title.includes('照片') || title.includes('原片') || /\.(jpg|jpeg|png|webp|heic|raw)$/.test(title)) {
    return 'image'
  }
  if (title.includes('视频') || title.includes('终剪') || /\.(mp4|mov|mkv|avi|webm)$/.test(title)) {
    return 'video'
  }
  if (/\.(pdf|docx?|xlsx?|pptx?|txt|md)$/.test(title)) {
    return 'doc'
  }
  return 'folder'
}

export function FileThumb({ kind }: { kind: FileThumbKind }) {
  const id = 'tone' + useId().replace(/[^a-z0-9]/gi, '')
  const shades = {
    image: ['#5B9DF8', '#183481'],
    folder: ['#8ad3ff', '#2766e6'],
    doc: ['#f9987c', '#d04c34'],
    video: ['#8168d5', '#241f55'],
  }[kind]
  const tint = 'url(#' + id + ')'
  return (
    <span className="file" aria-hidden="true">
      <svg viewBox="0 0 42 42" aria-hidden="true">
        <defs>
          <linearGradient id={id} x1="15%" y1="0%" x2="40%" y2="100%">
            <stop stopColor={shades[0]} />
            <stop offset="1" stopColor={shades[1]} />
          </linearGradient>
        </defs>
        {kind === 'image' && (
          <>
            <rect x="2" y="5" width="38" height="32" rx="6" fill={tint} />
            <path d="M3 21 15 12l12 11 6-4 6 5v7q0 5-5 5H8q-5 0-5-5" fill="#a2c9ff" />
            <circle cx="29" cy="13" r="4" fill="#fff4cf" />
            <path d="M3 28 12 22l7 5 10-3 10 6q1 6-5 6H8q-5 0-5-5" fill="#163c97" />
          </>
        )}
        {kind === 'folder' && (
          <>
            <path fill="#4179cc" d="M1 12q0-6 5-6h9l5 5h16q5 0 5 5v16q0 5-5 5H6q-5 0-5-5Z" />
            <rect x="4" y="14" width="34" height="17" rx="3" fill="#dcedff" />
            <rect x="1" y="17" width="40" height="20" rx="4" fill={tint} />
          </>
        )}
        {kind === 'video' && (
          <>
            <rect x="2" y="5" width="38" height="32" rx="6" fill={tint} />
            <path d="M2 26 18 5h15L10 37H7q-5 0-5-5" fill="#6557a4" />
            <path d="M15 37 36 6q4 1 4 6v8L28 37" fill="#9783cc" />
            <path d="M17 14 29 21 17 28Z" fill="white" />
          </>
        )}
        {kind === 'doc' && (
          <>
            <path d="M7 7q0-5 5-5h14l9 9v24q0 5-5 5H12q-5 0-5-5Z" fill={tint} />
            <path fill="#ffb7a6" d="M26 2v9h9" />
            <path stroke="#fff" strokeWidth="2" d="M13 20h16m-16 5h16m-16 5h9" />
          </>
        )}
      </svg>
    </span>
  )
}
