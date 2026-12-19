// The line icons follow fnOS 文件管理: 16px, currentColor, 1.8px strokes, so
// buttons read the same next to native fnOS controls. Folder and file glyphs
// are filled instead, the way the native file list draws them.
import type { SVGProps } from 'react'
import { fileKind, type FileTypeInfo, type FileKind } from '../files'

type IconProps = { size?: number }

function stroke(size: number): SVGProps<SVGSVGElement> {
  return {
    width: size,
    height: size,
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.8,
    strokeLinecap: 'round',
    strokeLinejoin: 'round',
    'aria-hidden': true,
  }
}

// DownloadedIcon is the 已下载 badge: a down arrow above a baseline, drawn in
// the same 1.8px stroke as the rest of the set.
export function DownloadedIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M12 4v11" />
      <path d="m7 10 5 5 5-5" />
      <path d="M5 20h14" />
    </svg>
  )
}

export function CloudIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M7 19a5 5 0 0 1-1-9.9A7 7 0 0 1 19.6 11 4.1 4.1 0 0 1 19 19Z" />
    </svg>
  )
}

export function UpIcon({ size = 18 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M12 20V4m-7 7 7-7 7 7" />
    </svg>
  )
}

export function ChevronLeft({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="m15 5-7 7 7 7" />
    </svg>
  )
}

export function ChevronRight({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="m9 5 7 7-7 7" />
    </svg>
  )
}

export function HomeIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M4 10.5 12 4l8 6.5" />
      <path d="M6 9.5V20h12V9.5" />
    </svg>
  )
}

export function RefreshIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M20 12a8 8 0 1 1-2.34-5.66" />
      <path d="M20 4v5h-5" />
    </svg>
  )
}

export function SearchIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <circle cx="11" cy="11" r="6.5" />
      <path d="m16 16 4 4" />
    </svg>
  )
}

export function UploadIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M12 16V4" />
      <path d="m7 9 5-5 5 5" />
      <path d="M4 16v3a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-3" />
    </svg>
  )
}

export function FolderPlusIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z" />
      <path d="M12 11v5" />
      <path d="M9.5 13.5h5" />
    </svg>
  )
}

export function PauseIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M8 5v14M16 5v14" strokeWidth="3" />
    </svg>
  )
}

export function PlayIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M8 5.5 19 12 8 18.5z" />
    </svg>
  )
}

// CheckIcon marks a copy that already exists (已转存); the badge around it
// supplies the disc.
export function CheckIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="m5 12.5 4.5 4.5L19 7.5" />
    </svg>
  )
}

export function StarIcon({ size = 16, filled = false }: IconProps & { filled?: boolean }) {
  return (
    <svg {...stroke(size)}>
      <path
        d="m12 4 2.4 4.9 5.4.8-3.9 3.8.9 5.4-4.8-2.5-4.8 2.5.9-5.4L4.2 9.7l5.4-.8z"
        fill={filled ? 'currentColor' : 'none'}
      />
    </svg>
  )
}

export function BookmarkIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M6 4h12v16l-6-4-6 4z" />
    </svg>
  )
}

export function DownloadIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M12 4v12" />
      <path d="m7 11 5 5 5-5" />
      <path d="M4 17v2a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-2" />
    </svg>
  )
}

export function RestoreIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M4 12a8 8 0 1 0 2.34-5.66" />
      <path d="M4 4v5h5" />
    </svg>
  )
}

export function TrashIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M4 7h16" />
      <path d="M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2" />
      <path d="M6 7l1 12a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1l1-12" />
    </svg>
  )
}

export function MoreIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <circle cx="5" cy="12" r="1.1" fill="currentColor" />
      <circle cx="12" cy="12" r="1.1" fill="currentColor" />
      <circle cx="19" cy="12" r="1.1" fill="currentColor" />
    </svg>
  )
}

export function SortIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M8 5v14" />
      <path d="m4.5 8.5 3.5-3.5 3.5 3.5" />
      <path d="M16 19V5" />
      <path d="m12.5 15.5 3.5 3.5 3.5-3.5" />
    </svg>
  )
}

export function ListIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M9 6h11" />
      <path d="M9 12h11" />
      <path d="M9 18h11" />
      <path d="M4.5 6h.01" />
      <path d="M4.5 12h.01" />
      <path d="M4.5 18h.01" />
    </svg>
  )
}

export function GridIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <rect x="4" y="4" width="6.5" height="6.5" rx="1" />
      <rect x="13.5" y="4" width="6.5" height="6.5" rx="1" />
      <rect x="4" y="13.5" width="6.5" height="6.5" rx="1" />
      <rect x="13.5" y="13.5" width="6.5" height="6.5" rx="1" />
    </svg>
  )
}

export function FolderIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M3 6.5A1.5 1.5 0 0 1 4.5 5h4l1.8 1.8h8.2A1.5 1.5 0 0 1 20 8.3v9.2A1.5 1.5 0 0 1 18.5 19h-14A1.5 1.5 0 0 1 3 17.5v-11Z" />
    </svg>
  )
}

export function TransferIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M7 4v14" />
      <path d="m4 15 3 3 3-3" />
      <path d="M17 20V6" />
      <path d="m14 9 3-3 3 3" />
    </svg>
  )
}

