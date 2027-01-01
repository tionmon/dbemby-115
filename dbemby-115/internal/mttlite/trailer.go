package mttlite

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxVerifiedWinners = 512
	maxNegativeEntries = 1024
	segmentSignTTL     = 6 * time.Hour
	negativeMP4TTL     = 15 * time.Minute
)

var streamBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

// TrailerCandidate describes a single resolved MP4 or HLS trailer source.
type TrailerCandidate struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	URL      string `json:"url"`
	Type     string `json:"type"`    // mp4 | hls
	Quality  string `json:"quality"` // 4k | hhb_w | hhb | 1080p | hmb | 720p | ...
	Rank     int    `json:"rank"`
	Referer  string `json:"referer"`
}

type verifiedWinner struct {
	cand      TrailerCandidate
	expiresAt time.Time
}

// TrailerService resolves multi-provider trailer ladders, performs parallel
// Range: bytes=0-0 probing with verified winner caching, enforces provider
// cooldowns, and proxies MP4 Range & HMAC-signed HLS streams.
type TrailerService struct {
	mt         *MetaTubeClient
	hmacSecret string

	mu                  sync.RWMutex
	cooldowns           map[string]time.Time // provider(lower) -> cooldown until
	winners             map[string]verifiedWinner
	negCache            map[string]time.Time // negmp4:<norm> -> expiresAt
	rtSnap              *RuntimeSettings
	proxyURL            string
	proxyMode           bool
	idleTimeout         time.Duration
	cooldownDur         time.Duration
	qualOrder           []string
	allowPrivateForTest bool
	trAllowPrivate      bool
	streamHTTP          *http.Client
	probeHTTP           *http.Client
}

func NewTrailerService(mt *MetaTubeClient, hmacSecret string, rt *RuntimeSettings) *TrailerService {
	return newTrailerService(mt, hmacSecret, rt, false)
}

func newTrailerService(mt *MetaTubeClient, hmacSecret string, rt *RuntimeSettings, allowPrivateForTest bool) *TrailerService {
	s := &TrailerService{
		mt:                  mt,
		hmacSecret:          hmacSecret,
		cooldowns:           make(map[string]time.Time),
		winners:             make(map[string]verifiedWinner),
		negCache:            make(map[string]time.Time),
		allowPrivateForTest: allowPrivateForTest,
	}
	s.ApplySettings(rt)
	return s
}

// SetAllowPrivateMediaForTest toggles whether loopback/private media hosts are allowed
// (intended strictly for unit tests and DevMockMetaTube mode).
func (s *TrailerService) SetAllowPrivateMediaForTest(allow bool) {
	var oldStream *http.Client
	s.mu.Lock()
	s.allowPrivateForTest = allow
	if s.streamHTTP == nil || s.trAllowPrivate != allow {
		oldStream = s.streamHTTP
		s.rebuildHTTPClientsLocked()
	}
	s.mu.Unlock()
	if oldStream != nil {
		oldStream.CloseIdleConnections()
	}
}

func (s *TrailerService) rebuildHTTPClientsLocked() {
	rt := newPublicSafeTransport(s.proxyURL, s.allowPrivateForTest)
	checkRedir := publicSafeCheckRedirect(s.allowPrivateForTest)
	// Stream client has NO overall Timeout; idle read timeout is enforced per chunk.
	s.streamHTTP = &http.Client{
		Transport:     rt,
		CheckRedirect: checkRedir,
	}
	s.probeHTTP = &http.Client{
		Transport:     rt,
		Timeout:       6 * time.Second,
		CheckRedirect: checkRedir,
	}
	s.trAllowPrivate = s.allowPrivateForTest
}

func (s *TrailerService) ApplySettings(rt *RuntimeSettings) {
	if rt == nil {
		rt = DefaultRuntimeSettings(nil)
	}
	nextProxy := strings.TrimSpace(rt.ProxyURL)
	var oldStream *http.Client

	s.mu.Lock()
	s.rtSnap = rt.Clone()
	s.proxyMode = rt.TrailerProxyMode
	idle := rt.TrailerIdleTimeoutSec
	if idle <= 0 {
		idle = 30
	}
	s.idleTimeout = time.Duration(idle) * time.Second
	cd := rt.TrailerCooldownMinutes
	if cd <= 0 {
		cd = 30
	}
	s.cooldownDur = time.Duration(cd) * time.Minute
	if len(rt.TrailerQualityOrder) > 0 {
		s.qualOrder = append([]string{}, rt.TrailerQualityOrder...)
	} else {
		s.qualOrder = DefaultTrailerQualityOrder()
	}
	if s.streamHTTP == nil || s.proxyURL != nextProxy || s.trAllowPrivate != s.allowPrivateForTest {
		oldStream = s.streamHTTP
		s.proxyURL = nextProxy
		s.rebuildHTTPClientsLocked()
	}
	s.mu.Unlock()

	if oldStream != nil {
		oldStream.CloseIdleConnections()
	}
}

func (s *TrailerService) CloseIdleConnections() {
	s.mu.RLock()
	sc := s.streamHTTP
	pc := s.probeHTTP
	s.mu.RUnlock()
	if sc != nil {
		sc.CloseIdleConnections()
	}
	if pc != nil && pc != sc {
		pc.CloseIdleConnections()
	}
}

