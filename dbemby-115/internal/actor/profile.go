package actor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/media"
)

const (
	profileCacheTTL = 7 * 24 * time.Hour
	missingCacheTTL = 12 * time.Hour
	browserUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// Profile holds an actress encyclopedia profile fetched from AVBase and cached in SQLite.
type Profile struct {
	Name         string `json:"name"`
	Found        bool   `json:"found"`
	Birthday     string `json:"birthday,omitempty"`
	Age          int    `json:"age,omitempty"`
	Birthplace   string `json:"birthplace,omitempty"`
	Height       string `json:"height,omitempty"`
	Measurements string `json:"measurements,omitempty"`
	BloodType    string `json:"bloodType,omitempty"`
	Hobby        string `json:"hobby,omitempty"`
	Avatar       string `json:"avatar,omitempty"`
	SourceURL    string `json:"sourceUrl,omitempty"`
	Cached       bool   `json:"cached,omitempty"`
}

type ramEntry struct {
	profile   Profile
	expiresAt time.Time
}

// Service fetches and caches actress encyclopedia profiles from AVBase.
type Service struct {
	store *media.Store
	cli   *http.Client
	mu    sync.RWMutex
	ram   map[string]ramEntry
	sf    singleflight.Group
}

// NewService constructs an AVBase actor profile service backed by SQLite + RAM cache.
func NewService(store *media.Store) *Service {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.MaxIdleConns = 24
	tr.MaxIdleConnsPerHost = 8
	tr.IdleConnTimeout = 60 * time.Second
	tr.ResponseHeaderTimeout = 10 * time.Second
	tr.ForceAttemptHTTP2 = true
	return &Service{
		store: store,
		cli: &http.Client{
			Timeout:   12 * time.Second,
			Transport: tr,
		},
		ram: make(map[string]ramEntry),
	}
}

var (
	reAvatarDMM = regexp.MustCompile(`https://pics\.dmm\.co\.jp/mono/actjpgs/[^"'\s<>]+`)
	reBirthday  = regexp.MustCompile(`(\d{4})[-/.年](\d{1,2})[-/.月](\d{1,2})`)
)

// CalculateAge computes full years of age on refDate (or today if refDate is zero).
func CalculateAge(birthday string, ref time.Time) int {
	m := reBirthday.FindStringSubmatch(birthday)
	if len(m) != 4 {
		return 0
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	if y < 1950 || mo < 1 || mo > 12 || d < 1 || d > 31 {
		return 0
	}
	if ref.IsZero() {
		ref = time.Now()
	}
	age := ref.Year() - y
	if int(ref.Month()) < mo || (int(ref.Month()) == mo && ref.Day() < d) {
		age--
	}
	if age < 14 || age > 99 {
		return 0
	}
	return age
}

func (s *Service) readCache(name string) (*Profile, bool) {
	now := time.Now()
	s.mu.RLock()
	if ent, ok := s.ram[name]; ok && ent.expiresAt.After(now) {
		s.mu.RUnlock()
		p := ent.profile
		p.Cached = true
		if p.Birthday != "" {
			p.Age = CalculateAge(p.Birthday, now)
		}
		return &p, true
	}
	s.mu.RUnlock()

	if s.store != nil {
		if raw, updatedUnix, ok := s.store.GetActorProfile(name); ok {
			var p Profile
			if json.Unmarshal([]byte(raw), &p) == nil {
				ttl := profileCacheTTL
				if !p.Found {
					ttl = missingCacheTTL
				}
				exp := time.Unix(updatedUnix, 0).Add(ttl)
				if exp.After(now) {
					if p.Birthday != "" {
						p.Age = CalculateAge(p.Birthday, now)
					}
					s.writeRAM(name, p, exp)
					p.Cached = true
					return &p, true
				}
			}
		}
	}
	return nil, false
}

func (s *Service) writeRAM(name string, p Profile, exp time.Time) {
	s.mu.Lock()
	if len(s.ram) >= 800 {
		now := time.Now()
		for k, ent := range s.ram {
			if !ent.expiresAt.After(now) {
				delete(s.ram, k)
			}
		}
		if len(s.ram) >= 800 {
			evict := len(s.ram) - 800 + 80
			for k := range s.ram {
				delete(s.ram, k)
				evict--
				if evict <= 0 {
					break
				}
			}
		}
	}
	s.ram[name] = ramEntry{profile: p, expiresAt: exp}
	s.mu.Unlock()
}

func (s *Service) saveCache(name string, p Profile) {
	ttl := profileCacheTTL
	if !p.Found {
		ttl = missingCacheTTL
	}
	p.Cached = false
	s.writeRAM(name, p, time.Now().Add(ttl))
	if s.store != nil {
		if b, err := json.Marshal(p); err == nil {
			_ = s.store.SaveActorProfile(name, string(b))
		}
	}
}

// GetCachedProfile returns a cached actress profile from RAM (or SQLite warming RAM) without making any network call.
func (s *Service) GetCachedProfile(rawName string) (Profile, bool) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return Profile{}, false
	}
	if hit, ok := s.readCache(name); ok && hit != nil {
		return *hit, true
	}
	return Profile{}, false
}