export function MagnetIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M5 4v8a7 7 0 0 0 14 0V4h-4v8a3 3 0 0 1-6 0V4H5Z" />
      <path d="M5 8h4M15 8h4" />
    </svg>
  )
}

export function GlobeIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <circle cx="12" cy="12" r="8" />
      <path d="M4 12h16" />
      <path d="M12 4c2.5 2.2 3.8 5 3.8 8s-1.3 5.8-3.8 8c-2.5-2.2-3.8-5-3.8-8S9.5 6.2 12 4Z" />
    </svg>
  )
}

// EyeIcon is 进入预览: jump from the search results back to an open share.
export function EyeIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12Z" />
      <circle cx="12" cy="12" r="2.8" />
    </svg>
  )
}

// ShareIcon marks a search result as a PikPak share page the app can open.
export function ShareIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <circle cx="6" cy="12" r="2.6" />
      <circle cx="17.5" cy="6" r="2.6" />
      <circle cx="17.5" cy="18" r="2.6" />
      <path d="m8.4 10.8 6.8-3.5M8.4 13.2l6.8 3.5" />
    </svg>
  )
}

export function GearIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <circle cx="12" cy="12" r="3.3" />
      <path d="m10 2-1 2.6-2.7 1L4 5 2 9l2 2v2l-2 2 2 4 2.3-.6 2.7 1L10 22h4l1-2.6 2.7-1L20 19l2-4-2-2v-2l2-2-2-4-2.3.6-2.7-1L14 2z" />
    </svg>
  )
}

export function WrenchIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M14.2 6.4a3.9 3.9 0 0 0 5.1 5.1l-8.4 8.4a2.2 2.2 0 0 1-3.1 0l-2-2a2.2 2.2 0 0 1 0-3.1l8.4-8.4Z" />
    </svg>
  )
}

// BellIcon opens the message center; the unread badge is drawn by the button.
export function BellIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9" />
      <path d="M10.3 21a1.94 1.94 0 0 0 3.4 0" />
    </svg>
  )
}

export function CloseIcon({ size = 16 }: IconProps) {
  return (
    <svg {...stroke(size)}>
      <path d="m6 6 12 12" />
      <path d="M18 6 6 18" />
    </svg>
  )
}

function FolderGlyph({ size = 22 }: IconProps) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <path fill="#ffb938" d="M1 6a2 2 0 0 1 2-2h6l2 2h10a2 2 0 0 1 2 2v10H1Z" />
      <rect x="2" y="7" width="20" height="10" rx="1" fill="#fff9e8" />
      <rect x="1" y="9" width="22" height="12" rx="1.8" fill="#ffc446" />
      <path fill="#ffda78" d="M1 10.8Q1 9 2.8 9h18.4Q23 9 23 10.8V13H1Z" />
    </svg>
  )
}

const tints: Record<Exclude<FileKind, 'folder'>, string> = {
  video: '#865fee',
  audio: '#8e6bd9',
  image: '#10a47a',
  archive: '#c98a2e',
  doc: '#4f9cf0',
  other: '#9aa0a6',
}

// FileGlyph is a paper sheet tinted by kind, with a mark that tells video,
// audio, image and archive apart at a glance.
function FileGlyph({ kind, size = 22 }: { kind: FileKind; size?: number }) {
  if (kind === 'folder') return <FolderGlyph size={size} />
  const tint = tints[kind]
  if (kind === 'video' || kind === 'image') {
    return (
      <svg {...stroke(size)} stroke="white" strokeWidth={1.4}>
        <rect x="2" y="1" width="20" height="22" rx="5" stroke="none" fill={tint} />
        {kind === 'video' ? (
          <path d="M6 6h12v12H6z M9 6v12m6-12v12M6 10h3m6 0h3M6 14h3m6 0h3" />
        ) : (
          <>
            <rect x="6" y="6" width="12" height="12" rx="2" />
            <circle cx="10" cy="10" r="1" />
            <path d="m7 17 4-4 2 2 3-3 2 2" />
          </>
        )}
      </svg>
    )
  }
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <path
        d="M5.5 3.2h7.6L18.5 8.5v12.3H5.5V3.2Z"
        fill={tint}
        fillOpacity="0.14"
        stroke={tint}
        strokeWidth="1.3"
        strokeLinejoin="round"
      />
      <path d="M13.1 3.2v5.3h5.4" stroke={tint} strokeWidth="1.3" fill="none" strokeLinejoin="round" />
      {kind === 'audio' && (
        <path
          d="M10 17v-4.6l3.6-.8v4.4"
          stroke={tint}
          strokeWidth="1.3"
          fill="none"
          strokeLinecap="round"
        />
      )}
      {kind === 'archive' && (
        <path d="M10 11h4M10 13.4h4M10 15.8h4" stroke={tint} strokeWidth="1.2" strokeLinecap="round" />
      )}
      {kind === 'doc' && (
        <path d="M8.6 12.4h6.8M8.6 15h6.8M8.6 17.4h4.2" stroke={tint} strokeWidth="1.2" strokeLinecap="round" />
      )}
      {kind === 'other' && (
        <path d="M8.6 15h6.8" stroke={tint} strokeWidth="1.2" strokeLinecap="round" />
      )}
    </svg>
  )
}

export function FileIcon({ file, size = 22 }: { file: FileTypeInfo; size?: number }) {
  return <FileGlyph kind={fileKind(file)} size={size} />
}