// Sign builds a compact HMAC-SHA256 signature for Emby .strm & HLS segment URLs.
func (s *TrailerService) Sign(payload string) string {
	if s.hmacSecret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(s.hmacSecret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))[:24]
}

func (s *TrailerService) Verify(payload, sig string) bool {
	if sig == "" || s.hmacSecret == "" {
		return false
	}
	expected := s.Sign(payload)
	return expected != "" && hmac.Equal([]byte(expected), []byte(sig))
}

func (s *TrailerService) SignStream(number, provider, id string) string {
	return s.Sign("stream\x00" + strings.ToUpper(strings.TrimSpace(number)) + "\x00" + strings.TrimSpace(provider) + "\x00" + strings.TrimSpace(id))
}

func (s *TrailerService) VerifyStream(number, provider, id, sig string) bool {
	return s.Verify("stream\x00"+strings.ToUpper(strings.TrimSpace(number))+"\x00"+strings.TrimSpace(provider)+"\x00"+strings.TrimSpace(id), sig)
}

// SignStreamWithOptions signs a temporary trailer stream URL binding mode and expiry timestamp.
func (s *TrailerService) SignStreamWithOptions(number, provider, id, mode string, exp int64) string {
	return s.Sign("stream\x00" + strings.ToUpper(strings.TrimSpace(number)) + "\x00" + strings.TrimSpace(provider) + "\x00" + strings.TrimSpace(id) + "\x00mode=" + strings.TrimSpace(mode) + "\x00exp=" + strconv.FormatInt(exp, 10))
}

// VerifyStreamRequest verifies either an expiring signed stream URL (when exp is present)
// or a legacy permanent Emby .strm signature. signedProxy is true only when mode=proxy
// was explicitly bound into a valid expiring signature.
func (s *TrailerService) VerifyStreamRequest(number, provider, id, mode, expStr, sig string) (valid bool, signedProxy bool) {
	if sig == "" || s.hmacSecret == "" {
		return false, false
	}
	expStr = strings.TrimSpace(expStr)
	if expStr != "" {
		exp, err := strconv.ParseInt(expStr, 10, 64)
		if err != nil || exp <= 0 || time.Now().Unix() > exp {
			return false, false
		}
		if s.Verify("stream\x00"+strings.ToUpper(strings.TrimSpace(number))+"\x00"+strings.TrimSpace(provider)+"\x00"+strings.TrimSpace(id)+"\x00mode="+strings.TrimSpace(mode)+"\x00exp="+strconv.FormatInt(exp, 10), sig) {
			return true, strings.TrimSpace(mode) == "proxy"
		}
		return false, false
	}
	return s.VerifyStream(number, provider, id, sig), false
}

// BuildExpiringSTRMURL generates a short-lived HMAC-signed trailer stream URL
// suitable for browser playback (binding optional mode=proxy into the signature).
func (s *TrailerService) BuildExpiringSTRMURL(publicBaseURL, number, provider, id string, proxyMode bool, ttl time.Duration) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:9300"
	}
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	exp := time.Now().Add(ttl).Unix()
	mode := ""
	if proxyMode {
		mode = "proxy"
	}
	q := url.Values{}
	if provider != "" {
		q.Set("provider", provider)
	}
	if id != "" {
		q.Set("id", id)
	}
	if mode != "" {
		q.Set("mode", mode)
	}
	q.Set("exp", strconv.FormatInt(exp, 10))
	q.Set("sig", s.SignStreamWithOptions(number, provider, id, mode, exp))
	return fmt.Sprintf("%s/api/v1/trailers/stream/%s?%s", base, url.PathEscape(number), q.Encode())
}

func (s *TrailerService) SignSegment(targetURL, referer string) string {
	return s.Sign("seg\x00" + targetURL + "\x00" + referer)
}

func (s *TrailerService) VerifySegment(targetURL, referer, sig string) bool {
	return s.Verify("seg\x00"+targetURL+"\x00"+referer, sig)
}

// SignSegmentWithExp signs an HLS segment proxy URL with an explicit Unix expiry timestamp.
func (s *TrailerService) SignSegmentWithExp(targetURL, referer string, exp int64) string {
	return s.Sign("seg\x00" + targetURL + "\x00" + referer + "\x00" + strconv.FormatInt(exp, 10))
}

// VerifySegmentWithExp verifies an HLS segment signature and rejects expired timestamps.
func (s *TrailerService) VerifySegmentWithExp(targetURL, referer, expStr, sig string) bool {
	if sig == "" || strings.TrimSpace(expStr) == "" {
		return false
	}
	exp, err := strconv.ParseInt(strings.TrimSpace(expStr), 10, 64)
	if err != nil || exp <= 0 || time.Now().Unix() > exp {
		return false
	}
	return s.Verify("seg\x00"+targetURL+"\x00"+referer+"\x00"+strconv.FormatInt(exp, 10), sig)
}

// BuildDynamicSTRMURL generates a stable, HMAC-signed trailer stream endpoint URL.
func (s *TrailerService) BuildDynamicSTRMURL(publicBaseURL, number, provider, id string) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:9300"
	}
	q := url.Values{}
	if provider != "" {
		q.Set("provider", provider)
	}
	if id != "" {
		q.Set("id", id)
	}
	q.Set("sig", s.SignStream(number, provider, id))
	return fmt.Sprintf("%s/api/v1/trailers/stream/%s?%s", base, url.PathEscape(number), q.Encode())
}

