package magnet

import (
	"context"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/sync/singleflight"
)

const (
	defaultCacheTTL    = 10 * time.Minute
	maxRowsPerEngine   = 40
	maxOMagDetailFetch = 10
	browserUA          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// RawItem is a single magnet result parsed from one search engine.
type RawItem struct {
	Title   string `json:"title"`
	MagLink string `json:"maglink"`
	Size    string `json:"size"`
	Date    string `json:"date"`
	Files   string `json:"files,omitempty"`
	Src     string `json:"src,omitempty"`
}

// SourceRef links an aggregated item back to a specific search engine.
type SourceRef struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Title string `json:"title,omitempty"`
	Src   string `json:"src,omitempty"`
	Size  string `json:"size,omitempty"`
	Date  string `json:"date,omitempty"`
	Files string `json:"files,omitempty"`
}

// AggregatedItem is a deduplicated magnet/ED2K entry merged across engines.
type AggregatedItem struct {
	Hash        string      `json:"hash"`
	Title       string      `json:"title"`
	MagLink     string      `json:"maglink"`
	Size        string      `json:"size"`
	SizeBytes   int64       `json:"sizeBytes"`
	Date        string      `json:"date"`
	DateMs      int64       `json:"dateMs"`
	Files       string      `json:"files,omitempty"`
	IsLTX       bool        `json:"isLtx"`
	IsED2K      bool        `json:"isEd2k"`
	Sources     []SourceRef `json:"sources"`
	SourceKeys  []string    `json:"sourceKeys"`
	SourceCount int         `json:"sourceCount"`
}

// SiteStatus describes one engine's query outcome.
type SiteStatus struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	State       string `json:"state"` // ok | empty | error | timeout | partial
	RawCount    int    `json:"rawCount"`
	UniqueCount int    `json:"uniqueCount"`
	ElapsedMs   int64  `json:"ms"`
	URL         string `json:"url,omitempty"`
	Error       string `json:"error,omitempty"`
	Cached      bool   `json:"cached,omitempty"`
}

// AggregateStats summarizes cross-engine merge statistics.
type AggregateStats struct {
	RawTotal      int `json:"rawTotal"`
	UniqueTotal   int `json:"uniqueTotal"`
	MergedTotal   int `json:"mergedTotal"`
	TotalSites    int `json:"totalSites"`
	AnsweredSites int `json:"answeredSites"`
	FailedSites   int `json:"failedSites"`
}

// AggregateResult is returned by GET /api/magnets.
type AggregateResult struct {
	OK        bool             `json:"ok"`
	Keyword   string           `json:"keyword"`
	Sites     []SiteStatus     `json:"sites"`
	Items     []AggregatedItem `json:"items"`
	Stats     AggregateStats   `json:"stats"`
	ElapsedMs int64            `json:"elapsedMs"`
	Cached    bool             `json:"cached"`
}

type engineResult struct {
	rows    []RawItem
	url     string
	partial bool
	warning string
	ms      int64
	err     error
}

type cachedSite struct {
	res       engineResult
	expiresAt time.Time
}

type engineSpec struct {
	Key     string
	Label   string
	Timeout time.Duration
	Search  func(ctx context.Context, keyword string) (engineResult, error)
}

// Aggregator queries 6 public JAV magnet search engines concurrently, deduplicating by infohash.
type Aggregator struct {
	cli     *http.Client
	engines []engineSpec

	mu        sync.RWMutex
	siteCache map[string]cachedSite
	sf        singleflight.Group
}

// NewAggregator constructs the multi-engine magnet aggregator.
func NewAggregator() *Aggregator {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.MaxIdleConns = 64
	transport.MaxIdleConnsPerHost = 12
	transport.IdleConnTimeout = 60 * time.Second
	transport.ResponseHeaderTimeout = 10 * time.Second
	transport.ForceAttemptHTTP2 = true
	a := &Aggregator{
		cli:       &http.Client{Timeout: 15 * time.Second, Transport: transport},
		siteCache: make(map[string]cachedSite),
	}
	a.engines = []engineSpec{
		{Key: "sukebei", Label: "Sukebei", Timeout: 10 * time.Second, Search: a.searchSukebei},
		{Key: "u3c3", Label: "U3C3", Timeout: 10 * time.Second, Search: a.searchU3C3},
		{Key: "u9a9", Label: "U9A9", Timeout: 10 * time.Second, Search: a.searchU9A9},
		{Key: "omag", Label: "ØMagnet", Timeout: 14 * time.Second, Search: a.searchOMagnet},
	}
	return a
}

