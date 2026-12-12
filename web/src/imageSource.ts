import { playPath } from './player'

export type ImageSource = { shareId?: string; account?: string }
export type ImageURLPayload = {
  file_id: string
  name: string
  mime: string
  size: number
  stream_url: string
  download_url?: string
}
export type ImageURLs = ImageURLPayload & { download_url: string }

// imageSourcePath addresses the signed image stream for one row. A share file
// needs its share id; a drive file spends the account's session and must carry
// the row's own account.
export function imageSourcePath(source: ImageSource, fileID: string): string {
  if (source.shareId) {
    return `share/file?share_id=${encodeURIComponent(source.shareId)}&file_id=${encodeURIComponent(fileID)}`
  }
  return playPath(fileID, source.account)
}

// normalizeImageURLs gives both sources one shape: the drive play route has no
// download link, and its stream URL is the file's own content.
export function normalizeImageURLs(got: ImageURLPayload): ImageURLs {
  return { ...got, download_url: got.download_url || got.stream_url }
}