func (s *TrailerService) IsCoolingDown(provider string) bool {
	key := strings.ToLower(strings.TrimSpace(provider))
	s.mu.RLock()
	until, ok := s.cooldowns[key]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	if time.Now().After(until) {
		s.mu.Lock()
		delete(s.cooldowns, key)
		s.mu.Unlock()
		return false
	}
	return true
}

func (s *TrailerService) MarkCooldown(provider string) {
	key := strings.ToLower(strings.TrimSpace(provider))
	if key == "" {
		return
	}
	s.mu.Lock()
	s.cooldowns[key] = time.Now().Add(s.cooldownDur)
	s.mu.Unlock()
}

func (s *TrailerService) ClearCooldowns() {
	s.mu.Lock()
	s.cooldowns = map[string]time.Time{}
	s.winners = map[string]verifiedWinner{}
	s.negCache = map[string]time.Time{}
	s.mu.Unlock()
}

func (s *TrailerService) CooldownSnapshot() map[string]time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	out := make(map[string]time.Time)
	for k, v := range s.cooldowns {
		if v.After(now) {
			out[k] = v
		}
	}
	return out
}

// PruneExpired evicts expired verified winners, negative misses, and expired provider cooldowns.
func (s *TrailerService) PruneExpired() int {
	now := time.Now()
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, w := range s.winners {
		if now.After(w.expiresAt) {
			delete(s.winners, k)
			removed++
		}
	}
	for k, until := range s.cooldowns {
		if now.After(until) {
			delete(s.cooldowns, k)
			removed++
		}
	}
	for k, until := range s.negCache {
		if now.After(until) {
			delete(s.negCache, k)
			removed++
		}
	}
	return removed
}

func (s *TrailerService) isNegativeCached(key string) bool {
	s.mu.RLock()
	until, ok := s.negCache[key]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	if time.Now().After(until) {
		s.mu.Lock()
		delete(s.negCache, key)
		s.mu.Unlock()
		return false
	}
	return true
}

func (s *TrailerService) setNegativeCache(key string, ttl time.Duration) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.negCache == nil {
		s.negCache = make(map[string]time.Time)
	}
	s.negCache[key] = now.Add(ttl)
	if len(s.negCache) > maxNegativeEntries {
		for k, exp := range s.negCache {
			if now.After(exp) {
				delete(s.negCache, k)
			}
		}
		if len(s.negCache) > maxNegativeEntries {
			type kv struct {
				k   string
				exp time.Time
			}
			all := make([]kv, 0, len(s.negCache))
			for k, exp := range s.negCache {
				all = append(all, kv{k: k, exp: exp})
			}
			sort.Slice(all, func(i, j int) bool { return all[i].exp.Before(all[j].exp) })
			for i := 0; i < len(s.negCache)-maxNegativeEntries && i < len(all); i++ {
				delete(s.negCache, all[i].k)
			}
		}
	}
}

func (s *TrailerService) clearNegativeCache(key string) {
	s.mu.Lock()
	delete(s.negCache, key)
	s.mu.Unlock()
}

func (s *TrailerService) getWinner(key string) (TrailerCandidate, bool) {
	s.mu.RLock()
	w, ok := s.winners[key]
	s.mu.RUnlock()
	if !ok || time.Now().After(w.expiresAt) {
		return TrailerCandidate{}, false
	}
	if s.IsCoolingDown(w.cand.Provider) {
		return TrailerCandidate{}, false
	}
	return w.cand, true
}

