// Package cachebench builds the fixed, reproducible share-cache dataset used
// to establish the cache v2 baseline, and measures the current cache
// read/write paths against it. It is benchmark-only: no production package
// imports it, and it changes no runtime behaviour.
package cachebench

import (
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultEntries is the acceptance dataset size from the cache v2 plan:
	// real caches reach at least 500,000 entries.
	DefaultEntries = 500_000
	// DefaultSeed keeps every generated name, size and duplicate placement
	// identical from one run to the next.
	DefaultSeed = int64(20261211)
	// PageSize mirrors PikPak's fixed listing page size: ListShareFiles always
	// asks for limit=100 (internal/pikpak/share.go).
	PageSize = 100
	// DefaultUID is the fnOS user the dataset belongs to.
	DefaultUID = 1000
	// DefaultShareID names the single share the dataset models.
	DefaultShareID = "SHR-cachebench"
	// chainDepth is the number of nested directories in the depth chain.
	// Together with the share root that is the "multi-level nested" fixture.
	chainDepth = 4
	// chainPer is the number of entries in each chain directory.
	chainPer = 60
	// rootFiles is the number of plain files sitting in the share root next to
	// the folder entries.
	rootFiles = 100
	// regularDirs is the number of flat directories the remaining entries are
	// spread across. Real caches have many medium directories, not one blob.
	regularDirs = 2000
)

// shortWords drive both file names and the search benchmarks. The buckets are
// the CJK lengths the FTS5 plan must handle: one and two characters cannot use
// a trigram index, three or more can.
var shortWords = []struct {
	word string
	cjk  int
}{
	{"海", 1}, {"山", 1}, {"云", 1}, {"风", 1},
	{"流浪", 2}, {"三体", 2}, {"复联", 2}, {"哪吒", 2},
	{"复仇者", 3}, {"阿凡达", 3}, {"大侦探", 3}, {"流浪者", 3},
	{"复仇者联盟", 5}, {"星际穿越", 4}, {"我的世界", 4}, {"让子弹飞", 4},
}

var extensions = []string{".mkv", ".mp4", ".jpg", ".pdf", ".bin"}

// Entry is one cached directory entry. It intentionally mirrors the fields
// store.ShareCacheEntry keeps: the dataset is written through the real store
// writer, so the fixture exercises the same schema and indexes production uses.
type Entry struct {
	ID           string
	ParentID     string
	Name         string
	Kind         string
	Size         int64
	Category     string
	MimeType     string
	ModifiedTime string
}

// Dir is one directory of the dataset and its direct entries. FolderID "" is
// the share root.
type Dir struct {
	UID      int
	ShareID  string
	FolderID string
	ParentID string
	Depth    int
	Name     string
	Entries  []Entry
}

// Pagination describes the deliberately awkward page tokens a 50k-entry
// directory produces. The tokens are metadata: a fake upstream (or a later
// crawler test) can serve ExpiredToken once its page is requested and reject
// it, hand out RepeatedToken to model a loop, or answer MalformedToken with a
// protocol error.
type Pagination struct {
	PageSize       int    `json:"page_size"`
	ExpiredToken   string `json:"expired_token"`
	ExpiredAtPage  int    `json:"expired_at_page"`
	MalformedToken string `json:"malformed_token"`
	RepeatedToken  string `json:"repeated_token"`
	RepeatedAtPage int    `json:"repeated_at_page"`
}

// Dataset is the fixed fixture. Dirs are in write order: root, the big
// directory, the depth chain, then the regular flat directories.
type Dataset struct {
	Entries        int
	Seed           int64
	UID            int
	ShareID        string
	Dirs           []Dir
	BigDirID       string
	RegularDirID   string
	MaxDepth       int
	CJKWordLengths map[string]int
	Pagination     Pagination
	// nextFile numbers file entries as they are generated. It is a counter,
	// not a recount: recomputing it per entry would make generation O(n²).
	nextFile int
}

// Token returns the page token a well-behaved upstream would emit for page n
// of a directory. n is zero-based.
func (d *Dataset) Token(folderID string, n int) string {
	return fmt.Sprintf("tok:%s:%d", folderID, n)
}