var (
	reBTIH      = regexp.MustCompile(`(?i)urn:btih:([a-z2-7]{32}|[a-f0-9]{40})(?:$|[^a-z0-9])`)
	reED2KHash  = regexp.MustCompile(`(?i)^ed2k://\|file\|[^|]*\|\d+\|([a-f0-9]{32})(?:\|h=[a-z2-7]{32})?\|/?$`)
	reSize      = regexp.MustCompile(`(?i)([\d.,]+)\s*(TiB|GiB|MiB|KiB|TB|GB|MB|KB|B)`)
	reDate      = regexp.MustCompile(`(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})`)
	reU3C3Token = regexp.MustCompile(`\bvar\s+nmefafej\s*=\s*["']([^"']+)["']`)
	reOMagFiles = regexp.MustCompile(`(?i)Files\s*\(\s*(\d+)\s*\)`)
	reLTX            = regexp.MustCompile(`(?i)ltx`)
	reCodeSplitDelim = regexp.MustCompile(`^([A-Z0-9]{1,15})[-_\s]+0*(\d{2,10})$`)
	reCodeSplit      = regexp.MustCompile(`^([0-9]*[A-Z]{2,15})0*(\d{2,10})$`)
)

// HashOf extracts a normalized 40-char lowercase hex BTIH or "ed2k:<32hex>" key.
func HashOf(link string) string {
	s := strings.TrimSpace(link)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "ed2k://%7c") {
		if dec, err := url.PathUnescape(s); err == nil {
			s = dec
		}
	}
	if m := reED2KHash.FindStringSubmatch(s); len(m) == 2 {
		return "ed2k:" + strings.ToLower(m[1])
	}
	m := reBTIH.FindStringSubmatch(s)
	if len(m) != 2 {
		return ""
	}
	h := strings.ToLower(m[1])
	if len(h) == 40 {
		return h
	}
	if len(h) == 32 {
		if b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(h)); err == nil && len(b) == 20 {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

// ParseSize converts "4.82 GiB" / "1,200 MB" to bytes.
func ParseSize(raw string) int64 {
	m := reSize.FindStringSubmatch(raw)
	if len(m) != 3 {
		return 0
	}
	numStr := strings.ReplaceAll(m[1], ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return 0
	}
	mult := float64(1)
	switch strings.ToLower(m[2]) {
	case "kb", "kib":
		mult = 1024
	case "mb", "mib":
		mult = 1024 * 1024
	case "gb", "gib":
		mult = 1024 * 1024 * 1024
	case "tb", "tib":
		mult = 1024 * 1024 * 1024 * 1024
	}
	return int64(math.Round(val * mult))
}

// ParseDate parses YYYY-MM-DD style dates into Unix milliseconds.
func ParseDate(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if m := reDate.FindStringSubmatch(s); len(m) == 4 {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if y >= 1990 && mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
			return time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC).UnixMilli()
		}
	}
	return 0
}

// compileKeywordMatcher precompiles the code-matching regex ONCE per keyword instead of per torrent row.
func compileKeywordMatcher(keyword string) func(string) bool {
	kRaw := strings.ToUpper(strings.TrimSpace(keyword))
	kClean := stripNonAlnum(kRaw)
	if kClean == "" {
		return func(string) bool { return false }
	}
	var prefix, num string
	if m := reCodeSplitDelim.FindStringSubmatch(kRaw); len(m) == 3 {
		prefix, num = m[1], m[2]
	} else if m := reCodeSplit.FindStringSubmatch(kClean); len(m) == 3 {
		prefix, num = m[1], m[2]
	}
	if prefix != "" && num != "" {
		num = strings.TrimLeft(num, "0")
		if num == "" {
			num = "0"
		}
		pat := fmt.Sprintf(`(?i)(?:^|[^A-Z0-9])%s[\s._-]*0*%s(?:$|[^0-9])`, regexp.QuoteMeta(prefix), regexp.QuoteMeta(num))
		if re, err := regexp.Compile(pat); err == nil {
			return func(title string) bool {
				tUp := strings.ToUpper(strings.TrimSpace(title))
				return tUp != "" && re.MatchString(tUp)
			}
		}
	}
	return func(title string) bool {
		tUp := strings.ToUpper(strings.TrimSpace(title))
		return tUp != "" && strings.Contains(stripNonAlnum(tUp), kClean)
	}
}