func (s *TrailerService) setWinner(key string, c TrailerCandidate) {
	if c.Type == "hls" || isHLSURL(c.URL) {
		// Never cache short-lived dynamic HLS playlists persistently.
		return
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.winners[key] = verifiedWinner{cand: c, expiresAt: now.Add(2 * time.Hour)}
	if len(s.winners) > maxVerifiedWinners {
		for k, w := range s.winners {
			if now.After(w.expiresAt) {
				delete(s.winners, k)
			}
		}
		if len(s.winners) > maxVerifiedWinners {
			type kv struct {
				k   string
				exp time.Time
			}
			all := make([]kv, 0, len(s.winners))
			for k, w := range s.winners {
				all = append(all, kv{k: k, exp: w.expiresAt})
			}
			sort.Slice(all, func(i, j int) bool { return all[i].exp.Before(all[j].exp) })
			for i := 0; i < len(s.winners)-maxVerifiedWinners && i < len(all); i++ {
				delete(s.winners, all[i].k)
			}
		}
	}
}

func (s *TrailerService) clearWinner(key string) {
	s.mu.Lock()
	delete(s.winners, key)
	s.mu.Unlock()
}

// Resolve gathers playable trailer candidates across preferred and fallback providers,
// expanding DMM/FANZA HD ladders (hhb 1080p -> hmb 720p -> mhb -> dmb_w -> dm_w -> sm_w)
// and rescuing defunct *.r18.com URLs onto live cc3001.dmm.co.jp.
func (s *TrailerService) Resolve(ctx context.Context, number, preferredProvider, preferredID string, skipProviders map[string]bool) ([]TrailerCandidate, error) {
	return s.resolveWithOptions(ctx, number, preferredProvider, preferredID, skipProviders, false)
}

func (s *TrailerService) resolveWithOptions(ctx context.Context, number, preferredProvider, preferredID string, skipProviders map[string]bool, forceRefresh bool) ([]TrailerCandidate, error) {
	normNum := strings.ToUpper(strings.TrimSpace(number))
	cacheKey := fmt.Sprintf("tr:%s:%s:%s", normNum, strings.ToLower(preferredProvider), preferredID)

	s.mu.RLock()
	rtSnap := s.rtSnap
	s.mu.RUnlock()

	if !forceRefresh && len(skipProviders) == 0 && s.mt != nil {
		var cached []TrailerCandidate
		if s.mt.Resilience().GetJSON("trailers", cacheKey, &cached) && len(cached) > 0 {
			var active []TrailerCandidate
			for _, c := range cached {
				if !s.IsCoolingDown(c.Provider) {
					active = append(active, c)
				}
			}
			if len(active) > 0 {
				return active, nil
			}
		}
	}

	var candidates []TrailerCandidate
	seenURL := make(map[string]bool)
	addFromInfo := func(info *MovieInfo) {
		if info == nil {
			return
		}
		pKey := strings.ToLower(info.Provider)
		if skipProviders[pKey] || s.IsCoolingDown(info.Provider) {
			return
		}
		if u := strings.TrimSpace(info.PreviewVideoURL); u != "" && !seenURL[u] {
			t := "mp4"
			if isHLSURL(u) {
				t = "hls"
			}
			q, rank := s.detectQuality(u)
			baseCand := TrailerCandidate{
				Provider: info.Provider,
				ID:       info.ID,
				URL:      u,
				Type:     t,
				Quality:  q,
				Rank:     rank,
				Referer:  info.Homepage,
			}
			if expanded := s.expandDMM(baseCand); len(expanded) > 0 {
				for _, ec := range expanded {
					if !seenURL[ec.URL] {
						seenURL[ec.URL] = true
						candidates = append(candidates, ec)
					}
				}
			} else {
				seenURL[u] = true
				candidates = append(candidates, baseCand)
			}
		}
		if u := strings.TrimSpace(info.PreviewVideoHLSURL); u != "" && !seenURL[u] {
			seenURL[u] = true
			q, rank := s.detectQuality(u)
			candidates = append(candidates, TrailerCandidate{
				Provider: info.Provider,
				ID:       info.ID,
				URL:      u,
				Type:     "hls",
				Quality:  q,
				Rank:     rank + 1,
				Referer:  info.Homepage,
			})
		}
	}

	// 1. Try preferred provider first.
	if s.mt != nil && preferredProvider != "" && preferredID != "" && !skipProviders[strings.ToLower(preferredProvider)] && !s.IsCoolingDown(preferredProvider) {
		if info, err := s.mt.GetMovieInfo(ctx, preferredProvider, preferredID, !forceRefresh); err == nil {
			addFromInfo(info)
		}
	}

	// 2. If no candidates yet, search across MetaTube providers honoring DisabledProviders & ProviderPriority.
	if s.mt != nil && len(candidates) == 0 && normNum != "" {
		parsed := ParsePath(normNum+".mp4", DefaultCleanerConfig())
		var disabled []string
		if rtSnap != nil {
			disabled = rtSnap.DisabledProviders
		}
		hits, err := s.mt.SearchMovieWithFallbackFiltered(ctx, parsed, normNum, "", "", disabled)
		if err == nil {
			hits = FilterAndSortSearchHits(hits, rtSnap)
			tried := make(map[string]bool)
			for _, h := range hits {
				pk := strings.ToLower(h.Provider)
				if skipProviders[pk] || s.IsCoolingDown(h.Provider) || tried[pk+":"+h.ID] {
					continue
				}
				tried[pk+":"+h.ID] = true
				if info, err := s.mt.GetMovieInfo(ctx, h.Provider, h.ID, !forceRefresh); err == nil {
					addFromInfo(info)
				}
				if len(candidates) >= 6 {
					break
				}
			}
		}
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("no trailer candidates available for %s", normNum)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Rank < candidates[j].Rank
	})

	// Cache ONLY static MP4 candidates; NEVER persist dynamic HLS playlists.
	var staticOnly []TrailerCandidate
	for _, c := range candidates {
		if c.Type != "hls" && !isHLSURL(c.URL) {
			staticOnly = append(staticOnly, c)
		}
	}
	if len(staticOnly) > 0 && len(skipProviders) == 0 && s.mt != nil {
		s.mt.Resilience().SetJSON("trailers", cacheKey, staticOnly, 2*time.Hour)
	}

	return candidates, nil
}

// probeBestCandidate concurrently tests MP4 candidates (Range: bytes=0-0) so multi-rung
// quality ladders settle in a single round-trip instead of sequential 404 waits.
func (s *TrailerService) probeBestCandidate(ctx context.Context, candidates []TrailerCandidate) (TrailerCandidate, bool) {
	if len(candidates) == 0 {
		return TrailerCandidate{}, false
	}

	s.mu.RLock()
	hc := s.probeHTTP
	s.mu.RUnlock()

	maxProbe := len(candidates)
	if maxProbe > 6 {
		maxProbe = 6
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	okFlags := make([]bool, maxProbe)
	var wg sync.WaitGroup
	for i := 0; i < maxProbe; i++ {
		c := candidates[i]
		if c.Type == "hls" || isHLSURL(c.URL) {
			okFlags[i] = true
			continue
		}
		wg.Add(1)
		go func(idx int, cand TrailerCandidate) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, cand.URL, nil)
			if err != nil {
				return
			}
			req.Header.Set("Range", "bytes=0-0")
			if cand.Referer != "" {
				req.Header.Set("Referer", cand.Referer)
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
			resp, err := hc.Do(req)
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if (resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusOK) &&
				!strings.Contains(ct, "text/html") {
				okFlags[idx] = true
			}
		}(i, c)
	}
	wg.Wait()

	for i := 0; i < maxProbe; i++ {
		if okFlags[i] {
			return candidates[i], true
		}
	}
	return TrailerCandidate{}, false
}