// Generate builds the dataset deterministically from entries and seed. For the
// default 500,000 entries it produces:
//
//   - one directory with 50,000 entries (500 pages at the 100-entry page size);
//   - a four-level nested chain plus the share root;
//   - 2,000 flat directories sharing the remaining ~450k entries;
//   - CJK words of one, two and three-plus characters;
//   - duplicate file names (every seventh file is the same name);
//   - expired, malformed and looping page tokens in the pagination plan.
func Generate(entries int, seed int64) *Dataset {
	if entries < 1000 {
		entries = 1000
	}
	d := &Dataset{
		Entries:        entries,
		Seed:           seed,
		UID:            DefaultUID,
		ShareID:        DefaultShareID,
		BigDirID:       "d-big",
		RegularDirID:   "d-0000",
		CJKWordLengths: map[string]int{},
	}

	bigN := entries / 10
	if bigN < 2*PageSize {
		bigN = 2 * PageSize
	}

	// Share root: two folder entries (the big directory and the chain head)
	// plus a handful of plain files, so root browsing is not special-cased.
	root := Dir{UID: d.UID, ShareID: d.ShareID, FolderID: "", ParentID: "", Depth: 0, Name: "root"}
	root.Entries = append(root.Entries,
		d.folderEntry("", d.BigDirID, "大目录"),
		d.folderEntry("", "d-chain-1", "多层目录-1"),
	)
	for i := 0; i < rootFiles; i++ {
		root.Entries = append(root.Entries, d.fileEntry(""))
	}

	// The single large directory the p50/p95 browse and keyset numbers come
	// from. It is the one a real 50k-file folder would look like.
	big := Dir{UID: d.UID, ShareID: d.ShareID, FolderID: d.BigDirID, ParentID: "", Depth: 1, Name: "大目录"}
	for i := 0; i < bigN; i++ {
		big.Entries = append(big.Entries, d.fileEntry(d.BigDirID))
	}

	// A depth chain root -> chain-1 -> chain-2 -> chain-3 -> chain-4.
	chainDirs := make([]Dir, 0, chainDepth)
	for level := 1; level <= chainDepth; level++ {
		folderID := fmt.Sprintf("d-chain-%d", level)
		parentID := ""
		if level > 1 {
			parentID = fmt.Sprintf("d-chain-%d", level-1)
		}
		dir := Dir{
			UID: d.UID, ShareID: d.ShareID, FolderID: folderID, ParentID: parentID,
			Depth: level, Name: fmt.Sprintf("多层目录-%d", level),
		}
		files := chainPer
		if level < chainDepth {
			files = chainPer - 1
		}
		for i := 0; i < files; i++ {
			dir.Entries = append(dir.Entries, d.fileEntry(folderID))
		}
		if level < chainDepth {
			dir.Entries = append(dir.Entries,
				d.folderEntry(folderID, fmt.Sprintf("d-chain-%d", level+1), fmt.Sprintf("多层目录-%d", level+1)))
		}
		chainDirs = append(chainDirs, dir)
	}

	// Spread everything left over across flat directories of roughly equal
	// size. Each flat directory also contributes one folder entry to the share
	// root, so the accounting below includes those entries. Sizes vary by one
	// to hit the requested total exactly.
	used := len(root.Entries) + len(big.Entries)
	for _, dir := range chainDirs {
		used += len(dir.Entries)
	}
	dirs := regularDirs
	// Every flat directory costs one root folder entry plus at least one file.
	if avail := entries - used; dirs > avail/2 {
		dirs = avail / 2
	}
	if dirs < 1 {
		dirs = 1
	}
	for n := 0; n < dirs; n++ {
		folderID := fmt.Sprintf("d-%04d", n)
		root.Entries = append(root.Entries,
			d.folderEntry("", folderID, fmt.Sprintf("目录-%04d", n)))
	}
	used += dirs
	remaining := entries - used
	if remaining < 0 {
		remaining = 0
	}
	per := remaining / dirs
	extra := remaining % dirs
	regular := make([]Dir, 0, dirs)
	for n := 0; n < dirs; n++ {
		folderID := fmt.Sprintf("d-%04d", n)
		size := per
		if n < extra {
			size++
		}
		dir := Dir{
			UID: d.UID, ShareID: d.ShareID, FolderID: folderID, ParentID: "",
			Depth: 1, Name: fmt.Sprintf("目录-%04d", n),
		}
		for i := 0; i < size; i++ {
			dir.Entries = append(dir.Entries, d.fileEntry(folderID))
		}
		regular = append(regular, dir)
	}

	// Write order: root, big, chain, then the flat directories.
	d.Dirs = append(d.Dirs, root, big)
	d.Dirs = append(d.Dirs, chainDirs...)
	d.Dirs = append(d.Dirs, regular...)

	bigPages := (len(big.Entries) + PageSize - 1) / PageSize
	// bigN is at least 2*PageSize, so bigPages >= 2 and the expired page is
	// always a real page. The repeated token points back at page zero: a
	// distinct, valid token on any directory with at least two pages.
	d.Pagination = Pagination{
		PageSize:       PageSize,
		ExpiredToken:   d.Token(d.BigDirID, bigPages/2),
		ExpiredAtPage:  bigPages / 2,
		MalformedToken: "token:malformed:" + d.BigDirID,
		RepeatedToken:  d.Token(d.BigDirID, 0),
		RepeatedAtPage: 0,
	}
	d.MaxDepth = chainDepth
	return d
}

