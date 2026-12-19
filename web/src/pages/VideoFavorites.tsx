import { Fragment, useCallback, useEffect, useMemo, useState } from 'react'
import StatusBar from '../components/StatusBar'
import { ApiError, apiDelete, apiGet, apiPatch, apiPost, basePath } from '../api'
import { dateText } from '../dates'
import { downloadErrorMessage, markActionLabel, markDownloads, queueDownloads, type DownloadItem } from '../downloads'
import Player from '../components/Player'
import FileGrid from '../components/FileGrid'
import { useFileHoverCard } from '../components/FileHoverCard'
import { CheckIcon, DownloadedIcon, FileIcon, GridIcon, ListIcon, RefreshIcon, StarIcon, TrashIcon } from '../components/icons'
import { formatSize, openAction, thumbPath, type FileItem } from '../files'
import { iinaURL } from '../iina'
import { useFileSelection } from '../useFileSelection'
import {
  dragFavorites,
  groupCards,
  groupLabelOf,
  groupLabelText,
  groupNameFromInput,
  groupVideoFavorites,
  isReservedGroupName,
  selectedFileIDs,
  type GroupCard,
  ungroupedKey,
  type VideoFavorite,
  type VideoFavoriteGroup,
} from '../videoFavorites'
import { waitForVideoJob } from '../videoPrepare'
import { notify, notifyError } from '../toast'
import { confirmAction, promptAction } from '../dialog'
import { getLang, makeT } from '../i18n'

type PlayTarget = { file_id: string; name: string; stream_url: string }

// 视频收藏夹 keeps the videos saved from shares, grouped by the person who
// shared them. 预览 plays the share's own stream; 完整播放 restores a copy into
// Pack From Shared first, so it survives the share going away.
// toFileItem lets the saved video reuse the file manager's row and tile.
function toFileItem(f: VideoFavorite): FileItem {
  return {
    id: f.file_id,
    parent_id: '',
    name: f.display_name || f.name,
    kind: 'drive#file',
    size: f.size,
    category: 'VIDEO',
    restored: f.restored,
    downloaded: f.downloaded,
  }
}

// openIINA navigates the whole window to the external player from module
// scope — an assignment the render-purity rule should not inspect.
function openIINA(directURL: string) {
  window.location.href = iinaURL(directURL)
}