// ResolveBestMP4 resolves trailer candidates for number, filters to browser-playable
// MP4 streams (excluding HLS .m3u8), verifies the highest-quality live URL via
// parallel Range probing + 2h winner cache, and returns the winning candidate.
func (s *TrailerService) ResolveBestMP4(ctx context.Context, number string) (*TrailerCandidate, error) {
	return s.ResolveBestMP4WithOptions(ctx, number, false)
}

// ResolveBestMP4WithOptions resolves and probes the best live MP4 trailer candidate.
// When forceRefresh is true, both the verified winner cache and 15m negative miss
// cache are bypassed. Dead candidates that fail probing are never cached.
func (s *TrailerService) ResolveBestMP4WithOptions(ctx context.Context, number string, forceRefresh bool) (*TrailerCandidate, error) {
	normNum := strings.ToUpper(strings.TrimSpace(number))
	if normNum == "" {
		return nil, fmt.Errorf("empty number")
	}
	winKey := "winmp4:" + normNum
	negKey := "negmp4:" + normNum

	if !forceRefresh {
		if win, ok := s.getWinner(winKey); ok {
			cp := win
			return &cp, nil
		}
		if s.isNegativeCached(negKey) {
			return nil, fmt.Errorf("no MP4 trailer available for %s (cached)", normNum)
		}
	} else {
		s.clearWinner(winKey)
		s.clearNegativeCache(negKey)
	}

	cands, err := s.resolveWithOptions(ctx, normNum, "", "", nil, forceRefresh)
	if err != nil {
		if ctx.Err() == nil && (s.mt == nil || !s.mt.IsCircuitOpen()) {
			s.setNegativeCache(negKey, negativeMP4TTL)
		}
		return nil, err
	}
	mp4s := make([]TrailerCandidate, 0, len(cands))
	for _, c := range cands {
		if c.Type == "mp4" && !isHLSURL(c.URL) && strings.TrimSpace(c.URL) != "" {
			mp4s = append(mp4s, c)
		}
	}
	if len(mp4s) == 0 {
		if ctx.Err() == nil {
			s.setNegativeCache(negKey, negativeMP4TTL)
		}
		return nil, fmt.Errorf("no MP4 trailer candidates for %s", normNum)
	}
	best, ok := s.probeBestCandidate(ctx, mp4s)
	if !ok {
		if ctx.Err() == nil {
			s.setNegativeCache(negKey, negativeMP4TTL)
		}
		return nil, fmt.Errorf("all %d MP4 trailer candidates failed reachability probe for %s", len(mp4s), normNum)
	}

	s.clearNegativeCache(negKey)
	s.setWinner(winKey, best)
	streamWinKey := fmt.Sprintf("win:%s:%s:%s", normNum, strings.ToLower(strings.TrimSpace(best.Provider)), strings.TrimSpace(best.ID))
	s.setWinner(streamWinKey, best)
	cp := best
	return &cp, nil
}

// ServeStream handles GET/HEAD /api/v1/trailers/stream/{number} for Emby/Jellyfin playback.
func (s *TrailerService) ServeStream(w http.ResponseWriter, r *http.Request, number, publicBaseURL string) {
	s.serveStreamWithAuth(w, r, number, publicBaseURL, false)
}

