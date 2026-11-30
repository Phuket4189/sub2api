package service

import (
	"bufio"
	"bytes"
	"cmp"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

var errTestForwardUnavailable = errors.New("test-forward settings unavailable")

func validArchiveDate(date string) bool {
	_, err := time.Parse(time.DateOnly, date)
	return len(date) == len(time.DateOnly) && err == nil
}

// Pin a category directory. In particular a normal -> non_compliant symlink
// must not trick retention into deleting permanent records.
func openArchiveDir(base, category string, create bool) (*os.Root, error) {
	if category != testForwardNormal && category != testForwardNonCompliant {
		return nil, invalidTestForward("invalid category")
	}
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if create {
		if err := root.Mkdir(category, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := root.Lstat(category)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("archive category is not a real directory")
	}
	dir, err := root.OpenRoot(category)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		dir.Close()
		return nil, errors.New("archive directory changed")
	}
	return dir, nil
}

func regularArchiveFile(dir *os.Root, name string, flags int) (*os.File, error) {
	info, err := dir.Lstat(name)
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("not a regular archive file")
	}
	if err != nil && (!errors.Is(err, fs.ErrNotExist) || flags&os.O_CREATE == 0) {
		return nil, err
	}
	return dir.OpenFile(name, flags, 0600)
}

func (s *UserRequestTestForwardService) save(cfg *testForwardConfig, r *TestForwardRecord) (bool, error) {
	if !cfg.retains(r.Category) {
		return false, nil
	}
	line, err := json.Marshal(r)
	if err != nil {
		s.saveErrors.Add(1)
		return false, err
	}
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	current := s.config.Load()
	if current == nil || !current.retains(r.Category) || current.dir != cfg.dir {
		return false, nil
	}
	err = appendArchiveRecord(cfg, r, line)
	if err != nil {
		s.saveErrors.Add(1)
		return false, err
	}
	if r.Category == testForwardNormal {
		s.normalSaved.Add(1)
	} else {
		s.nonCompliantSaved.Add(1)
	}
	return true, nil
}