func (d *Dataset) fileEntry(parentID string) Entry {
	seq := d.nextFile
	d.nextFile++
	word, cjk := wordFor(d.Seed, seq)
	d.CJKWordLengths[bucketFor(cjk)]++

	name := fmt.Sprintf("%s_%s_%06d%s", word, d.ShareID, seq, extensions[seq%len(extensions)])
	// Every seventh file repeats one name. Duplicate names are common on real
	// drives (same episode bought twice, copies synced by different clients),
	// and they are the case a name search must still report per file.
	if seq%7 == 0 {
		name = "重复文件" + extensions[seq%len(extensions)]
	}
	category, mime := mediaFor(seq)
	return Entry{
		ID:           fmt.Sprintf("f-%07d", seq),
		ParentID:     parentID,
		Name:         name,
		Kind:         "drive#file",
		Size:         int64((seq%900)+1) * 1024,
		Category:     category,
		MimeType:     mime,
		ModifiedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(seq) * time.Minute).Format(time.RFC3339),
	}
}

func (d *Dataset) folderEntry(parentID, folderID, name string) Entry {
	return Entry{
		ID:           folderID,
		ParentID:     parentID,
		Name:         name,
		Kind:         "drive#folder",
		ModifiedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}
}

// wordFor picks a short word deterministically from the seed and the file
// sequence. The splitmix64 mix keeps neighbouring files from sharing a word on
// a fixed stride while staying fully reproducible.
func wordFor(seed int64, seq int) (string, int) {
	x := uint64(seed) + uint64(seq)*0x9e3779b97f4a7c15
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x ^= x >> 31
	w := shortWords[x%uint64(len(shortWords))]
	return w.word, w.cjk
}

func bucketFor(cjk int) string {
	switch {
	case cjk <= 1:
		return "1"
	case cjk == 2:
		return "2"
	}
	return "3+"
}

func mediaFor(seq int) (category, mime string) {
	switch seq % 3 {
	case 0:
		return "VIDEO", "video/x-matroska"
	case 1:
		return "IMAGE", "image/jpeg"
	}
	return "DOC", "application/pdf"
}

// Stats is the dataset's composition, reported in the baseline JSON and
// checked by the tests.
type Stats struct {
	Entries        int            `json:"entries"`
	Dirs           int            `json:"dirs"`
	BigDirID       string         `json:"big_dir_id"`
	BigDirEntries  int            `json:"big_dir_entries"`
	BigDirPages    int            `json:"big_dir_pages"`
	RegularDirID   string         `json:"regular_dir_id"`
	MaxDepth       int            `json:"max_depth"`
	CJKWordLengths map[string]int `json:"cjk_word_lengths"`
	DuplicateNames int            `json:"duplicate_names"`
	Pagination     Pagination     `json:"pagination"`
}

// Stats summarises the fixture without trusting the generator's counters: the
// duplicate-name and entry totals are recounted from the entries themselves.
func (d *Dataset) Stats() Stats {
	total := 0
	for _, dir := range d.Dirs {
		total += len(dir.Entries)
	}
	st := Stats{
		Entries:        total,
		Dirs:           len(d.Dirs),
		BigDirID:       d.BigDirID,
		RegularDirID:   d.RegularDirID,
		MaxDepth:       d.MaxDepth,
		CJKWordLengths: map[string]int{},
		Pagination:     d.Pagination,
	}
	for bucket, n := range d.CJKWordLengths {
		st.CJKWordLengths[bucket] = n
	}
	names := map[string]int{}
	for _, dir := range d.Dirs {
		if dir.FolderID == d.BigDirID {
			st.BigDirEntries = len(dir.Entries)
			st.BigDirPages = (len(dir.Entries) + PageSize - 1) / PageSize
		}
		for _, e := range dir.Entries {
			if e.Kind != "drive#file" {
				continue
			}
			names[e.Name]++
		}
	}
	for _, n := range names {
		if n > 1 {
			st.DuplicateNames++
		}
	}
	return st
}