// TitleMatchesKeyword verifies a torrent title genuinely matches the queried JAV code (preventing unrelated spam).
func TitleMatchesKeyword(title, keyword string) bool {
	return compileKeywordMatcher(keyword)(title)
}

func stripNonAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (a *Aggregator) fetchHTML(ctx context.Context, targetURL, referer string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", targetURL, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8,ja;q=0.7")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := a.cli.Do(req)
	if err != nil {
		return "", targetURL, err
	}
	defer resp.Body.Close()
	finalURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", finalURL, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return "", finalURL, err
	}
	return string(body), finalURL, nil
}

// Search queries all enabled engines concurrently, merges & deduplicates by infohash, and caches per-engine results for 10m.
func (a *Aggregator) Search(ctx context.Context, keyword string, forceRefresh bool, onlyEngines []string) *AggregateResult {
	started := time.Now()
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return &AggregateResult{OK: true, Keyword: "", Sites: []SiteStatus{}, Items: []AggregatedItem{}}
	}

	filterSet := make(map[string]struct{})
	for _, k := range onlyEngines {
		if clean := strings.ToLower(strings.TrimSpace(k)); clean != "" {
			filterSet[clean] = struct{}{}
		}
	}

	var active []engineSpec
	for _, e := range a.engines {
		if len(filterSet) > 0 {
			if _, ok := filterSet[e.Key]; !ok {
				continue
			}
		}
		active = append(active, e)
	}
	if len(active) == 0 {
		active = a.engines
	}

	type siteRun struct {
		spec   engineSpec
		res    engineResult
		cached bool
	}
	runs := make([]siteRun, len(active))
	var wg sync.WaitGroup
	allCached := true
	var cacheFlagMu sync.Mutex

	for i, spec := range active {
		i, spec := i, spec
		wg.Add(1)
		go func() {
			defer wg.Done()
			cKey := spec.Key + "|" + strings.ToLower(kw)
			if !forceRefresh {
				a.mu.RLock()
				entry, ok := a.siteCache[cKey]
				a.mu.RUnlock()
				if ok && entry.expiresAt.After(time.Now()) {
					runs[i] = siteRun{spec: spec, res: entry.res, cached: true}
					return
				}
			}
			cacheFlagMu.Lock()
			allCached = false
			cacheFlagMu.Unlock()

			sfCh := a.sf.DoChan("mag:"+cKey, func() (any, error) {
				t0 := time.Now()
				// Detach from first caller ctx to avoid singleflight cascade cancellation.
				eCtx, cancel := context.WithTimeout(context.Background(), spec.Timeout)
				defer cancel()
				res, err := spec.Search(eCtx, kw)
				res.ms = time.Since(t0).Milliseconds()
				if err != nil {
					res.err = err
				}
				if res.err == nil && !res.partial {
					a.mu.Lock()
					if len(a.siteCache) >= 1000 {
						now := time.Now()
						for k, ent := range a.siteCache {
							if !ent.expiresAt.After(now) {
								delete(a.siteCache, k)
							}
						}
						if len(a.siteCache) >= 1000 {
							evict := len(a.siteCache) - 1000 + 100
							for k := range a.siteCache {
								delete(a.siteCache, k)
								evict--
								if evict <= 0 {
									break
								}
							}
						}
					}
					a.siteCache[cKey] = cachedSite{res: res, expiresAt: time.Now().Add(defaultCacheTTL)}
					a.mu.Unlock()
				}
				return res, nil
			})
			select {
			case <-ctx.Done():
				runs[i] = siteRun{spec: spec, res: engineResult{err: ctx.Err()}, cached: false}
			case sfRes := <-sfCh:
				runs[i] = siteRun{spec: spec, res: sfRes.Val.(engineResult), cached: false}
			}
		}()
	}
	wg.Wait()

	// Merge & deduplicate across engines
	sites := make([]SiteStatus, len(runs))
	byHash := make(map[string]*AggregatedItem)
	order := make([]string, 0, 64)
	rawTotal := 0

	for i, run := range runs {
		st := SiteStatus{
			Key:       run.spec.Key,
			Label:     run.spec.Label,
			ElapsedMs: run.res.ms,
			URL:       run.res.url,
			Cached:    run.cached,
		}
		if run.res.err != nil {
			if errors.Is(run.res.err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(run.res.err.Error()), "timeout") {
				st.State = "timeout"
				st.Error = "请求超时"
			} else {
				st.State = "error"
				st.Error = run.res.err.Error()
			}
			sites[i] = st
			continue
		}
		rows := run.res.rows
		if len(rows) > maxRowsPerEngine {
			rows = rows[:maxRowsPerEngine]
		}
		st.RawCount = len(rows)
		rawTotal += len(rows)
		if run.res.partial {
			st.State = "partial"
			st.Error = run.res.warning
		} else if len(rows) > 0 {
			st.State = "ok"
		} else {
			st.State = "empty"
		}

		for idx, row := range rows {
			title := strings.TrimSpace(row.Title)
			link := strings.TrimSpace(row.MagLink)
			if title == "" || link == "" {
				continue
			}
			h := HashOf(link)
			key := h
			if key == "" {
				key = fmt.Sprintf("~%s~%d", run.spec.Key, idx)
			}
			sizeBytes := ParseSize(row.Size)
			dateMs := ParseDate(row.Date)
			isLTX := reLTX.MatchString(title) || reLTX.MatchString(link)
			isED2K := strings.HasPrefix(strings.ToLower(link), "ed2k://")

			existing, ok := byHash[key]
			if !ok {
				existing = &AggregatedItem{
					Hash:      h,
					Title:     title,
					MagLink:   link,
					Size:      strings.TrimSpace(row.Size),
					SizeBytes: sizeBytes,
					Date:      strings.TrimSpace(row.Date),
					DateMs:    dateMs,
					Files:     strings.TrimSpace(row.Files),
					IsLTX:     isLTX,
					IsED2K:    isED2K,
				}
				byHash[key] = existing
				order = append(order, key)
				st.UniqueCount++
			} else {
				if len(title) > len(existing.Title) {
					existing.Title = title
					existing.MagLink = link
				}
				if sizeBytes > existing.SizeBytes {
					existing.Size = strings.TrimSpace(row.Size)
					existing.SizeBytes = sizeBytes
				}
				if existing.DateMs == 0 && dateMs > 0 {
					existing.Date = strings.TrimSpace(row.Date)
					existing.DateMs = dateMs
				}
				if existing.Files == "" && strings.TrimSpace(row.Files) != "" {
					existing.Files = strings.TrimSpace(row.Files)
				}
				if isLTX {
					existing.IsLTX = true
				}
			}
			existing.Sources = append(existing.Sources, SourceRef{
				Key:   run.spec.Key,
				Label: run.spec.Label,
				Title: title,
				Src:   row.Src,
				Size:  strings.TrimSpace(row.Size),
				Date:  strings.TrimSpace(row.Date),
				Files: strings.TrimSpace(row.Files),
			})
			hasSrcKey := false
			for _, sk := range existing.SourceKeys {
				if sk == run.spec.Key {
					hasSrcKey = true
					break
				}
			}
			if !hasSrcKey {
				existing.SourceKeys = append(existing.SourceKeys, run.spec.Key)
			}
		}
		sites[i] = st
	}

	items := make([]AggregatedItem, 0, len(order))
	for _, k := range order {
		it := byHash[k]
		it.SourceCount = len(it.SourceKeys)
		items = append(items, *it)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsLTX != items[j].IsLTX {
			return items[i].IsLTX
		}
		if items[i].SizeBytes != items[j].SizeBytes {
			return items[i].SizeBytes > items[j].SizeBytes
		}
		return items[i].SourceCount > items[j].SourceCount
	})

	answered, failed := 0, 0
	for _, st := range sites {
		if st.State == "ok" || st.State == "empty" {
			answered++
		} else if st.State == "error" || st.State == "timeout" || st.State == "partial" {
			failed++
		}
	}
	merged := rawTotal - len(items)
	if merged < 0 {
		merged = 0
	}

	return &AggregateResult{
		OK:      true,
		Keyword: kw,
		Sites:   sites,
		Items:   items,
		Stats: AggregateStats{
			RawTotal:      rawTotal,
			UniqueTotal:   len(items),
			MergedTotal:   merged,
			TotalSites:    len(sites),
			AnsweredSites: answered,
			FailedSites:   failed,
		},
		ElapsedMs: time.Since(started).Milliseconds(),
		Cached:    allCached,
	}
}