func (s *TrailerService) serveStreamWithAuth(w http.ResponseWriter, r *http.Request, number, publicBaseURL string, allowProxyOverride bool) {
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	modeOverride := strings.TrimSpace(r.URL.Query().Get("mode")) // proxy | redirect

	s.mu.RLock()
	useProxy := s.proxyMode
	allowPrivate := s.allowPrivateForTest
	s.mu.RUnlock()
	if modeOverride == "redirect" {
		useProxy = false
	} else if modeOverride == "proxy" {
		if !useProxy && !allowProxyOverride {
			http.Error(w, "proxy mode not authorized", http.StatusForbidden)
			return
		}
		useProxy = true
	}

	winnerKey := fmt.Sprintf("win:%s:%s:%s", strings.ToUpper(strings.TrimSpace(number)), strings.ToLower(provider), id)

	// Fast path: cached verified highest-resolution winner.
	if win, ok := s.getWinner(winnerKey); ok {
		if !useProxy && win.Type != "hls" {
			if _, vErr := ValidatePublicMediaURL(win.URL, allowPrivate); vErr != nil {
				http.Error(w, "blocked trailer URL", http.StatusForbidden)
				return
			}
			http.Redirect(w, r, win.URL, http.StatusFound)
			return
		}
		var err error
		var wroteHeader bool
		if win.Type == "hls" || isHLSURL(win.URL) {
			err = s.proxyHLSPlaylist(w, r, win, publicBaseURL)
		} else {
			_, wroteHeader, err = s.proxyMP4Stream(w, r, win)
		}
		if err == nil {
			return
		}
		// Never evict caches or cool down providers when the client itself disconnected/cancelled.
		if r.Context().Err() != nil {
			return
		}
		s.clearWinner(winnerKey)
		if wroteHeader {
			return
		}
	}

	candidates, err := s.Resolve(r.Context(), number, provider, id, nil)
	if err != nil || len(candidates) == 0 {
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "no trailer found", http.StatusNotFound)
		return
	}

	ordered := candidates
	if len(candidates) > 1 {
		if best, ok := s.probeBestCandidate(r.Context(), candidates); ok {
			s.setWinner(winnerKey, best)
			ordered = make([]TrailerCandidate, 0, len(candidates))
			ordered = append(ordered, best)
			for _, c := range candidates {
				if c.URL != best.URL {
					ordered = append(ordered, c)
				}
			}
		}
	}

	if !useProxy && ordered[0].Type != "hls" {
		if _, vErr := ValidatePublicMediaURL(ordered[0].URL, allowPrivate); vErr != nil {
			http.Error(w, "blocked trailer URL", http.StatusForbidden)
			return
		}
		http.Redirect(w, r, ordered[0].URL, http.StatusFound)
		return
	}

	var lastErr error
	failedProviders := map[string]bool{}
	for _, cand := range ordered {
		if r.Context().Err() != nil {
			return
		}
		var written int64
		var wroteHeader bool
		if cand.Type == "hls" || isHLSURL(cand.URL) {
			err = s.proxyHLSPlaylist(w, r, cand, publicBaseURL)
		} else {
			written, wroteHeader, err = s.proxyMP4Stream(w, r, cand)
		}
		if err == nil {
			if r.Method == http.MethodHead || written > 0 {
				s.setWinner(winnerKey, cand)
			}
			return
		}
		if r.Context().Err() != nil {
			return
		}
		if wroteHeader {
			return
		}
		lastErr = err
		failedProviders[cand.Provider] = true
	}
	if r.Context().Err() != nil {
		return
	}
	for prov := range failedProviders {
		s.MarkCooldown(prov)
	}

	msg := "all trailer sources failed"
	if lastErr != nil {
		msg += ": " + lastErr.Error()
	}
	http.Error(w, msg, http.StatusBadGateway)
}

