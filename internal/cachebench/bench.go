package cachebench

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"fnos-pikpak/internal/store"

	_ "modernc.org/sqlite"
)

// StatusPollInterval is how often the cache manager and the favourites page
// poll GET /api/share-cache/status while a crawl is running
// (web/src/pages/CacheManager.tsx and web/src/pages/Favorites.tsx). Every poll
// runs CountShareCache, which is three full COUNTs over the user's cache rows.
const StatusPollInterval = 2 * time.Second

// Fixture is a store database seeded from one Dataset. It also keeps a
// read-only SQL connection so the cost of the exact SQL shapes the store uses
// can be measured without changing production code.
type Fixture struct {
	Dataset       *Dataset
	Store         *store.Store
	Raw           *sql.DB
	Dir           string
	DBPath        string
	SeedDuration  time.Duration
	SeedHeapDelta int64
	SeedPeakRSS   int64

	// KeysetName/KeysetID locate a row in the middle of the big directory.
	// KeysetCursor is the paged API's opaque cursor at the same position,
	// captured once during warmup so the paged read is measured at a realistic
	// offset instead of only on the first page.
	KeysetName   string
	KeysetID     string
	KeysetCursor string
	// WriteEntries is a 1,000-entry directory the upload benchmark replaces.
	WriteEntries []store.ShareCacheEntry
	// BigDirEntries is the big directory's entry count, for offsets.
	BigDirEntries int
}

// NewFixture builds the dataset and seeds a fresh store from it.
func NewFixture(dir string, entries int, seed int64) (*Fixture, error) {
	ds := Generate(entries, seed)
	if err := ds.Validate(); err != nil {
		return nil, err
	}
	return newFixture(dir, ds)
}

func newFixture(dir string, ds *Dataset) (*Fixture, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "pikpak.db")
	st, err := store.Open(dbPath, filepath.Join(dir, "secret.key"))
	if err != nil {
		return nil, fmt.Errorf("cachebench: open store: %w", err)
	}
	// The cache v2 split moved every share_cache_* table into pikpak-cache.db.
	// The raw probes must follow the rows, or they would measure empty legacy
	// tables. PIKPAK_CACHE_DB=off keeps the old layout and DBPath.
	queryPath := dbPath
	if cachePath := st.CacheDBPath(); cachePath != "" {
		queryPath = cachePath
	}
	f := &Fixture{Dataset: ds, Store: st, Dir: dir, DBPath: queryPath}

	// A read-only connection to the same WAL database. query_only makes an
	// accidental write fail instead of hanging behind the store's writer.
	raw, err := sql.Open("sqlite", queryPath+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("cachebench: open raw connection: %w", err)
	}
	raw.SetMaxOpenConns(1)
	f.Raw = raw

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	if err := f.seed(); err != nil {
		_ = raw.Close()
		_ = st.Close()
		return nil, err
	}
	f.SeedDuration = time.Since(start)
	runtime.ReadMemStats(&after)
	f.SeedHeapDelta = int64(after.HeapAlloc) - int64(before.HeapAlloc)
	f.SeedPeakRSS = peakRSSBytes()

	ctx := context.Background()
	if _, err := st.AddShareFavorite(ctx, ds.UID, ds.ShareID, "cachebench", ""); err != nil {
		_ = raw.Close()
		_ = st.Close()
		return nil, fmt.Errorf("cachebench: seed favourite: %w", err)
	}
	if err := f.warmCostlyIndexes(ctx); err != nil {
		_ = raw.Close()
		_ = st.Close()
		return nil, err
	}
	return f, nil
}