// Validate recomputes the dataset's invariants. Tests call it on the real
// 500k fixture; Run calls it before writing anything, so a generator change
// that silently breaks the acceptance shape fails loudly.
func (d *Dataset) Validate() error {
	total := 0
	ids := map[string]bool{}
	folderEntries := map[string]string{} // folder id -> parent id
	for _, dir := range d.Dirs {
		if dir.UID != d.UID {
			return fmt.Errorf("cachebench: dir %q has uid %d, want %d", dir.FolderID, dir.UID, d.UID)
		}
		if dir.ShareID != d.ShareID {
			return fmt.Errorf("cachebench: dir %q has share %q, want %q", dir.FolderID, dir.ShareID, d.ShareID)
		}
		for _, e := range dir.Entries {
			if e.ParentID != dir.FolderID {
				return fmt.Errorf("cachebench: entry %q parent %q, want %q", e.ID, e.ParentID, dir.FolderID)
			}
			if ids[e.ID] {
				return fmt.Errorf("cachebench: duplicate entry id %q", e.ID)
			}
			ids[e.ID] = true
			if e.Kind == "drive#folder" {
				if prev, ok := folderEntries[e.ID]; ok {
					return fmt.Errorf("cachebench: folder %q appears under %q and %q", e.ID, prev, dir.FolderID)
				}
				folderEntries[e.ID] = dir.FolderID
			}
			total++
		}
	}
	if total != d.Entries {
		return fmt.Errorf("cachebench: %d entries, want %d", total, d.Entries)
	}
	for _, dir := range d.Dirs {
		if dir.FolderID == "" {
			continue
		}
		parent, ok := folderEntries[dir.FolderID]
		if !ok {
			return fmt.Errorf("cachebench: dir %q has no folder entry in its parent", dir.FolderID)
		}
		if parent != dir.ParentID {
			return fmt.Errorf("cachebench: dir %q parent %q, folder entry says %q", dir.FolderID, dir.ParentID, parent)
		}
	}

	bigEntries := 0
	for _, dir := range d.Dirs {
		if dir.FolderID == d.BigDirID {
			bigEntries = len(dir.Entries)
		}
	}
	if bigEntries < d.Entries/10 || bigEntries < 2*PageSize {
		return fmt.Errorf("cachebench: big directory has %d entries, want >= %d", bigEntries, max(d.Entries/10, 2*PageSize))
	}
	if d.MaxDepth < chainDepth {
		return fmt.Errorf("cachebench: max depth %d, want >= %d", d.MaxDepth, chainDepth)
	}
	for _, bucket := range []string{"1", "2", "3+"} {
		if d.CJKWordLengths[bucket] == 0 {
			return fmt.Errorf("cachebench: no CJK word of length %s", bucket)
		}
	}
	badTokens := d.Pagination.ExpiredToken == "" || d.Pagination.MalformedToken == "" ||
		d.Pagination.RepeatedToken == "" || d.Pagination.ExpiredAtPage <= 0 ||
		d.Pagination.ExpiredAtPage >= (bigEntries+PageSize-1)/PageSize ||
		d.Pagination.RepeatedAtPage < 0 ||
		d.Pagination.RepeatedAtPage >= (bigEntries+PageSize-1)/PageSize ||
		d.Pagination.RepeatedToken == d.Pagination.ExpiredToken
	if badTokens {
		return fmt.Errorf("cachebench: incomplete pagination plan %+v", d.Pagination)
	}
	return nil
}

// IsExpiredToken reports whether a token is the one the dataset deliberately
// expires. A fake upstream can use it to model PikPak invalidating a page
// token mid-crawl.
func (d *Dataset) IsExpiredToken(token string) bool {
	return strings.TrimSpace(token) != "" && token == d.Pagination.ExpiredToken
}