// Lookup fetches one actress profile (cache-first, singleflight-deduped, responsive to caller ctx cancel).
func (s *Service) Lookup(ctx context.Context, rawName string, force bool) Profile {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return Profile{}
	}
	if !force {
		if hit, ok := s.readCache(name); ok {
			return *hit
		}
	}

	ch := s.sf.DoChan("actor:"+name, func() (any, error) {
		// Detach from first caller ctx so shared singleflight waiters are not cascade-aborted.
		fCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		prof, cacheable := s.fetchAVBase(fCtx, name)
		if cacheable {
			s.saveCache(name, prof)
		}
		return prof, nil
	})
	select {
	case <-ctx.Done():
		return Profile{Name: name}
	case res := <-ch:
		p, _ := res.Val.(Profile)
		return p
	}
}

// LookupBatch looks up up to 12 actress names concurrently.
func (s *Service) LookupBatch(ctx context.Context, names []string) map[string]Profile {
	out := make(map[string]Profile)
	var unique []string
	seen := make(map[string]struct{})
	for _, raw := range names {
		n := strings.TrimSpace(raw)
		if n == "" {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		unique = append(unique, n)
		if len(unique) >= 12 {
			break
		}
	}
	if len(unique) == 0 {
		return out
	}
	sem := make(chan struct{}, 4)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range unique {
		name := name
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			p := s.Lookup(ctx, name, false)
			mu.Lock()
			out[name] = p
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func (s *Service) fetchPage(ctx context.Context, targetURL string) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ja,zh-CN;q=0.9,en;q=0.8")
	resp, err := s.cli.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	return string(b), resp.StatusCode, err
}

func (s *Service) fetchAVBase(ctx context.Context, name string) (Profile, bool) {
	directURL := "https://www.avbase.net/talents/" + url.PathEscape(name)
	body, status, err := s.fetchPage(ctx, directURL)
	if err == nil && status == http.StatusOK {
		if p := parseAVBaseTalentHTML(name, directURL, body); p.Found {
			return p, true
		}
	}
	directDefinitive := err == nil && (status == http.StatusOK || status == http.StatusNotFound)

	// Fallback: query AVBase talent search in case JavDB uses Traditional Chinese / alias
	searchURL := "https://www.avbase.net/talents?q=" + url.QueryEscape(name)
	sBody, sStatus, sErr := s.fetchPage(ctx, searchURL)
	searchDefinitive := sErr == nil && (sStatus == http.StatusOK || sStatus == http.StatusNotFound)
	if sErr == nil && sStatus == http.StatusOK {
		if nextPath := extractFirstAVBaseTalentHref(sBody); nextPath != "" {
			resolvedURL := "https://www.avbase.net" + nextPath
			if resolvedURL != directURL {
				if body2, st2, err2 := s.fetchPage(ctx, resolvedURL); err2 == nil && st2 == http.StatusOK {
					if p := parseAVBaseTalentHTML(name, resolvedURL, body2); p.Found {
						return p, true
					}
				} else {
					searchDefinitive = false
				}
			}
		}
	}
	// Only negative-cache (12h) when upstream definitively responded (200/404), never on timeout/5xx/cancellation.
	return Profile{Name: name, Found: false}, directDefinitive && searchDefinitive
}

func extractFirstAVBaseTalentHref(rawHTML string) string {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return ""
	}
	var found string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != "" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			for _, a := range n.Attr {
				if a.Key == "href" && strings.HasPrefix(a.Val, "/talents/") && !strings.Contains(a.Val, "?") {
					found = a.Val
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return found
}

func parseAVBaseTalentHTML(queryName, pageURL, rawHTML string) Profile {
	prof := Profile{Name: queryName, SourceURL: pageURL}
	if m := reAvatarDMM.FindString(rawHTML); m != "" && !strings.Contains(strings.ToLower(m), "nowprinting") {
		prof.Avatar = m
	}

	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return prof
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "div" {
			spans := directChildElements(n, "span")
			if len(spans) == 2 {
				k := strings.TrimSpace(extractNodeText(spans[0]))
				v := strings.TrimSpace(extractNodeText(spans[1]))
				if k != "" && v != "" && v != "-" && v != "不明" {
					switch k {
					case "生年月日":
						prof.Birthday = normalizeBirthday(v)
						prof.Age = CalculateAge(prof.Birthday, time.Now())
					case "出身地":
						prof.Birthplace = v
					case "身長":
						prof.Height = strings.ReplaceAll(v, "  ", " ")
					case "サイズ", "スリーサイズ":
						prof.Measurements = v
					case "血液型":
						prof.BloodType = v
					case "趣味", "趣味・特技":
						prof.Hobby = v
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	prof.Found = prof.Birthday != "" || prof.Height != "" || prof.Measurements != "" || prof.Birthplace != "" || prof.Avatar != ""
	return prof
}

func normalizeBirthday(raw string) string {
	if m := reBirthday.FindStringSubmatch(raw); len(m) == 4 {
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		return fmt.Sprintf("%s-%02d-%02d", m[1], mo, d)
	}
	return strings.TrimSpace(raw)
}

func directChildElements(n *html.Node, tag string) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == tag {
			out = append(out, c)
		}
	}
	return out
}

func extractNodeText(n *html.Node) string {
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
	return strings.Join(strings.Fields(b.String()), " ")
}