// ---------------------------------------------------------------------------
// 6 Ported Magnet Engines (from JAV老司机-新)
// ---------------------------------------------------------------------------

func (a *Aggregator) searchSukebei(ctx context.Context, keyword string) (engineResult, error) {
	base := "https://sukebei.nyaa.si"
	searchURL := base + "/?f=0&c=0_0&q=" + url.QueryEscape(keyword)
	body, finalURL, err := a.fetchHTML(ctx, searchURL, base+"/")
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	var rows []RawItem
	for _, tr := range findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "tr" && (hasClass(n, "default") || hasClass(n, "success"))
	}) {
		tds := childElements(tr, "td")
		if len(tds) < 5 {
			continue
		}
		var title, href, mag string
		for _, link := range findNodes(tds[1], func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
			if hasClass(link, "comments") {
				continue
			}
			title = strings.TrimSpace(getAttr(link, "title"))
			if title == "" {
				title = strings.TrimSpace(nodeText(link))
			}
			href = strings.TrimSpace(getAttr(link, "href"))
			if title != "" {
				break
			}
		}
		for _, link := range findNodes(tds[2], func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
			h := strings.TrimSpace(getAttr(link, "href"))
			if strings.HasPrefix(strings.ToLower(h), "magnet:") {
				mag = h
			}
		}
		if title == "" || mag == "" {
			continue
		}
		rows = append(rows, RawItem{
			Title:   title,
			MagLink: mag,
			Size:    strings.TrimSpace(nodeText(tds[3])),
			Date:    strings.TrimSpace(nodeText(tds[4])),
			Src:     resolveHref(base, href),
		})
	}
	return engineResult{url: finalURL, rows: rows}, nil
}