// seed writes the whole dataset through the production writer, one directory
// per transaction. That is exactly what an initial full index does to SQLite.
func (f *Fixture) seed() error {
	ctx := context.Background()
	fetchedAt := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	// The production directory swap maintains share-level totals, so the
	// fixture starts with the state row a real share would have.
	if err := f.Store.PutShareCacheState(ctx, f.Dataset.UID, store.ShareCacheState{ShareID: f.Dataset.ShareID}); err != nil {
		return fmt.Errorf("cachebench: seed state: %w", err)
	}
	for _, dir := range f.Dataset.Dirs {
		entries := make([]store.ShareCacheEntry, 0, len(dir.Entries))
		for _, e := range dir.Entries {
			entries = append(entries, store.ShareCacheEntry{
				ID:           e.ID,
				ParentID:     e.ParentID,
				Name:         e.Name,
				Kind:         e.Kind,
				Size:         e.Size,
				Category:     e.Category,
				MimeType:     e.MimeType,
				ModifiedTime: e.ModifiedTime,
			})
		}
		if _, err := f.Store.ReplaceShareCacheDir(ctx, dir.UID, dir.ShareID, dir.FolderID, fetchedAt, true, entries); err != nil {
			return fmt.Errorf("cachebench: seed dir %q: %w", dir.FolderID, err)
		}
	}
	return nil
}

// warmCostlyIndexes resolves the cursor and write fixture once, outside any
// measured interval.
func (f *Fixture) warmCostlyIndexes(ctx context.Context) error {
	ds := f.Dataset
	for _, dir := range ds.Dirs {
		if dir.FolderID == ds.BigDirID {
			f.BigDirEntries = len(dir.Entries)
		}
	}
	offset := f.BigDirEntries / 2
	err := f.Raw.QueryRowContext(ctx, `
SELECT name_lower, file_id FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?
ORDER BY name_lower, file_id
LIMIT 1 OFFSET ?`, ds.UID, ds.ShareID, ds.BigDirID, offset).Scan(&f.KeysetName, &f.KeysetID)
	if err != nil {
		return fmt.Errorf("cachebench: keyset cursor: %w", err)
	}
	// Walk to the middle with the production page API so the benchmark uses
	// the exact token the browser would send. This runs once, outside every
	// measured interval.
	cursor := ""
	for page := 0; page < f.BigDirEntries/2/store.ShareCachePageSize; page++ {
		_, _, next, _, _, pageErr := f.Store.GetShareCacheDirPage(ctx, ds.UID, ds.ShareID, ds.BigDirID, cursor, store.ShareCachePageSize)
		if pageErr != nil {
			return fmt.Errorf("cachebench: paged cursor: %w", pageErr)
		}
		if next == "" {
			break
		}
		cursor = next
	}
	f.KeysetCursor = cursor

	write := make([]store.ShareCacheEntry, 0, 1000)
	for i := 0; i < 1000; i++ {
		write = append(write, store.ShareCacheEntry{
			ID:       fmt.Sprintf("w-%05d", i),
			ParentID: "bench-write",
			Name:     fmt.Sprintf("写入文件_%05d.mkv", i),
			Kind:     "drive#file",
			Size:     int64(i+1) * 1024,
			Category: "VIDEO",
			MimeType: "video/x-matroska",
		})
	}
	f.WriteEntries = write
	return nil
}