func appendArchiveRecord(cfg *testForwardConfig, r *TestForwardRecord, line []byte) error {
	dir, err := openArchiveDir(cfg.dir, r.Category, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := regularArchiveFile(dir, r.RecordedAt.Local().Format(time.DateOnly)+".jsonl", os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

type TestForwardFile struct {
	Date      string `json:"date"`
	SizeBytes int64  `json:"size_bytes"`
}

func archiveFiles(dir *os.Root) ([]TestForwardFile, error) {
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, err
	}
	files := []TestForwardFile{}
	for _, e := range entries {
		date, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !validArchiveDate(date) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		files = append(files, TestForwardFile{date, info.Size()})
	}
	slices.Reverse(files) // ReadDir sorts names lexically.
	return files, nil
}

func listArchiveFiles(base, category string) ([]TestForwardFile, error) {
	dir, err := openArchiveDir(base, category, false)
	if errors.Is(err, fs.ErrNotExist) {
		return []TestForwardFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return archiveFiles(dir)
}

type TestForwardCleanup struct {
	NormalRetentionDays     *int     `json:"normal_retention_days"`
	NormalRetentionInfinite bool     `json:"normal_retention_infinite"`
	CutoffDate              string   `json:"cutoff_date"`
	DeletedFiles            []string `json:"deleted_files"`
	DeletedCount            int      `json:"deleted_count"`
	NonCompliantPreserved   bool     `json:"non_compliant_preserved"`
	at                      time.Time
}

func (s *UserRequestTestForwardService) Cleanup(ctx context.Context) (*TestForwardCleanup, error) {
	// Serialize with config PUTs: an old cleanup must not use a stale, shorter retention.
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg := s.config.Load()
	if cfg == nil {
		return nil, errTestForwardUnavailable
	}
	return s.cleanNormal(ctx, cfg, time.Now())
}

func (s *UserRequestTestForwardService) cleanNormal(ctx context.Context, cfg *testForwardConfig, now time.Time) (*TestForwardCleanup, error) {
	// N calendar dates including today, not N*24 hours. On 2026-11-30 with N=2,
	// keep Nov 29 and Nov 30 and delete Nov 28 and earlier. Never open non_compliant.
	result := &TestForwardCleanup{NormalRetentionDays: cfg.snapshot().NormalRetentionDays, NormalRetentionInfinite: cfg.NormalRetentionDays == nil, DeletedFiles: []string{}, NonCompliantPreserved: true, at: now}
	if cfg.NormalRetentionDays == nil {
		s.lastCleanup.Store(result)
		return result, nil // Never even open a category directory in infinite mode.
	}
	cutoff := now.Local().AddDate(0, 0, 1-*cfg.NormalRetentionDays).Format(time.DateOnly)
	result.CutoffDate = cutoff
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	dir, err := openArchiveDir(cfg.dir, testForwardNormal, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		defer dir.Close()
		files, err := archiveFiles(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if f.Date >= cutoff {
				continue
			}
			name := f.Date + ".jsonl"
			if err := dir.Remove(name); err != nil {
				return nil, err
			}
			result.DeletedFiles = append(result.DeletedFiles, "normal/"+name)
		}
	}
	result.DeletedCount = len(result.DeletedFiles)
	s.lastCleanup.Store(result)
	return result, nil
}

type TestForwardStatus struct {
	TestForwardSwitches
	SourceAuditStatus     TestForwardSourceStatus `json:"source_audit_status"`
	ForwardEnabled        bool                    `json:"forward_enabled"`
	EffectiveStorageDir   string                  `json:"effective_storage_dir"`
	TotalObserved         uint64                  `json:"total_observed"`
	NonCompliantSaved     uint64                  `json:"non_compliant_saved"`
	NormalSaved           uint64                  `json:"normal_saved"`
	ForwardSent           uint64                  `json:"forward_sent"`
	ForwardSucceeded      uint64                  `json:"forward_succeeded"`
	ForwardFailed         uint64                  `json:"forward_failed"`
	DroppedQueueFull      uint64                  `json:"dropped_queue_full"`
	DiskSummaryIncomplete bool                    `json:"disk_summary_incomplete,omitempty"`
	LocalSaveErrors       uint64                  `json:"local_save_errors"`
	LastCleanupAt         *time.Time              `json:"last_cleanup_at"`
	LastCleanupDeleted    int                     `json:"last_cleanup_deleted"`
	NonCompliantFiles     []TestForwardFile       `json:"non_compliant_files"`
	NormalFiles           []TestForwardFile       `json:"normal_files"`
	TotalDiskBytes        int64                   `json:"total_disk_bytes"`
}

func (s *UserRequestTestForwardService) Status() (TestForwardStatus, error) {
	cfg := s.config.Load()
	if cfg == nil {
		return TestForwardStatus{}, errTestForwardUnavailable
	}
	status := TestForwardStatus{
		TestForwardSwitches: cfg.snapshot(), SourceAuditStatus: cfg.sourceStatus(),
		ForwardEnabled: cfg.ForwardEnabled, EffectiveStorageDir: cfg.dir,
		TotalObserved: s.observed.Load(), NonCompliantSaved: s.nonCompliantSaved.Load(), NormalSaved: s.normalSaved.Load(),
		ForwardSent: s.sent.Load(), ForwardSucceeded: s.succeeded.Load(), ForwardFailed: s.failed.Load(),
		DroppedQueueFull: s.dropped.Load(), LocalSaveErrors: s.saveErrors.Load(),
	}
	if last := s.lastCleanup.Load(); last != nil {
		at := last.at
		status.LastCleanupAt, status.LastCleanupDeleted = &at, last.DeletedCount
	}
	for _, category := range []string{testForwardNormal, testForwardNonCompliant} {
		files, err := listArchiveFiles(cfg.dir, category)
		if err != nil {
			status.DiskSummaryIncomplete = true
			files = []TestForwardFile{}
		}
		if category == testForwardNormal {
			status.NormalFiles = files
		} else {
			status.NonCompliantFiles = files
		}
		for _, f := range files {
			status.TotalDiskBytes += f.SizeBytes
		}
	}
	return status, nil
}

// Open a bounded snapshot, not a growing live log. Only immutable category
// names and exact calendar dates can reach the filesystem.
func (s *UserRequestTestForwardService) openArchive(base, category, date string) (*os.File, int64, error) {
	if !validArchiveDate(date) {
		return nil, 0, invalidTestForward("date must be YYYY-MM-DD")
	}
	s.diskMu.Lock()
	defer s.diskMu.Unlock()
	dir, err := openArchiveDir(base, category, false)
	if err != nil {
		return nil, 0, err
	}
	defer dir.Close()
	f, err := regularArchiveFile(dir, date+".jsonl", os.O_RDONLY)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

func (s *UserRequestTestForwardService) Export(category, date string) (*os.File, int64, error) {
	cfg := s.config.Load()
	if cfg == nil {
		return nil, 0, errTestForwardUnavailable
	}
	return s.openArchive(cfg.dir, category, date)
}

type TestForwardQuery struct {
	Category, Date, Protocol, Model, Keyword string
	UserID                                   *int64
	Limit, Offset                            int
}

type TestForwardPage struct {
	Items   []TestForwardRecord `json:"items"`
	Total   int                 `json:"total"`
	HasMore bool                `json:"has_more"`
}

type archiveRef struct {
	category, date string
	at             time.Time
	offset         int64
	length         int
}

// Count matches while retaining only offsets, never a whole archive of prompts
// in RAM. Snapshot readers do not hold the writer lock during a search/export.
func (s *UserRequestTestForwardService) scan(ctx context.Context, cfg *testForwardConfig, q TestForwardQuery, visit func(*TestForwardRecord, archiveRef) bool) error {
	categories := []string{testForwardNormal, testForwardNonCompliant}
	if q.Category != "all" && q.Category != "" {
		categories = []string{q.Category}
	}
	var files []archiveRef
	for _, category := range categories {
		if category != testForwardNormal && category != testForwardNonCompliant {
			return invalidTestForward("invalid category")
		}
		if q.Date != "" {
			if !validArchiveDate(q.Date) {
				return invalidTestForward("date must be YYYY-MM-DD")
			}
			files = append(files, archiveRef{category: category, date: q.Date})
			continue
		}
		entries, err := listArchiveFiles(cfg.dir, category)
		if err != nil {
			return err
		}
		for _, f := range entries {
			files = append(files, archiveRef{category: category, date: f.Date})
		}
	}
	slices.SortFunc(files, func(a, b archiveRef) int { return cmp.Compare(b.date, a.date) })
	keyword := strings.ToLower(q.Keyword)
	for _, ref := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, size, err := s.openArchive(cfg.dir, ref.category, ref.date)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		complete, err := func() (bool, error) {
			defer f.Close()
			scanner := bufio.NewScanner(io.LimitReader(f, size))
			scanner.Buffer(make([]byte, 64<<10), 32<<20)
			scanner.Split(splitArchiveLine)
			var offset int64
			for scanner.Scan() {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				line := scanner.Bytes()
				ref.offset, ref.length = offset, len(line)
				offset += int64(len(line))
				var r TestForwardRecord
				if json.Unmarshal(line, &r) != nil || r.ID == "" {
					continue
				}
				if (q.UserID != nil && *q.UserID != r.UserID) || (q.Protocol != "" && q.Protocol != r.Protocol) || (q.Model != "" && q.Model != r.Model) {
					continue
				}
				if keyword != "" && !strings.Contains(strings.ToLower(r.ExtractedText), keyword) && !strings.Contains(strings.ToLower(r.RawBody), keyword) && !strings.Contains(strings.ToLower(r.RequestID), keyword) {
					continue
				}
				ref.at = r.RecordedAt
				if !visit(&r, ref) {
					return true, nil
				}
			}
			return false, scanner.Err()
		}()
		if complete || err != nil {
			return err
		}
	}
	return nil
}

func splitArchiveLine(data []byte, eof bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i+1], nil
	}
	if eof && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// A default search of an indefinitely retained archive keeps at most 50 small
// locators while counting every match. The heap root is the oldest retained.
type archiveWindow []archiveRef

func refOrder(a, b archiveRef) int {
	if n := a.at.Compare(b.at); n != 0 {
		return n
	}
	if n := cmp.Compare(b.category, a.category); n != 0 {
		return n
	}
	return cmp.Compare(a.offset, b.offset)
}
func (h archiveWindow) Len() int           { return len(h) }
func (h archiveWindow) Less(i, j int) bool { return refOrder(h[i], h[j]) < 0 }
func (h archiveWindow) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *archiveWindow) Push(x any)        { *h = append(*h, x.(archiveRef)) }
func (h *archiveWindow) Pop() any          { i := len(*h) - 1; x := (*h)[i]; *h = (*h)[:i]; return x }

func (s *UserRequestTestForwardService) Records(ctx context.Context, q TestForwardQuery) (*TestForwardPage, error) {
	cfg := s.config.Load()
	if cfg == nil {
		return nil, errTestForwardUnavailable
	}
	if q.Limit < 1 || q.Limit > 200 || q.Offset < 0 {
		return nil, invalidTestForward("limit must be 1..200 and offset nonnegative")
	}
	var refs archiveWindow
	var total int
	pageEnd := q.Offset + min(q.Limit, math.MaxInt-q.Offset)
	if err := s.scan(ctx, cfg, q, func(_ *TestForwardRecord, ref archiveRef) bool {
		total++
		if len(refs) < pageEnd {
			heap.Push(&refs, ref)
		} else if refOrder(ref, refs[0]) > 0 {
			refs[0] = ref
			heap.Fix(&refs, 0)
		}
		return true
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(refs, func(a, b archiveRef) int { return refOrder(b, a) })
	start := min(q.Offset, len(refs))
	end := len(refs)
	page := &TestForwardPage{Items: []TestForwardRecord{}, Total: total, HasMore: end < total}
	for _, ref := range refs[start:end] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f, _, err := s.openArchive(cfg.dir, ref.category, ref.date)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} // retention raced the scan
		if err != nil {
			return nil, err
		}
		var record TestForwardRecord
		err = json.NewDecoder(io.NewSectionReader(f, ref.offset, int64(ref.length))).Decode(&record)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("read archive record: %w", err)
		}
		page.Items = append(page.Items, record)
	}
	return page, nil
}

func (s *UserRequestTestForwardService) lookup(ctx context.Context, cfg *testForwardConfig, id string) (*TestForwardRecord, error) {
	var found *TestForwardRecord
	err := s.scan(ctx, cfg, TestForwardQuery{}, func(r *TestForwardRecord, _ archiveRef) bool {
		if r.ID == id {
			found = r
			return false
		}
		return true
	})
	if err == nil && found == nil {
		err = fs.ErrNotExist
	}
	return found, err
}
