import { useLayoutEffect, useRef } from 'react'
import { ChevronRight } from './icons'
import { getLang, makeT } from '../i18n'

type Crumb = { id: string; name: string }

type Props = {
  stack: Crumb[]
  onNavigate: (index: number) => void
  onDropOn: (folderId: string | null) => void
}

export default function Breadcrumb({ stack, onNavigate, onDropOn }: Props) {
  const t = makeT(getLang())
  const pathRef = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    const path = pathRef.current
    if (path) path.scrollLeft = path.scrollWidth
  }, [stack])

  return (
    <nav ref={pathRef} className="breadcrumb">
      <button
        type="button"
        className={stack.length === 0 ? 'crumb current' : 'crumb'}
        onClick={() => onNavigate(-1)}
        onDragOver={(e) => e.preventDefault()}
        onDrop={(e) => {
          e.preventDefault()
          onDropOn(null)
        }}
      >
        {t('nav.files')}
      </button>
      {/* Keyed by position: merged-mode crumbs all carry id '' (the names
          are the path), so an id key would repeat across the stack. */}
      {stack.map((c, i) => (
        <span key={`${c.id}:${i}`} className="crumb-wrap">
          <ChevronRight />
          <button
            type="button"
            className={i === stack.length - 1 ? 'crumb current' : 'crumb'}
            onClick={() => onNavigate(i)}
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault()
              onDropOn(c.id)
            }}
          >
            {c.name}
          </button>
        </span>
      ))}
    </nav>
  )
}