func (a *Aggregator) searchU3C3(ctx context.Context, keyword string) (engineResult, error) {
	base := "https://www.u3c3.com"
	homeHTML, _, err := a.fetchHTML(ctx, base+"/", base+"/")
	if err != nil {
		return engineResult{url: base}, err
	}
	m := reU3C3Token.FindStringSubmatch(homeHTML)
	if len(m) != 2 || strings.TrimSpace(m[1]) == "" {
		return engineResult{url: base}, errors.New("U3C3 搜索页面 token 提取失败")
	}
	searchURL := fmt.Sprintf("%s/?search2=%s&search=%s", base, url.QueryEscape(m[1]), url.QueryEscape(keyword))
	body, finalURL, err := a.fetchHTML(ctx, searchURL, base+"/")
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	return parseTorrentListTable(body, base, finalURL, keyword, true)
}

func (a *Aggregator) searchU9A9(ctx context.Context, keyword string) (engineResult, error) {
	base := "https://u9a9.com"
	searchURL := base + "/?type=2&search=" + url.QueryEscape(keyword)
	body, finalURL, err := a.fetchHTML(ctx, searchURL, base+"/")
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	return parseTorrentListTable(body, base, finalURL, keyword, true)
}

func parseTorrentListTable(body, base, finalURL, keyword string, strictMatch bool) (engineResult, error) {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	var matchTitle func(string) bool
	if strictMatch {
		matchTitle = compileKeywordMatcher(keyword)
	}
	var rows []RawItem
	for _, tr := range findNodes(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "tr" && (hasClass(n, "default") || hasClass(n, "success"))
	}) {
		tds := childElements(tr, "td")
		if len(tds) < 5 {
			continue
		}
		var title, href, mag string
		for _, link := range findNodes(tds[1], func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
			t := strings.TrimSpace(getAttr(link, "title"))
			if t == "" {
				t = strings.TrimSpace(nodeText(link))
			}
			if t != "" {
				title = t
				href = strings.TrimSpace(getAttr(link, "href"))
				break
			}
		}
		for _, link := range findNodes(tds[2], func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
			h := strings.TrimSpace(getAttr(link, "href"))
			if strings.HasPrefix(strings.ToLower(h), "magnet:") {
				mag = h
				break
			}
		}
		if title == "" || mag == "" {
			continue
		}
		if matchTitle != nil && !matchTitle(title) {
			continue
		}
		rows = append(rows, RawItem{
			Title:   title,
			MagLink: mag,
			Size:    strings.TrimSpace(nodeText(tds[3])),
			Date:    strings.TrimSpace(nodeText(tds[4])),
			Src:     resolveHref(base, href),
		})
	}
	return engineResult{url: finalURL, rows: rows}, nil
}