func sanitizeStreamContentType(rawCT, fallback string) (string, bool) {
	ct := strings.TrimSpace(rawCT)
	if ct == "" {
		return fallback, true
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	switch {
	case strings.HasPrefix(mediaType, "video/"),
		strings.HasPrefix(mediaType, "audio/"),
		mediaType == "application/octet-stream",
		mediaType == "binary/octet-stream",
		mediaType == "application/mp4",
		mediaType == "application/x-mpegurl",
		mediaType == "application/vnd.apple.mpegurl",
		mediaType == "application/dash+xml":
		return mediaType, true
	case mediaType == "text/html",
		mediaType == "application/xhtml+xml",
		mediaType == "image/svg+xml",
		strings.Contains(mediaType, "javascript"),
		strings.Contains(mediaType, "ecmascript"),
		strings.HasPrefix(mediaType, "text/xml"),
		mediaType == "application/xml":
		return "", false
	default:
		return fallback, true
	}
}

func (s *TrailerService) proxyMP4Stream(w http.ResponseWriter, r *http.Request, cand TrailerCandidate) (int64, bool, error) {
	s.mu.RLock()
	hc := s.streamHTTP
	idle := s.idleTimeout
	s.mu.RUnlock()

	reqCtx, reqCancel := context.WithCancel(r.Context())
	defer reqCancel()

	req, err := http.NewRequestWithContext(reqCtx, r.Method, cand.URL, nil)
	if err != nil {
		return 0, false, err
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	if cand.Referer != "" {
		req.Header.Set("Referer", cand.Referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := hc.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return 0, false, fmt.Errorf("upstream %s HTTP %d", cand.Provider, resp.StatusCode)
	}

	safeCT, okCT := sanitizeStreamContentType(resp.Header.Get("Content-Type"), "video/mp4")
	if !okCT {
		return 0, false, fmt.Errorf("upstream %s returned unsafe content-type %q", cand.Provider, resp.Header.Get("Content-Type"))
	}

	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Content-Type", safeCT)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("X-MTT-Trailer-Source", cand.Provider)
	w.Header().Set("X-MTT-Trailer-Quality", cand.Quality)
	w.WriteHeader(resp.StatusCode)

	if r.Method == http.MethodHead {
		return 0, true, nil
	}
	written, copyErr := copyWithIdleTimeout(w, resp.Body, idle, reqCancel)
	return written, true, copyErr
}

var reHLSURI = regexp.MustCompile(`URI="([^"]+)"`)

func (s *TrailerService) proxyHLSPlaylist(w http.ResponseWriter, r *http.Request, cand TrailerCandidate, publicBaseURL string) error {
	s.mu.RLock()
	hc := s.streamHTTP
	s.mu.RUnlock()

	reqCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cand.URL, nil)
	if err != nil {
		return err
	}
	if cand.Referer != "" {
		req.Header.Set("Referer", cand.Referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("upstream HLS %s HTTP %d", cand.Provider, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}

	baseURL := resp.Request.URL
	if baseURL == nil {
		baseURL, err = url.Parse(cand.URL)
		if err != nil {
			return err
		}
	}
	rewritten, err := s.rewriteHLSManifest(string(raw), baseURL, cand.Referer, publicBaseURL)
	if err != nil {
		return err
	}

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-MTT-Trailer-Source", cand.Provider)
	w.Header().Set("X-MTT-Trailer-Quality", cand.Quality)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(rewritten))
	return nil
}

func (s *TrailerService) rewriteHLSManifest(manifest string, baseURL *url.URL, referer, publicBaseURL string) (string, error) {
	s.mu.RLock()
	allowPrivate := s.allowPrivateForTest
	s.mu.RUnlock()

	basePrefix := strings.TrimRight(publicBaseURL, "/")
	exp := time.Now().Add(segmentSignTTL).Unix()

	makeProxyURL := func(target string) (string, error) {
		trimmed := strings.TrimSpace(target)
		ref, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid HLS URI %q: %w", target, err)
		}
		resolved := trimmed
		if baseURL != nil {
			resolved = baseURL.ResolveReference(ref).String()
		}
		if _, err := ValidatePublicMediaURL(resolved, allowPrivate); err != nil {
			return "", fmt.Errorf("blocked HLS URI %q: %w", resolved, err)
		}
		sig := s.SignSegmentWithExp(resolved, referer, exp)
		q := url.Values{}
		q.Set("u", resolved)
		if referer != "" {
			q.Set("ref", referer)
		}
		q.Set("exp", strconv.FormatInt(exp, 10))
		q.Set("sig", sig)
		return basePrefix + "/api/v1/trailers/segment?" + q.Encode(), nil
	}

	var out strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(manifest))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var rewriteErr error
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out.WriteString("\n")
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.Contains(trimmed, `URI="`) {
				line = reHLSURI.ReplaceAllStringFunc(line, func(m string) string {
					if rewriteErr != nil {
						return m
					}
					sub := reHLSURI.FindStringSubmatch(m)
					if len(sub) < 2 {
						return m
					}
					proxied, err := makeProxyURL(sub[1])
					if err != nil {
						rewriteErr = err
						return m
					}
					return `URI="` + proxied + `"`
				})
				if rewriteErr != nil {
					return "", rewriteErr
				}
			}
			out.WriteString(line + "\n")
			continue
		}
		proxied, err := makeProxyURL(trimmed)
		if err != nil {
			return "", err
		}
		out.WriteString(proxied + "\n")
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// ServeSegment handles GET /api/v1/trailers/segment?u=...&ref=...&exp=...&sig=...
// Strict HMAC signature + expiry + SSRF validation prevents open-proxy abuse.
func (s *TrailerService) ServeSegment(w http.ResponseWriter, r *http.Request, publicBaseURL string) {
	targetURL := strings.TrimSpace(r.URL.Query().Get("u"))
	referer := strings.TrimSpace(r.URL.Query().Get("ref"))
	expStr := strings.TrimSpace(r.URL.Query().Get("exp"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))
	if targetURL == "" || !s.VerifySegmentWithExp(targetURL, referer, expStr, sig) {
		http.Error(w, "invalid segment signature", http.StatusForbidden)
		return
	}

	s.mu.RLock()
	hc := s.streamHTTP
	idle := s.idleTimeout
	allowPrivate := s.allowPrivateForTest
	s.mu.RUnlock()

	if _, err := ValidatePublicMediaURL(targetURL, allowPrivate); err != nil {
		http.Error(w, "blocked segment URL", http.StatusForbidden)
		return
	}

	var reqCtx context.Context
	var reqCancel context.CancelFunc
	if isHLSURL(targetURL) {
		reqCtx, reqCancel = context.WithTimeout(r.Context(), 15*time.Second)
	} else {
		reqCtx, reqCancel = context.WithCancel(r.Context())
	}
	defer reqCancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := hc.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		http.Error(w, fmt.Sprintf("segment HTTP %d", resp.StatusCode), resp.StatusCode)
		return
	}

	if isHLSURL(targetURL) || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") {
		readTimer := time.AfterFunc(15*time.Second, reqCancel)
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		readTimer.Stop()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		bu := resp.Request.URL
		if bu == nil {
			bu, _ = url.Parse(targetURL)
		}
		rewritten, err := s.rewriteHLSManifest(string(raw), bu, referer, publicBaseURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(rewritten))
		return
	}

	safeCT, okCT := sanitizeStreamContentType(resp.Header.Get("Content-Type"), "application/octet-stream")
	if !okCT {
		http.Error(w, "unsafe segment content-type", http.StatusBadGateway)
		return
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Content-Type", safeCT)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.WriteHeader(resp.StatusCode)
	_, _ = copyWithIdleTimeout(w, resp.Body, idle, reqCancel)
}

func (s *TrailerService) detectQuality(rawURL string) (string, int) {
	lower := strings.ToLower(rawURL)
	s.mu.RLock()
	order := s.qualOrder
	s.mu.RUnlock()
	for idx, q := range order {
		ql := strings.ToLower(q)
		if strings.Contains(lower, "_"+ql) || strings.Contains(lower, "-"+ql) || strings.Contains(lower, "/"+ql) || strings.Contains(lower, ql+".") {
			return ql, idx * 2
		}
	}
	return "default", len(order) * 2
}

