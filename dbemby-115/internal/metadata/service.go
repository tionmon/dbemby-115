package metadata

import (
	"context"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/media"
	"dbemby-115/internal/trailer"
)

// RefreshProgress reports live background metadata enrichment progress.
type RefreshProgress struct {
	Running     bool   `json:"running"`
	Total       int    `json:"total"`
	Done        int    `json:"done"`
	Success     int    `json:"success"`
	Failed      int    `json:"failed"`
	CurrentCode string `json:"currentCode,omitempty"`
	StartedAt   int64  `json:"startedAt,omitempty"`
	FinishedAt  int64  `json:"finishedAt,omitempty"`
}

// Service enriches library items with merged DMM + JavDB metadata (direct image URLs, actors, tags, release date).
type Service struct {
	store   *media.Store
	trailer *trailer.Resolver
	sf      singleflight.Group

	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	asyncSem chan struct{}

	mu     sync.RWMutex
	closed bool
	prog   RefreshProgress
}

// NewService creates a work metadata service backed by SQLite and FANZA/DMM GraphQL.
func NewService(store *media.Store, tr *trailer.Resolver) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		store:    store,
		trailer:  tr,
		ctx:      ctx,
		cancel:   cancel,
		asyncSem: make(chan struct{}, 3),
	}
}

// Close cancels background metadata crawls and waits for them to finish before SQLite closes.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

// FetchOne fetches DMM metadata for one code and merges it into SQLite (preserving existing JavDB tags/info).
func (s *Service) FetchOne(ctx context.Context, rawCode string) (media.WorkMetadata, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return media.WorkMetadata{}, nil
	}
	ch := s.sf.DoChan("meta:"+code, func() (any, error) {
		fCtx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		defer cancel()
		dmm, err := s.trailer.FetchDMMMetadata(fCtx, code)
		if err != nil {
			return media.WorkMetadata{}, err
		}
		return s.store.MergeWorkMetadata(media.WorkMetadataPatch{
			Source:      "dmm",
			Code:        code,
			ContentID:   dmm.ContentID,
			Title:       dmm.Title,
			CoverURL:    dmm.CoverURL,
			ThumbURL:    dmm.ThumbURL,
			ReleaseDate: dmm.ReleaseDate,
			DurationSec: dmm.DurationSec,
			Maker:       dmm.Maker,
			Series:      dmm.Series,
			Actors:      dmm.Actors,
			Tags:        dmm.Genres,
			IsVR:        dmm.IsVR,
		})
	})
	select {
	case <-ctx.Done():
		return media.WorkMetadata{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return media.WorkMetadata{}, res.Err
		}
		return res.Val.(media.WorkMetadata), nil
	}
}

// MergeJavDB merges metadata collected by the userscript on JavDB pages into SQLite without losing DMM fields.
func (s *Service) MergeJavDB(patch media.WorkMetadataPatch) (media.WorkMetadata, error) {
	patch.Source = "javdb"
	return s.store.MergeWorkMetadata(patch)
}

// FetchByDMMURL binds a user-specified DMM/FANZA URL or content_id directly to rawCode and saves its metadata.
func (s *Service) FetchByDMMURL(ctx context.Context, rawCode, rawDMM string) (media.WorkMetadata, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return media.WorkMetadata{}, nil
	}
	dmm, err := s.trailer.FetchDMMMetadataByContentID(ctx, code, rawDMM)
	if err != nil {
		return media.WorkMetadata{}, err
	}
	return s.store.MergeWorkMetadata(media.WorkMetadataPatch{
		Source:      "dmm",
		Code:        code,
		ContentID:   dmm.ContentID,
		Title:       dmm.Title,
		CoverURL:    dmm.CoverURL,
		ThumbURL:    dmm.ThumbURL,
		ReleaseDate: dmm.ReleaseDate,
		DurationSec: dmm.DurationSec,
		Maker:       dmm.Maker,
		Series:      dmm.Series,
		Actors:      dmm.Actors,
		Tags:        dmm.Genres,
		IsVR:        dmm.IsVR,
	})
}

// TriggerAsyncIfMissing quietly fetches DMM metadata in the background for a newly indexed work.
func (s *Service) TriggerAsyncIfMissing(rawCode string) {
	code := media.NormalizeCode(rawCode)
	if code == "" || s.store == nil || s.trailer == nil {
		return
	}
	if cur, ok := s.store.GetWorkMetadata(code); ok && cur.CoverURL != "" && strings.Contains(cur.Sources, "dmm") {
		return
	}
	select {
	case s.asyncSem <- struct{}{}:
	default:
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.asyncSem
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer func() {
			<-s.asyncSem
			s.wg.Done()
		}()
		ctx, cancel := context.WithTimeout(s.ctx, 18*time.Second)
		defer cancel()
		if _, err := s.FetchOne(ctx, code); err != nil {
			log.Printf("META async %s skipped: %v", code, err)
		}
	}()
}

// Status returns a snapshot of the background metadata refresh progress.
func (s *Service) Status() RefreshProgress {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prog
}

// StartRefreshAll kicks off a bounded-concurrency background metadata crawl for all indexed library works.
func (s *Service) StartRefreshAll(onlyMissing bool) (RefreshProgress, bool) {
	s.mu.Lock()
	if s.closed || s.prog.Running {
		snap := s.prog
		s.mu.Unlock()
		return snap, false
	}

	items := s.store.ListItems(0)
	existingMeta := s.store.ListAllWorkMetadata()
	codeSet := make(map[string]struct{})
	for _, it := range items {
		c := media.NormalizeCode(it.Code)
		if c == "" {
			continue
		}
		if onlyMissing {
			if m, ok := existingMeta[c]; ok && m.CoverURL != "" && len(m.Tags) > 0 && strings.Contains(m.Sources, "dmm") {
				continue
			}
		}
		codeSet[c] = struct{}{}
	}
	codes := make([]string, 0, len(codeSet))
	for c := range codeSet {
		codes = append(codes, c)
	}
	sort.Strings(codes)

	now := time.Now().UnixMilli()
	if len(codes) == 0 {
		s.prog = RefreshProgress{
			Running:    false,
			Total:      0,
			Done:       0,
			StartedAt:  now,
			FinishedAt: now,
		}
		snap := s.prog
		s.mu.Unlock()
		return snap, true
	}

	s.prog = RefreshProgress{
		Running:   true,
		Total:     len(codes),
		StartedAt: now,
	}
	snap := s.prog
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
	loop:
		for _, code := range codes {
			if s.ctx.Err() != nil {
				break loop
			}
			code := code
			select {
			case sem <- struct{}{}:
				if s.ctx.Err() != nil {
					<-sem
					break loop
				}
			case <-s.ctx.Done():
				break loop
			}
			wg.Add(1)
			go func() {
				defer func() {
					<-sem
					wg.Done()
				}()
				s.mu.Lock()
				s.prog.CurrentCode = code
				s.mu.Unlock()

				ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
				_, err := s.FetchOne(ctx, code)
				cancel()

				s.mu.Lock()
				s.prog.Done++
				if err == nil {
					s.prog.Success++
				} else {
					s.prog.Failed++
				}
				s.mu.Unlock()
			}()
		}
		wg.Wait()
		s.mu.Lock()
		s.prog.Running = false
		s.prog.CurrentCode = ""
		s.prog.FinishedAt = time.Now().UnixMilli()
		final := s.prog
		s.mu.Unlock()
		log.Printf("META BATCH DONE: total=%d success=%d failed=%d", final.Total, final.Success, final.Failed)
	}()

	return snap, true
}
