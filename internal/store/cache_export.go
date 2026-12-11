package store

import (
	"bufio"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// The v1 export format is the user-facing backup contract: format, version and
// one share block per cached share. The same document is used by
// /api/share-cache/export, /api/share-cache/import and the cold-data archive,
// so an archive can be restored through either path. Nothing secret (pass
// code, token, account id) is ever part of it.
const (
	ShareCacheExportFormat  = "fnos-pikpak-share-cache"
	ShareCacheExportVersion = 1

	// ShareCacheImportDecompressedLimit bounds a gzipped upload after
	// decompression; the HTTP layer bounds the compressed body.
	ShareCacheImportDecompressedLimit = 1 << 30
)

// ShareCacheExportDoc is the whole export file. Shares is streamed one element
// at a time so a large index never has to be held in memory as one document.
type ShareCacheExportDoc struct {
	Format     string                  `json:"format"`
	Version    int                     `json:"version"`
	ExportedAt string                  `json:"exported_at"`
	Shares     []ShareCacheExportShare `json:"shares"`
}

// ShareCacheExportShare is one cached share. Only cache data is exported: no
// pass code, token, account id, or key ever reaches the file.
type ShareCacheExportShare struct {
	ShareID   string                `json:"share_id"`
	Title     string                `json:"title"`
	Owner     string                `json:"owner"`
	IndexedAt string                `json:"indexed_at"`
	Dirs      []ShareCacheExportDir `json:"dirs"`
}

// ShareCacheExportDir is one cached folder and the entries directly under it.
type ShareCacheExportDir struct {
	FolderID  string                 `json:"folder_id"`
	FetchedAt string                 `json:"fetched_at"`
	Complete  bool                   `json:"complete"`
	ItemCount int                    `json:"item_count"`
	Items     []ShareCacheExportItem `json:"items"`
}

// ShareCacheExportItem mirrors ShareCacheEntry in the wire shape.
type ShareCacheExportItem struct {
	ID           string `json:"id"`
	ParentID     string `json:"parent_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Size         int64  `json:"size"`
	Category     string `json:"category"`
	MimeType     string `json:"mime_type"`
	ModifiedTime string `json:"modified_time"`
	Phase        string `json:"phase"`
	Restored     bool   `json:"restored"`
	Favorited    bool   `json:"favorited"`
}

// ImportResult reports what an import actually wrote. Skipped counts
// directories the file carried that were older than (or equal to) the stored
// snapshot, plus unparsable fetched_at stamps.
type ImportResult struct {
	Shares  int `json:"shares"`
	Dirs    int `json:"dirs"`
	Entries int `json:"entries"`
	Skipped int `json:"skipped"`
}

var (
	// ErrShareCacheBadFormat marks an upload that is not a v1 export document.
	ErrShareCacheBadFormat = errors.New("store: bad share cache export format")
	// ErrShareCacheStoreFailure wraps a database failure during import.
	ErrShareCacheStoreFailure = errors.New("store: share cache import failed")
)

// WriteShareCacheExport streams every cached share of the user as one v1 JSON
// document. Shares are marshaled and written one by one so a large index never
// has to be held in memory as a single document.
func (s *Store) WriteShareCacheExport(ctx context.Context, uid int, out io.Writer) error {
	shareIDs, err := s.ListShareCacheShareIDs(ctx, uid)
	if err != nil {
		return err
	}
	return s.writeShareCacheExportShares(ctx, uid, out, cacheNow().UTC(), shareIDs)
}

func (s *Store) writeShareCacheExportShares(ctx context.Context, uid int, out io.Writer, at time.Time, shareIDs []string) error {
	if _, err := fmt.Fprintf(out, `{"format":"%s","version":%d,"exported_at":"%s"`,
		ShareCacheExportFormat, ShareCacheExportVersion, at.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if _, err := io.WriteString(out, `,"shares":[`); err != nil {
		return err
	}
	for i, shareID := range shareIDs {
		share, err := s.ExportShareCacheShare(ctx, uid, shareID)
		if err != nil {
			return err
		}
		payload, err := json.Marshal(share)
		if err != nil {
			return err
		}
		if i > 0 {
			if _, err := io.WriteString(out, ","); err != nil {
				return err
			}
		}
		if _, err := out.Write(payload); err != nil {
			return err
		}
	}
	_, err := io.WriteString(out, `]}`)
	return err
}

// ExportShareCacheShare reads one share's state, dirs and entries. A share
// whose state row is missing exports empty title/owner/indexed_at but keeps
// every cached directory, so an unloved-then-cleared favourite can be restored.
func (s *Store) ExportShareCacheShare(ctx context.Context, uid int, shareID string) (ShareCacheExportShare, error) {
	share := ShareCacheExportShare{ShareID: shareID, Dirs: []ShareCacheExportDir{}}
	st, err := s.GetShareCacheState(ctx, uid, shareID)
	switch {
	case err == nil:
		share.Title = st.Title
		share.Owner = st.Owner
		share.IndexedAt = st.IndexedAt
	case errors.Is(err, ErrNotFound), errors.Is(err, sql.ErrNoRows):
		// Never attempted: leave the heading fields empty.
	default:
		return share, err
	}

	dirs, err := s.ListShareCacheDirs(ctx, uid, shareID)
	if err != nil {
		return share, err
	}
	for _, dir := range dirs {
		_, entries, err := s.GetShareCacheDir(ctx, uid, shareID, dir.FolderID)
		if err != nil {
			return share, err
		}
		fetchedAt := ""
		if !dir.FetchedAt.IsZero() {
			fetchedAt = dir.FetchedAt.UTC().Format(time.RFC3339Nano)
		}
		out := ShareCacheExportDir{
			FolderID:  dir.FolderID,
			FetchedAt: fetchedAt,
			Complete:  dir.Complete,
			ItemCount: int(dir.ItemCount),
			Items:     make([]ShareCacheExportItem, 0, len(entries)),
		}
		for _, e := range entries {
			out.Items = append(out.Items, ShareCacheExportItem{
				ID:           e.ID,
				ParentID:     e.ParentID,
				Name:         e.Name,
				Kind:         e.Kind,
				Size:         e.Size,
				Category:     e.Category,
				MimeType:     e.MimeType,
				ModifiedTime: e.ModifiedTime,
				Phase:        e.Phase,
				Restored:     e.Restored,
				Favorited:    e.Favorited,
			})
		}
		share.Dirs = append(share.Dirs, out)
	}
	return share, nil
}

// ImportShareCacheJSON replaces the current user's cache from a streamed v1
// export. Gzipped documents (the archive format) are detected by magic bytes.
// It only touches the cache tables: no favourite is created and no crawl is
// scheduled, so an unknown share stays invisible to favourite-wide search
// until the user adds it.
func (s *Store) ImportShareCacheJSON(ctx context.Context, uid int, r io.Reader) (ImportResult, error) {
	var out ImportResult
	br := bufio.NewReader(r)
	var reader io.Reader = br
	if magic, err := br.Peek(2); err == nil && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return out, errors.Join(ErrShareCacheBadFormat, err)
		}
		defer zr.Close()
		reader = io.LimitReader(zr, ShareCacheImportDecompressedLimit)
	}
	dec := json.NewDecoder(reader)

	badFormat := func(err error) error {
		if err == nil {
			return ErrShareCacheBadFormat
		}
		return errors.Join(ErrShareCacheBadFormat, err)
	}

	tok, err := dec.Token()
	if err != nil {
		return out, badFormat(err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return out, ErrShareCacheBadFormat
	}

	var (
		format    string
		version   int
		sawShares bool
	)

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return out, badFormat(err)
		}
		key, _ := keyTok.(string)
		switch key {
		case "format":
			if err := dec.Decode(&format); err != nil {
				return out, badFormat(err)
			}
		case "version":
			if err := dec.Decode(&version); err != nil {
				return out, badFormat(err)
			}
		case "exported_at":
			var exportedAt string
			if err := dec.Decode(&exportedAt); err != nil {
				return out, badFormat(err)
			}
		case "shares":
			if format != ShareCacheExportFormat || version != ShareCacheExportVersion {
				return out, ErrShareCacheBadFormat
			}
			sawShares = true
			if err := s.importShareCacheShares(ctx, dec, uid, &out); err != nil {
				return out, err
			}
		default:
			var discard json.RawMessage
			if err := dec.Decode(&discard); err != nil {
				return out, badFormat(err)
			}
		}
	}

	if _, err := dec.Token(); err != nil {
		return out, badFormat(err)
	}
	if !sawShares || format != ShareCacheExportFormat || version != ShareCacheExportVersion {
		return out, ErrShareCacheBadFormat
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return out, ErrShareCacheBadFormat
	}
	return out, nil
}

// importShareCacheShares consumes the "shares" array one block at a time and
// writes each block before reading the next.
func (s *Store) importShareCacheShares(ctx context.Context, dec *json.Decoder, uid int, out *ImportResult) error {
	open, err := dec.Token()
	if err != nil {
		return errors.Join(ErrShareCacheBadFormat, err)
	}
	if d, ok := open.(json.Delim); !ok || d != '[' {
		return ErrShareCacheBadFormat
	}
	for dec.More() {
		var share ShareCacheExportShare
		if err := dec.Decode(&share); err != nil {
			return errors.Join(ErrShareCacheBadFormat, err)
		}
		out.Shares++
		if err := s.importShareCacheBlock(ctx, uid, share, out); err != nil {
			return err
		}
	}
	closeTok, err := dec.Token()
	if err != nil {
		return errors.Join(ErrShareCacheBadFormat, err)
	}
	if d, ok := closeTok.(json.Delim); !ok || d != ']' {
		return ErrShareCacheBadFormat
	}
	return nil
}

// importShareCacheBlock imports one share's directories and its state. A
// directory whose timestamp is empty or unparsable is skipped, as is one whose
// timestamp is not strictly newer than the stored row: import merges, so equal
// or older snapshots keep the data already cached. State is rewritten only when
// the imported indexed_at is strictly newer than the stored one, and its
// dirs/entries counts are recomputed from the surviving rows.
func (s *Store) importShareCacheBlock(ctx context.Context, uid int, share ShareCacheExportShare, out *ImportResult) error {
	storedDirs, err := s.ListShareCacheDirs(ctx, uid, share.ShareID)
	if err != nil {
		return errors.Join(ErrShareCacheStoreFailure, err)
	}
	storedFetched := make(map[string]time.Time, len(storedDirs))
	for _, dir := range storedDirs {
		storedFetched[dir.FolderID] = dir.FetchedAt
	}

	for _, dir := range share.Dirs {
		fetchedAt, err := time.Parse(time.RFC3339Nano, dir.FetchedAt)
		if err != nil {
			out.Skipped++
			continue
		}
		// ReplaceShareCacheDir treats equal timestamps as replaceable for crawl
		// idempotency; the import contract is strict-newer, so decide here.
		if prev, ok := storedFetched[dir.FolderID]; ok && !fetchedAt.After(prev) {
			out.Skipped++
			continue
		}
		cacheEntries := make([]ShareCacheEntry, 0, len(dir.Items))
		for _, item := range dir.Items {
			cacheEntries = append(cacheEntries, ShareCacheEntry{
				ID: item.ID,
				// The row belongs to the directory being imported, exactly as
				// the crawler forces it. Trusting the file's parent_id would let
				// a hand-edited export create cross-parent rows and corrupt
				// subtree search and path building.
				ParentID:     dir.FolderID,
				Name:         item.Name,
				Kind:         item.Kind,
				Size:         item.Size,
				Category:     item.Category,
				MimeType:     item.MimeType,
				ModifiedTime: item.ModifiedTime,
				Phase:        item.Phase,
				Restored:     item.Restored,
				Favorited:    item.Favorited,
			})
		}
		replaced, err := s.ReplaceShareCacheDir(ctx, uid, share.ShareID,
			dir.FolderID, fetchedAt, dir.Complete, cacheEntries)
		if err != nil {
			return errors.Join(ErrShareCacheStoreFailure, err)
		}
		if !replaced {
			out.Skipped++
			continue
		}
		storedFetched[dir.FolderID] = fetchedAt
		out.Dirs++
		out.Entries += len(cacheEntries)
	}

	importedAt, err := time.Parse(time.RFC3339Nano, share.IndexedAt)
	if err != nil {
		return nil
	}
	existing, err := s.GetShareCacheState(ctx, uid, share.ShareID)
	if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, sql.ErrNoRows) {
		return errors.Join(ErrShareCacheStoreFailure, err)
	}
	existingAt, _ := time.Parse(time.RFC3339Nano, existing.IndexedAt)
	if !importedAt.After(existingAt) {
		return nil
	}
	// Count what is actually cached after the merge, not what the file claimed:
	// skipped directories leave the previous rows in place and must be counted.
	surviving, err := s.ListShareCacheDirs(ctx, uid, share.ShareID)
	if err != nil {
		return errors.Join(ErrShareCacheStoreFailure, err)
	}
	var survivingEntries int64
	for _, dir := range surviving {
		survivingEntries += dir.ItemCount
	}
	state := ShareCacheState{
		ShareID:     share.ShareID,
		Title:       share.Title,
		Owner:       share.Owner,
		IndexedAt:   share.IndexedAt,
		AttemptedAt: share.IndexedAt,
		Dirs:        int64(len(surviving)),
		Entries:     survivingEntries,
	}
	if err := s.PutShareCacheState(ctx, uid, state); err != nil {
		return errors.Join(ErrShareCacheStoreFailure, err)
	}
	return nil
}