// Close releases the store and the raw connection.
func (f *Fixture) Close() error {
	var errs []error
	if f.Raw != nil {
		if err := f.Raw.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if f.Store != nil {
		if err := f.Store.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("cachebench: close: %v", errs)
	}
	return nil
}

// Measurement is one p50/p95 row of the baseline. Times are milliseconds;
// bytes are bytes.
type Measurement struct {
	Name                string  `json:"name"`
	Description         string  `json:"description"`
	Iterations          int     `json:"iterations"`
	P50Ms               float64 `json:"p50_ms"`
	P95Ms               float64 `json:"p95_ms"`
	MinMs               float64 `json:"min_ms"`
	MaxMs               float64 `json:"max_ms"`
	MeanMs              float64 `json:"mean_ms"`
	DBBytes             int64   `json:"db_bytes"`
	WALBytes            int64   `json:"wal_bytes"`
	MemPeakRSSBytes     int64   `json:"mem_peak_rss_bytes"`
	HeapAllocDeltaBytes int64   `json:"heap_alloc_delta_bytes"`
}

// Machine describes the box the numbers came from. The plan requires the
// machine be named because dev-container numbers are not NAS gates.
type Machine struct {
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPUs          int    `json:"cpus"`
	CPUModel      string `json:"cpu_model,omitempty"`
	MemTotalBytes int64  `json:"mem_total_bytes,omitempty"`
	GoVersion     string `json:"go_version"`
	SQLiteVersion string `json:"sqlite_version,omitempty"`
}

// Baseline names the revision the binary was built from.
type Baseline struct {
	VCSRevision string `json:"vcs_revision,omitempty"`
	VCSModified bool   `json:"vcs_modified"`
}

// Defect is one current implementation limit the later PRs must remove. The
// metrics above are the control the fix is compared against.
type Defect struct {
	Name     string         `json:"name"`
	Detail   string         `json:"detail"`
	Evidence map[string]any `json:"evidence"`
}

// DBStats is the on-disk database footprint.
type DBStats struct {
	DBBytes  int64 `json:"db_bytes"`
	WALBytes int64 `json:"wal_bytes"`
}

// Report is the JSON document `make cache-bench` prints.
type Report struct {
	Schema      int           `json:"schema"`
	GeneratedAt string        `json:"generated_at"`
	Baseline    Baseline      `json:"baseline"`
	Machine     Machine       `json:"machine"`
	Dataset     Stats         `json:"dataset"`
	DBAfterSeed DBStats       `json:"db_after_seed"`
	Metrics     []Measurement `json:"metrics"`
	Defects     []Defect      `json:"defects"`
	Notes       []string      `json:"notes"`
}

// Run generates the dataset, seeds a fresh store in dir, measures the current
// cache paths and returns the report. dir must be writable and empty is fine;
// the caller owns cleanup.
func Run(dir string, entries int, seed int64) (*Report, error) {
	// Generation is the cheapest metric and the most sensitive to scheduler
	// noise, so take three samples instead of publishing one observation.
	genSamples := make([]float64, 0, 3)
	var ds *Dataset
	for i := 0; i < 3; i++ {
		start := time.Now()
		ds = Generate(entries, seed)
		genSamples = append(genSamples, millis(time.Since(start)))
	}
	genPeak := peakRSSBytes()
	sort.Float64s(genSamples)
	if err := ds.Validate(); err != nil {
		return nil, err
	}
	f, err := newFixture(dir, ds)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	ctx := context.Background()
	report := &Report{
		Schema:      1,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Baseline:    buildBaseline(),
		Machine:     machineInfo(f.Raw),
		Dataset:     ds.Stats(),
		DBAfterSeed: DBStats{DBBytes: fileSize(f.DBPath), WALBytes: fileSize(f.DBPath + "-wal")},
		Notes: []string{
			"Dev-container numbers are for magnitude and direction only; the target NAS is slower and the absolute gates must be calibrated there.",
			"first_full_index measures the SQLite write path only; upstream page fetches are separate (500k entries need at least 5,000 pages at 100 entries per page).",
			"search_like_count and search_like_fetch_200 are cost probes for the old exact-COUNT LIKE path; since PR-6 the LIKE fallback stops at LIMIT 501 and search_like_end_to_end measures that bounded path, while search_fts_end_to_end measures the trigram index. count_all_entries, count_dir_entries and keyset_page_200 remain cost probes over the current schema.",
		},
	}

	report.Metrics = append(report.Metrics,
		Measurement{
			Name:                "dataset_generate",
			Description:         "Build the fixed 500k-entry dataset in memory (deterministic), three samples.",
			Iterations:          3,
			P50Ms:               percentile(genSamples, 0.50),
			P95Ms:               percentile(genSamples, 0.95),
			MinMs:               genSamples[0],
			MaxMs:               genSamples[len(genSamples)-1],
			MeanMs:              mean(genSamples),
			MemPeakRSSBytes:     genPeak,
			HeapAllocDeltaBytes: 0,
		},
		Measurement{
			Name:                "first_full_index",
			Description:         "Write every directory of the dataset through ReplaceShareCacheDir (one transaction per directory, one UPSERT per row) and maintain the share-level totals.",
			Iterations:          1,
			P50Ms:               millis(f.SeedDuration),
			P95Ms:               millis(f.SeedDuration),
			MinMs:               millis(f.SeedDuration),
			MaxMs:               millis(f.SeedDuration),
			MeanMs:              millis(f.SeedDuration),
			DBBytes:             fileSize(f.DBPath),
			WALBytes:            fileSize(f.DBPath + "-wal"),
			MemPeakRSSBytes:     f.SeedPeakRSS,
			HeapAllocDeltaBytes: f.SeedHeapDelta,
		},
	)

	for _, spec := range f.metricSpecs() {
		m, err := measure(f.DBPath, spec, ctx)
		if err != nil {
			return nil, err
		}
		report.Metrics = append(report.Metrics, m)
	}
	report.Defects = f.defects(entries, report.Metrics)
	return report, nil
}

type metricSpec struct {
	name        string
	description string
	warmup      int
	iterations  int
	fn          func(context.Context) error
}

func (f *Fixture) metricSpecs() []metricSpec {
	ds := f.Dataset
	likeArg := "%流浪%"
	return []metricSpec{
		{
			name:        "dir_browse_regular",
			description: "GET /api/share/files cache hit on a ~224-entry directory: one keyset page (GetShareCacheDirPage, limit 200).",
			warmup:      3,
			iterations:  30,
			fn: func(ctx context.Context) error {
				_, _, _, _, _, err := f.Store.GetShareCacheDirPage(ctx, ds.UID, ds.ShareID, ds.RegularDirID, "", 200)
				return err
			},
		},
		{
			name:        "dir_browse_50k",
			description: "GET /api/share/files cache hit on the 50,000-entry directory: one 200-row keyset page at the directory's midpoint (the token 加载更多 sends), not the first page.",
			warmup:      2,
			iterations:  20,
			fn: func(ctx context.Context) error {
				_, _, _, _, _, err := f.Store.GetShareCacheDirPage(ctx, ds.UID, ds.ShareID, ds.BigDirID, f.KeysetCursor, store.ShareCachePageSize)
				return err
			},
		},
		{
			name:        "search_like_count",
			description: "The COUNT(*) half of a two-character search: share_cache_entries JOIN cache_favorites WHERE name_lower LIKE '%流浪%'.",
			warmup:      5,
			iterations:  50,
			fn: func(ctx context.Context) error {
				var n int64
				return f.Raw.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM share_cache_entries e
JOIN cache_favorites cf ON cf.uid = e.uid AND cf.share_id = e.share_id AND cf.favorited = 1 AND cf.active = 1
WHERE e.uid = ? AND e.name_lower LIKE ? ESCAPE '\'`, ds.UID, likeArg).Scan(&n)
			},
		},
		{
			name:        "search_like_fetch_200",
			description: "The row-fetch half of the same search: the store's 13 selected columns, ORDER BY name_lower, file_id LIMIT limit+1 for a 200-row page.",
			warmup:      5,
			iterations:  50,
			fn: func(ctx context.Context) error {
				rows, err := f.Raw.QueryContext(ctx, `
SELECT e.file_id, e.parent_id, e.name, e.kind, e.size, e.category,
  e.mime_type, e.modified_time, e.phase, e.restored, e.favorited, e.share_id,
  CASE WHEN cf.display_title <> '' THEN cf.display_title ELSE COALESCE(cf.title, '') END
FROM share_cache_entries e
JOIN cache_favorites cf ON cf.uid = e.uid AND cf.share_id = e.share_id AND cf.favorited = 1 AND cf.active = 1
WHERE e.uid = ? AND e.name_lower LIKE ? ESCAPE '\'
ORDER BY e.name_lower, e.file_id
LIMIT 201`, ds.UID, likeArg)
				if err != nil {
					return err
				}
				return drain(rows, 13)
			},
		},
		{
			name:        "search_like_end_to_end",
			description: "Store.SearchShareCache with a two-character CJK query, limit 200: the bounded LIMIT 501 fallback (no COUNT) + 200 rows + path expansion.",
			warmup:      3,
			iterations:  20,
			fn: func(ctx context.Context) error {
				_, _, _, _, err := f.Store.SearchShareCache(ctx, ds.UID, "", "", "流浪", 200)
				return err
			},
		},
		{
			name:        "search_fts_end_to_end",
			description: "Store.SearchShareCache with a three-character CJK query through the FTS5 trigram index: exact MATCH COUNT + 200 rows + path expansion.",
			warmup:      3,
			iterations:  20,
			fn: func(ctx context.Context) error {
				_, _, _, _, err := f.Store.SearchShareCache(ctx, ds.UID, "", "", "复仇者", 200)
				return err
			},
		},
		{
			name:        "count_all_entries",
			description: "SELECT COUNT(*) over every row of share_cache_entries.",
			warmup:      5,
			iterations:  50,
			fn: func(ctx context.Context) error {
				var n int64
				return f.Raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM share_cache_entries`).Scan(&n)
			},
		},
		{
			name:        "count_dir_entries",
			description: "SELECT COUNT(*) for one directory's rows.",
			warmup:      5,
			iterations:  100,
			fn: func(ctx context.Context) error {
				var n int64
				return f.Raw.QueryRowContext(ctx, `
SELECT COUNT(*) FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?`, ds.UID, ds.ShareID, ds.BigDirID).Scan(&n)
			},
		},
		{
			name:        "count_share_cache_status",
			description: "Store.CountShareCache: the status endpoint now reads maintained share_cache_state aggregates (shares/dirs/entries), not the 500k entry table.",
			warmup:      3,
			iterations:  50,
			fn: func(ctx context.Context) error {
				_, _, _, err := f.Store.CountShareCache(ctx, ds.UID)
				return err
			},
		},
		{
			name:        "replace_dir_upsert_1000",
			description: "ReplaceShareCacheDir with 1,000 entries: DELETE the directory, then one UPSERT Exec per row.",
			warmup:      2,
			iterations:  5,
			fn: func(ctx context.Context) error {
				_, err := f.Store.ReplaceShareCacheDir(ctx, ds.UID, ds.ShareID, "bench-write", time.Now(), true, f.WriteEntries)
				return err
			},
		},
		{
			name:        "keyset_page_200",
			description: "Raw keyset pagination on the 50k directory: (name_lower, file_id) > cursor ORDER BY same LIMIT 200 (the SQL behind GetShareCacheDirPage).",
			warmup:      5,
			iterations:  100,
			fn: func(ctx context.Context) error {
				rows, err := f.Raw.QueryContext(ctx, `
SELECT file_id, parent_id, name, kind, size
FROM share_cache_entries
WHERE uid = ? AND share_id = ? AND parent_id = ?
  AND (name_lower, file_id) > (?, ?)
ORDER BY name_lower, file_id
LIMIT 200`, ds.UID, ds.ShareID, ds.BigDirID, f.KeysetName, f.KeysetID)
				if err != nil {
					return err
				}
				return drain(rows, 5)
			},
		},
	}
}

func drain(rows *sql.Rows, columns int) error {
	defer rows.Close()
	values := make([]any, columns)
	ptrs := make([]any, columns)
	for i := range values {
		ptrs[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
	}
	return rows.Err()
}

func measure(dbPath string, spec metricSpec, ctx context.Context) (Measurement, error) {
	for i := 0; i < spec.warmup; i++ {
		if err := spec.fn(ctx); err != nil {
			return Measurement{}, fmt.Errorf("cachebench: %s warmup: %w", spec.name, err)
		}
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	samples := make([]float64, 0, spec.iterations)
	for i := 0; i < spec.iterations; i++ {
		start := time.Now()
		if err := spec.fn(ctx); err != nil {
			return Measurement{}, fmt.Errorf("cachebench: %s: %w", spec.name, err)
		}
		samples = append(samples, millis(time.Since(start)))
	}
	runtime.ReadMemStats(&after)
	sort.Float64s(samples)
	return Measurement{
		Name:                spec.name,
		Description:         spec.description,
		Iterations:          spec.iterations,
		P50Ms:               percentile(samples, 0.50),
		P95Ms:               percentile(samples, 0.95),
		MinMs:               samples[0],
		MaxMs:               samples[len(samples)-1],
		MeanMs:              mean(samples),
		DBBytes:             fileSize(dbPath),
		WALBytes:            fileSize(dbPath + "-wal"),
		MemPeakRSSBytes:     peakRSSBytes(),
		HeapAllocDeltaBytes: int64(after.HeapAlloc) - int64(before.HeapAlloc),
	}, nil
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func mean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func millis(d time.Duration) float64 {
	return math.Round(float64(d.Microseconds())/1000*1000) / 1000
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// peakRSSBytes is the process's high-water resident set size. Linux keeps it
// in /proc/self/status; other platforms report 0 and the JSON says so with a
// zero value.
func peakRSSBytes() int64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "VmHWM:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}
	return 0
}

func buildBaseline() Baseline {
	var b Baseline
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return b
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			b.VCSRevision = setting.Value
		case "vcs.modified":
			b.VCSModified = setting.Value == "true"
		}
	}
	return b
}

func machineInfo(raw *sql.DB) Machine {
	m := Machine{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		CPUs:      runtime.NumCPU(),
		GoVersion: runtime.Version(),
	}
	m.CPUModel = procValue("/proc/cpuinfo", "model name")
	m.MemTotalBytes = memTotalBytes()
	if raw != nil {
		_ = raw.QueryRow(`SELECT sqlite_version()`).Scan(&m.SQLiteVersion)
	}
	return m
}

func procValue(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, key) {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) == 2 {
			return strings.TrimSpace(parts[1])
		}
	}
	return ""
}

func memTotalBytes() int64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return kb * 1024
	}
	return 0
}

// defects records the implementation limits the PR-1 baseline was written
// against. They are kept as the historical control: PR-3 removed the page cap
// and made the status totals read maintained aggregates, so the current code
// no longer exhibits either.
func (f *Fixture) defects(entries int, metrics []Measurement) []Defect {
	pagesRequired := (entries + PageSize - 1) / PageSize
	statusP50 := metricValue(metrics, "count_share_cache_status")
	return []Defect{
		{
			Name: "share_page_cap_cannot_cover_large_share",
			Detail: "PR-1 baseline defect, removed by PR-3 (durable directory tasks + page-level checkpoints). At baseline PikPak returns at most 100 entries per page, " +
				"so a 500k-entry share needs at least 5,000 listing pages. The crawler stopped a whole share at shareCacheMaxPages=2000 and recorded it truncated; " +
				"a truncated share was trusted for 24h, after which the same cap was hit again. A large share was therefore permanently partial, and the directory " +
				"being walked when the cap struck was discarded (no page checkpoint).",
			Evidence: map[string]any{
				"entries":                    entries,
				"page_size":                  PageSize,
				"pages_required_lower_bound": pagesRequired,
				"share_cache_max_pages":      2000,
				"max_entries_indexable":      2000 * PageSize,
				"removed_by":                 "PR-3",
			},
		},
		{
			Name: "status_poll_counts_three_tables",
			Detail: "PR-1 baseline defect, addressed by PR-2 (private cache database) and PR-3 (maintained dirs/entries aggregates). At baseline each GET /api/share-cache/status " +
				"poll ran CountShareCache, three COUNT(*) scans over share_cache_state, share_cache_dirs and share_cache_entries, on the single connection the business " +
				"database serialises behind SetMaxOpenConns(1).",
			Evidence: map[string]any{
				"poll_interval_seconds":    StatusPollInterval.Seconds(),
				"status_handler":           "GET /api/share-cache/status",
				"count_share_cache_p50_ms": statusP50,
				"count_share_cache_metric": "count_share_cache_status",
				"addressed_by":             "PR-2, PR-3",
			},
		},
	}
}

func metricValue(metrics []Measurement, name string) float64 {
	for _, m := range metrics {
		if m.Name == name {
			return m.P50Ms
		}
	}
	return 0
}