var (
	// Matches legacy /litevideo/freepv/... and defunct *.r18.com URLs
	reDMMFreepv = regexp.MustCompile(`(?i)^https?://[^/]*(?:r18\.com|dmm\.co\.jp)(/litevideo/freepv/.+?)_(?:hhb_w|hhb|hmb_w|hmb|mhb_w|mhb|mmb_w|mmb|dmb_w|dmb|dm_w|dm|sm_w|sm)\.mp4(\?.*)?$`)
	// Matches modern FANZA tokenized /pv/<token>/<cid>mhb.mp4 or <cid>_mhb_w.mp4
	reDMMPV = regexp.MustCompile(`(?i)^(https?://[^/]*dmm\.co\.jp/pv/[^/]+/.+?)(_?)(hhb_w|hhb|hmb_w|hmb|mhb_w|mhb|mmb_w|mmb|dmb_w|dmb|dm_w|dm|sm_w|sm)\.mp4(\?.*)?$`)
)

// expandDMM rescues defunct *.r18.com URLs onto live https://cc3001.dmm.co.jp and expands
// DMM/FANZA quality ladders from 1080p (hhb) -> 720p (hmb) -> 576p/404p (mhb) -> dmb -> dm -> sm,
// preserving any signed query string suffix.
func (s *TrailerService) expandDMM(base TrailerCandidate) []TrailerCandidate {
	if m := reDMMPV.FindStringSubmatch(base.URL); len(m) >= 4 {
		prefix, sep, origTier := m[1], m[2], strings.ToLower(m[3])
		qs := ""
		if len(m) >= 5 {
			qs = m[4]
		}
		if origTier == "hhb" || origTier == "hhb_w" {
			return []TrailerCandidate{{
				Provider: base.Provider,
				ID:       base.ID,
				URL:      base.URL,
				Type:     "mp4",
				Quality:  origTier,
				Rank:     0,
				Referer:  "https://www.dmm.co.jp/",
			}}
		}
		var tiers []string
		if strings.HasSuffix(origTier, "_w") {
			tiers = []string{"hhb_w", "hmb_w", "mhb_w", "dmb_w", "dm_w", "sm_w"}
		} else {
			tiers = []string{"hhb", "hmb", "mhb", "mmb", "dm", "sm"}
		}
		out := make([]TrailerCandidate, 0, len(tiers))
		for _, tier := range tiers {
			u := prefix + sep + tier + ".mp4" + qs
			q, rank := s.detectQuality(u)
			out = append(out, TrailerCandidate{
				Provider: base.Provider,
				ID:       base.ID,
				URL:      u,
				Type:     "mp4",
				Quality:  q,
				Rank:     rank,
				Referer:  "https://www.dmm.co.jp/",
			})
		}
		return out
	}

	if m := reDMMFreepv.FindStringSubmatch(base.URL); len(m) >= 2 {
		pathPrefix := m[1]
		qs := ""
		if len(m) >= 3 {
			qs = m[2]
		}
		ladders := []string{"hhb_w", "hmb_w", "mhb_w", "dmb_w", "dm_w", "sm_w"}
		out := make([]TrailerCandidate, 0, len(ladders))
		for _, suf := range ladders {
			u := "https://cc3001.dmm.co.jp" + pathPrefix + "_" + suf + ".mp4" + qs
			q, rank := s.detectQuality(u)
			out = append(out, TrailerCandidate{
				Provider: base.Provider,
				ID:       base.ID,
				URL:      u,
				Type:     "mp4",
				Quality:  q,
				Rank:     rank,
				Referer:  "https://www.dmm.co.jp/",
			})
		}
		return out
	}

	return nil
}

func isHLSURL(u string) bool {
	return strings.Contains(strings.ToLower(u), ".m3u8")
}

// copyWithIdleTimeout streams bytes using a pooled 64KB buffer on the caller's
// goroutine (eliminating concurrent Read/Close races and per-read allocations),
// cancelling the upstream request context when a single Read stalls past idleTimeout
// and bounding stalled downstream writes via http.ResponseController.
func copyWithIdleTimeout(dst io.Writer, src io.Reader, idleTimeout time.Duration, cancel context.CancelFunc) (int64, error) {
	bp := streamBufPool.Get().(*[]byte)
	defer streamBufPool.Put(bp)
	buf := *bp

	var rc *http.ResponseController
	if rw, ok := dst.(http.ResponseWriter); ok && idleTimeout > 0 {
		rc = http.NewResponseController(rw)
		defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	}

	var total int64
	var lastWriteDeadline time.Time
	var timedOut atomic.Bool
	var timer *time.Timer
	if idleTimeout > 0 && cancel != nil {
		timer = time.AfterFunc(idleTimeout, func() {
			timedOut.Store(true)
			cancel()
		})
		defer timer.Stop()
	}

	for {
		if timer != nil {
			timer.Reset(idleTimeout)
		}
		n, rerr := src.Read(buf)
		if timer != nil {
			timer.Stop()
		}
		if n > 0 {
			if rc != nil {
				now := time.Now()
				if now.Sub(lastWriteDeadline) >= time.Second {
					_ = rc.SetWriteDeadline(now.Add(idleTimeout))
					lastWriteDeadline = now
				}
			}
			nw, werr := dst.Write(buf[:n])
			total += int64(nw)
			if werr != nil {
				return total, werr
			}
			if nw != n {
				return total, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			if timedOut.Load() {
				return total, errors.New("stream idle timeout")
			}
			return total, rerr
		}
	}
}