func (a *Aggregator) searchOMagnet(ctx context.Context, keyword string) (engineResult, error) {
	base := "https://xn--mag-zna.net"
	searchURL := base + "/search?q=" + url.QueryEscape(keyword)
	body, finalURL, err := a.fetchHTML(ctx, searchURL, base+"/")
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return engineResult{url: finalURL}, err
	}
	type candidate struct {
		title string
		size  string
		date  string
		src   string
	}
	var cands []candidate
	for _, tr := range findNodes(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "tr" }) {
		tdTitle := findFirst(tr, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "td" && hasClass(n, "result-title")
		})
		if tdTitle == nil {
			continue
		}
		link := findFirst(tdTitle, func(n *html.Node) bool {
			return n.Type == html.ElementNode && n.Data == "a" && strings.HasPrefix(getAttr(n, "href"), "/!")
		})
		if link == nil {
			continue
		}
		title := strings.TrimSpace(nodeText(link))
		if title == "" {
			continue
		}
		metaWrap := findFirst(tr, func(n *html.Node) bool {
			return n.Type == html.ElementNode && hasClass(n, "result-meta")
		})
		size, date := "", ""
		if metaWrap != nil {
			divs := childElements(metaWrap, "div")
			if len(divs) > 0 {
				size = strings.TrimSpace(nodeText(divs[0]))
			}
			if len(divs) > 1 {
				date = strings.TrimSpace(nodeText(divs[1]))
			}
		}
		cands = append(cands, candidate{
			title: title,
			size:  size,
			date:  date,
			src:   resolveHref(base, getAttr(link, "href")),
		})
		if len(cands) >= maxOMagDetailFetch {
			break
		}
	}
	if len(cands) == 0 {
		return engineResult{url: finalURL, rows: nil}, nil
	}

	sem := make(chan struct{}, 4)
	results := make([]*RawItem, len(cands))
	var failed int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, c := range cands {
		i, c := i, c
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			dHTML, _, dErr := a.fetchHTML(ctx, c.src, searchURL)
			if dErr != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			dDoc, pErr := html.Parse(strings.NewReader(dHTML))
			if pErr != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			mag := ""
			if inp := findFirst(dDoc, func(n *html.Node) bool {
				return n.Type == html.ElementNode && getAttr(n, "id") == "input-magnet"
			}); inp != nil {
				mag = strings.TrimSpace(getAttr(inp, "value"))
			}
			if mag == "" {
				if aTag := findFirst(dDoc, func(n *html.Node) bool {
					return n.Type == html.ElementNode && n.Data == "a" && strings.HasPrefix(strings.ToLower(getAttr(n, "href")), "magnet:")
				}); aTag != nil {
					mag = strings.TrimSpace(getAttr(aTag, "href"))
				}
			}
			if mag == "" {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			files := ""
			if m := reOMagFiles.FindStringSubmatch(dHTML); len(m) == 2 {
				files = m[1] + " 个文件"
			}
			results[i] = &RawItem{
				Title:   c.title,
				MagLink: mag,
				Size:    c.size,
				Date:    c.date,
				Files:   files,
				Src:     c.src,
			}
		}()
	}
	wg.Wait()

	var rows []RawItem
	for _, r := range results {
		if r != nil {
			rows = append(rows, *r)
		}
	}
	if len(rows) == 0 && failed > 0 {
		return engineResult{url: finalURL}, errors.New("ØMagnet 详情读取失败")
	}
	return engineResult{
		url:     finalURL,
		rows:    rows,
		partial: failed > 0,
		warning: fmt.Sprintf("%d 条详情未能读取", failed),
	}, nil
}

// ---------------------------------------------------------------------------
// Minimal HTML tree helpers (golang.org/x/net/html)
// ---------------------------------------------------------------------------

func getAttr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, cls string) bool {
	for _, part := range strings.Fields(getAttr(n, "class")) {
		if part == cls {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func childElements(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && (tag == "" || c.Data == tag) {
			out = append(out, c)
		}
	}
	return out
}

func findNodes(root *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if pred(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

func findFirst(root *html.Node, pred func(*html.Node) bool) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if pred(n) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func resolveHref(base, href string) string {
	h := strings.TrimSpace(href)
	if h == "" {
		return base
	}
	b, err := url.Parse(base)
	if err != nil {
		return base
	}
	rel, err := url.Parse(h)
	if err != nil {
		return base
	}
	resolved := b.ResolveReference(rel)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return base
	}
	return resolved.String()
}