export default function VideoFavorites() {
  const lang = getLang()
  const t = makeT(lang)
  const [items, setItems] = useState<VideoFavorite[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState('')
  const [playing, setPlaying] = useState<PlayTarget | null>(null)
  // 我的文件 opens in the large-icon view; 视频收藏夹 does the same.
  const [view, setView] = useState<'list' | 'grid'>('grid')
  // What a drag carries (the whole selection or one video) and which dock
  // card it is hovering.
  const [dragging, setDragging] = useState<VideoFavorite[] | null>(null)
  const [overCard, setOverCard] = useState('')
  // The list view is a bespoke table, so it wires the shared hover card by
  // hand; the grid gets it from FileGrid itself.
  const hover = useFileHoverCard()

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const body = await apiGet<{ items: VideoFavorite[] }>('video-favorites')
      setItems(body.items ?? [])
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
      setItems([])
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const groups = useMemo(() => groupVideoFavorites(items ?? []), [items])
  const order = useMemo(() => (items ?? []).map((f) => String(f.id)), [items])
  const { selected, select, clear } = useFileSelection(order)
  const picked = (items ?? []).filter((f) => selected.has(String(f.id)))
  const cards = useMemo(() => groupCards(items ?? []), [items])
  const one = picked.length === 1 ? picked[0] : null
  // The grid keys its tiles by file id; the page selects favourites by row id.
  const gridSelected = selectedFileIDs(picked)

  function patchLocal(id: number, displayName: string) {
    setItems((prev) => (prev ?? []).map((f) => (f.id === id ? { ...f, display_name: displayName } : f)))
  }

  function playInline(target: PlayTarget) {
    setPlaying(target)
  }

  // handToIINA opens the external player with the original link the server
  // supplied for 播放器 = IINA; nothing goes through this app.
  function handToIINA(directURL: string, message: string) {
    openIINA(directURL)
    notify(message, 'info')
  }

  async function preview(f: VideoFavorite) {
    setBusy('preview')
    try {
      const got = await apiPost<{ stream_url: string; direct_url?: string }>('videos/preview', {
        video_favorite_id: f.id,
      })
      if (got.direct_url) {
        handToIINA(got.direct_url, t('vfav.iina_hint'))
        return
      }
      playInline({ file_id: f.file_id, name: f.display_name || f.name, stream_url: got.stream_url })
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  async function fullPlay(f: VideoFavorite) {
    setBusy('prepare')
    notify(f.restored ? t('vfav.opening_restored') : t('vfav.restoring'), 'info')
    try {
      const started = await apiPost<{ job_id: string }>('videos/prepare', { video_favorite_id: f.id })
      const job = await waitForVideoJob(started.job_id, {
        get: (id) => apiGet(`videos/jobs/${encodeURIComponent(id)}`),
      })
      if (!job.stream_url) throw new Error(t('vfav.prepare_no_stream'))
      if (job.direct_url) {
        handToIINA(job.direct_url, t('vfav.iina_hint'))
        void load()
        return
      }
      playInline({
        file_id: job.file_id || f.file_id,
        name: job.name || f.display_name || f.name,
        stream_url: job.stream_url,
      })
      // The prepare recorded the restored copy, so the tile now earns its check badge.
      void load()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // 下载 restores the video into Pack From Shared first (reusing an existing
  // copy), then queues that copy for download.
  async function download(list: VideoFavorite[]) {
    if (list.length === 0) return
    setBusy('download')
    notify(t('vfav.restoring_for_download').replace('{n}', String(list.length)), 'info')
    try {
      // Each prepare job reports the account its restored copy lives on;
      // queue the download for exactly that account, so the job never
      // reaches for a default account the copy is not on.
      const copies: DownloadItem[] = []
      for (const f of list) {
        const started = await apiPost<{ job_id: string }>('videos/prepare', { video_favorite_id: f.id })
        const job = await waitForVideoJob(started.job_id, {
          get: (id) => apiGet(`videos/jobs/${encodeURIComponent(id)}`),
        })
        if (job.file_id)
          copies.push({
            file_id: job.file_id,
            account_id: job.account_id ?? '',
            share_id: f.share_id,
            share_file_id: f.file_id,
            share_name: f.name,
            share_owner: f.owner,
          })
      }
      notify(await queueDownloads(copies, lang), 'info')
      clear()
      void load()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError(downloadErrorMessage(err, lang))
    } finally {
      setBusy('')
    }
  }

  // 人工标记已下载 / 未下载 corrects the history for the selected videos. It is
  // not a blacklist: a later successful download records the state again.
  async function markPicked(list: VideoFavorite[]) {
    if (list.length === 0) return
    const downloaded = !list.every((f) => f.downloaded)
    setBusy('mark')
    try {
      notify(
        await markDownloads(
          list.map((f) => ({ share_id: f.share_id, file_id: f.file_id, name: f.name, owner: f.owner })),
          downloaded,
          lang,
        ),
        'info',
      )
      const ids = new Set(list.map((f) => f.id))
      setItems((prev) => (prev ?? []).map((f) => (ids.has(f.id) ? { ...f, downloaded } : f)))
      clear()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // Groups are local: renaming one labels every video in it, and dragging a
  // video between groups writes its label. PikPak knows nothing about either.
  async function renameGroup(group: VideoFavoriteGroup) {
    // The ungrouped card starts empty so confirming it does not fold the
    // whole group back into "derive from the share".
    const next = await promptAction(
      t('vfav.group_rename_prompt'),
      group.label === ungroupedKey ? '' : group.label,
    )
    if (next === null) return
    if (isReservedGroupName(next)) {
      notifyError(t('vfav.reserved_group_name'))
      return
    }
    const label = groupNameFromInput(next)
    if (label === group.label) return
    setBusy('group')
    try {
      await apiPatch('video-favorites/groups', { from_key: group.key, label })
      await load()
      notify(t('vfav.group_renamed').replace('{label}', groupLabelText(label, t)), 'info')
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // 重命名分组 merges every picked video into one group: cross-group picks
  // collapse, and a blank answer files them under 未分组.
  async function renamePickedGroup() {
    if (picked.length === 0) return
    const raw = await promptAction(t('vfav.rename_group_prompt'), '')
    if (raw === null) return
    if (isReservedGroupName(raw)) {
      notifyError(t('vfav.reserved_group_name'))
      return
    }
    const target = groupNameFromInput(raw)
    setBusy('group')
    try {
      for (const f of picked) await apiPatch(`video-favorites/${f.id}`, { group_label: target })
      const ids = new Set(picked.map((f) => f.id))
      setItems((prev) => (prev ?? []).map((f) => (ids.has(f.id) ? { ...f, group_label: target } : f)))
      notify(t('vfav.group_renamed').replace('{label}', groupLabelText(target, t)), 'info')
      clear()
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  // moveToGroup files the dragged videos under one group label. Videos
  // already there are skipped, so dropping on the current group sends
  // nothing. A blank drag (a drag that never set state) is a no-op.
  async function moveToGroup(list: VideoFavorite[], target: string) {
    const changed = list.filter((f) => groupLabelOf(f) !== target)
    setDragging(null)
    setOverCard('')
    if (changed.length === 0) return
    setBusy('group')
    try {
      for (const f of changed) await apiPatch(`video-favorites/${f.id}`, { group_label: target })
      const ids = new Set(changed.map((f) => f.id))
      setItems((prev) => (prev ?? []).map((f) => (ids.has(f.id) ? { ...f, group_label: target } : f)))
      notify(
        t('vfav.moved_count')
          .replace('{n}', String(changed.length))
          .replace('{target}', groupLabelText(target, t)),
        'info',
      )
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  function startDrag(f: VideoFavorite) {
    setDragging(dragFavorites(f, picked))
  }

  function endDrag() {
    setDragging(null)
    setOverCard('')
  }

  function dropOnGroup(target: VideoFavoriteGroup) {
    void moveToGroup(dragging ?? [], target.label)
  }

  function dropOnCard(card: GroupCard) {
    void moveToGroup(dragging ?? [], card.label)
  }

  // Renaming is local only: it changes how this list shows the video, never
  // the file in the share. An empty prompt restores the original name.
  async function rename(f: VideoFavorite) {
    const next = await promptAction(t('favorites.rename_prompt'), f.display_name || f.name)
    if (next === null) return
    setBusy('rename')
    try {
      await apiPatch(`video-favorites/${f.id}`, { name: next.trim() })
      patchLocal(f.id, next.trim())
      notify(next.trim() ? t('favorites.renamed') : t('favorites.name_restored'), 'info')
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  async function remove(list: VideoFavorite[]) {
    if (list.length === 0) return
    const label =
      list.length === 1
        ? t('favorites.one_label').replace('{name}', list[0].display_name || list[0].name)
        : t('vfav.count_label').replace('{n}', String(list.length))
    if (!(await confirmAction(t('vfav.confirm_remove').replace('{label}', label)))) return
    setBusy('remove')
    try {
      for (const f of list) await apiDelete(`video-favorites/${f.id}`)
      setItems((prev) => (prev ?? []).filter((f) => !list.some((gone) => gone.id === f.id)))
      clear()
      notify(t('favorites.removed').replace('{label}', label), 'info')
    } catch (err) {
      if (!(err instanceof ApiError)) notifyError((err as Error).message)
    } finally {
      setBusy('')
    }
  }

  return (
    <section className="file-page">
      <h1 className="page-header">{t('nav.videoFavorites')}</h1>
      <div className="actions fm-actions">
        <button type="button" disabled={!one || busy !== ''} onClick={() => one && void preview(one)}>
          <StarIcon /> {t('vfav.preview')}
        </button>
        <button
          type="button"
          disabled={!one || busy !== ''}
          onClick={() => one && void fullPlay(one)}
          title={t('vfav.fullplay_title')}
        >
          {busy === 'prepare' ? t('vfav.preparing') : t('vfav.fullplay')}
        </button>
        <button
          type="button"
          disabled={picked.length === 0 || busy !== ''}
          onClick={() => void download(picked)}
          title={t('vfav.download_title')}
        >
          {busy === 'download' ? t('vfav.preparing_download') : t('common.download')}
        </button>
        <button
          type="button"
          disabled={picked.length === 0 || busy !== ''}
          onClick={() => void markPicked(picked)}
          title={t('share.badge_downloaded')}
        >
          <DownloadedIcon /> {markActionLabel(picked, lang) ?? t('download.mark_downloaded')}
        </button>
        <button type="button" disabled={!one || busy !== ''} onClick={() => one && void rename(one)}>
          {t('account.rename')}
        </button>
        <button
          type="button"
          disabled={picked.length === 0 || busy !== ''}
          onClick={() => void renamePickedGroup()}
          title={t('vfav.rename_group_title')}
        >
          {t('vfav.rename_group')}
        </button>
        <button type="button" className="danger" disabled={picked.length === 0 || busy !== ''} onClick={() => void remove(picked)}>
          <TrashIcon size={14} /> {t('vfav.remove_favorite')}
        </button>
        <button type="button" disabled={loading} onClick={() => void load()}>
          <RefreshIcon /> {t('common.refresh')}
        </button>

        <span className="fm-spacer" />

        <div className="segmented" role="group" aria-label={t('vfav.view_label')}>
          <button
            type="button"
            className={view === 'list' ? 'active' : ''}
            onClick={() => setView('list')}
            title={t('vfav.view_list')}
            aria-label={t('vfav.view_list')}
          >
            <ListIcon />
          </button>
          <button
            type="button"
            className={view === 'grid' ? 'active' : ''}
            onClick={() => setView('grid')}
            title={t('vfav.view_grid')}
            aria-label={t('vfav.view_grid')}
          >
            <GridIcon />
          </button>
        </div>
      </div>

      <div className="file-body">
        {items === null || (loading && items.length === 0) ? (
        <p className="muted">{t('common.loading')}</p>
      ) : items.length === 0 ? (
        <div className="empty-state">
          <StarIcon size={28} />
          <p>{t('vfav.empty')}</p>
          <p className="muted small">{t('vfav.empty_hint')}</p>
        </div>
      ) : view === 'grid' ? (
        groups.map((group) => (
          <section
            className="vgroup"
            key={group.key}
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault()
              void dropOnGroup(group)
            }}
          >
            <h3 className="vgroup-head">
              {groupLabelText(group.label, t)}
              <span className="muted small">{t('vfav.group_count').replace('{n}', String(group.items.length))}</span>
              <button
                type="button"
                className="link vgroup-rename"
                disabled={busy !== ''}
                title={t('vfav.group_rename_title')}
                onClick={() => void renameGroup(group)}
              >
                {t('account.rename')}
              </button>
            </h3>
            <FileGrid
              items={group.items.map(toFileItem)}
              selected={gridSelected}
              thumbSrc={(f) => {
                const fav = group.items.find((g) => g.file_id === f.id)
                return fav ? `${basePath}/api/${thumbPath(fav.file_id, fav.share_id)}` : ''
              }}
              onSelect={(index, e) => select(order.indexOf(String(group.items[index].id)), e)}
              onOpen={(f) => {
                // A double click is 完整播放: the copy in Pack From Shared,
                // restored only if it is not there yet. The shared rule still
                // decides — every row here is a video.
                const fav = group.items.find((g) => g.file_id === f.id)
                if (fav && openAction(toFileItem(fav)) === 'video') void fullPlay(fav)
              }}
              onMenu={() => undefined}
              onDragStart={(f) => {
                const fav = group.items.find((g) => g.file_id === f.id)
                if (fav) startDrag(fav)
              }}
              onDragEnd={endDrag}
              onDropOn={() => undefined}
              hoverInfo={(f) => {
                const fav = group.items.find((g) => g.file_id === f.id)
                return { share: fav?.share_title }
              }}
              badge={(f) =>
                f.downloaded
                  ? {
                      icon: <DownloadedIcon size={13} />,
                      title: t('share.badge_downloaded'),
                      kind: 'downloaded' as const,
                    }
                  : f.restored
                    ? {
                        icon: <CheckIcon size={13} />,
                        title: t('vfav.restored_badge'),
                        kind: 'restored' as const,
                      }
                    : null
              }
            />
          </section>
        ))
      ) : (
        // The list view is the 我的文件 table: a group header row, then the
        // videos of that group with the same glyph, size and time columns.
        <>
        <table className="file-table vfav-table">
          <thead>
            <tr>
              <th className="col-status" />
              <th>{t('files.th_name')}</th>
              <th className="col-size">{t('files.th_size')}</th>
              <th className="col-time">{t('vfav.col_favorited')}</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((group) => (
              <Fragment key={group.key}>
                <tr
                  className="vgroup-row"
                  onDragOver={(e) => e.preventDefault()}
                  onDrop={(e) => {
                    e.preventDefault()
                    void dropOnGroup(group)
                  }}
                >
                  <td colSpan={4}>
                    {groupLabelText(group.label, t)}
                    <span className="muted small"> · {t('vfav.group_count').replace('{n}', String(group.items.length))}</span>
                    <button
                      type="button"
                      className="link vgroup-rename"
                      disabled={busy !== ''}
                      title={t('vfav.group_rename_title')}
                      onClick={() => void renameGroup(group)}
                    >
                      {t('account.rename')}
                    </button>
                  </td>
                </tr>
                {group.items.map((f) => (
                  <tr
                    key={f.id}
                    className={selected.has(String(f.id)) ? 'selected' : ''}
                    draggable
                    onDragStart={() => startDrag(f)}
                    onDragEnd={endDrag}
                    onClick={(e) => select(order.indexOf(String(f.id)), e)}
                    onDoubleClick={() => {
                      // 完整播放 through the shared rule: every favourite row
                      // is a video, but the decision stays in one place.
                      if (openAction(toFileItem(f)) === 'video') void fullPlay(f)
                    }}
                    onPointerEnter={(e) =>
                      hover.enter(e, toFileItem(f), {
                        layout: 'list',
                        thumb: `${basePath}/api/${thumbPath(f.file_id, f.share_id)}`,
                        share: f.share_title,
                      })
                    }
                    onPointerLeave={hover.leave}
                  >
                    <td className="col-status">
                      {f.downloaded ? (
                        <span className="list-badge downloaded" title={t('share.badge_downloaded')}>
                          <DownloadedIcon size={14} />
                        </span>
                      ) : (
                        f.restored && (
                          <span className="list-badge restored" title={t('vfav.restored_badge')}>
                            <CheckIcon size={14} />
                          </span>
                        )
                      )}
                    </td>
                    <td>
                      <span className="shine-name">
                        <FileIcon file={toFileItem(f)} size={20} />
                        <span>{f.display_name || f.name}</span>
                      </span>
                      {f.display_name && (
                        <span className="muted small">
                          ({f.name})
                        </span>
                      )}
                    </td>
                    <td className="col-size muted small">{formatSize(f.size)}</td>
                    <td className="col-time muted small">
                      {dateText(f.created_at)}
                    </td>
                  </tr>
                ))}
              </Fragment>
            ))}
          </tbody>
        </table>
        {hover.card}
        </>
      )}
      </div>

      {dragging && (
        <div className="vgroup-dock" role="toolbar" aria-label={t('vfav.drag_group_title')}>
          {cards.map((card) => (
            <button
              key={card.key}
              type="button"
              className={overCard === card.key ? 'vgroup-card active' : 'vgroup-card'}
              onDragOver={(e) => e.preventDefault()}
              onDragEnter={() => setOverCard(card.key)}
              onDragLeave={() => setOverCard('')}
              onDrop={(e) => {
                e.preventDefault()
                dropOnCard(card)
              }}
            >
              <span className="vgroup-card-name">{groupLabelText(card.label, t)}</span>
              <span className="muted small">{t('vfav.group_count').replace('{n}', String(card.count))}</span>
            </button>
          ))}
        </div>
      )}

      <StatusBar selected={picked.length} total={(items ?? []).length} />

      {playing && (
        <Player
          fileId={playing.file_id}
          name={playing.name}
          streamURL={playing.stream_url}
          onClose={() => setPlaying(null)}
        />
      )}
    </section>
  )
}
