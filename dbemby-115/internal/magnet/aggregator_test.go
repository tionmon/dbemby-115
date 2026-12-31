package magnet

import (
	"context"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func htmlResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"text/html; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestHashOfAndParsers(t *testing.T) {
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	rawBytes, _ := hex.DecodeString(hexHash)
	b32Hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(rawBytes)

	if got := HashOf("magnet:?xt=urn:btih:" + strings.ToUpper(hexHash) + "&dn=JUR-963"); got != hexHash {
		t.Fatalf("hex HashOf got %q want %q", got, hexHash)
	}
	if got := HashOf("magnet:?xt=urn:btih:" + b32Hash + "&dn=JUR-963"); got != hexHash {
		t.Fatalf("base32 HashOf got %q want %q", got, hexHash)
	}
	ed2k := "ed2k://|file|JUR-963.mp4|4294967296|ABCDEF0123456789ABCDEF0123456789|/"
	if got := HashOf(ed2k); got != "ed2k:abcdef0123456789abcdef0123456789" {
		t.Fatalf("ed2k HashOf got %q", got)
	}
	if got := HashOf("https://example.com"); got != "" {
		t.Fatalf("expected empty hash for http URL, got %q", got)
	}

	if got := ParseSize("4.50 GB"); got != 4831838208 {
		t.Fatalf("ParseSize GB got %d", got)
	}
	if got := ParseSize("1,200 MB"); got != 1258291200 {
		t.Fatalf("ParseSize MB got %d", got)
	}
	if got := ParseDate("2026-05-24"); got == 0 {
		t.Fatalf("ParseDate returned 0")
	}
	if !TitleMatchesKeyword("[44x.me] JUR-0963-C.mp4", "JUR-963") {
		t.Fatal("expected JUR-0963 to match JUR-963")
	}
	if TitleMatchesKeyword("JUR-9630-C.mp4", "JUR-963") {
		t.Fatal("JUR-9630 must NOT match JUR-963")
	}
}

func TestAggregator_MultiSiteDedupAndCache(t *testing.T) {
	sharedHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rawBytes, _ := hex.DecodeString(sharedHash)
	sharedB32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(rawBytes)
	u3Hash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	skHash := "cccccccccccccccccccccccccccccccccccccccc"

	var hits atomic.Int32
	agg := NewAggregator()
	agg.cli = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			host := r.URL.Host
			switch {
			case strings.Contains(host, "sukebei.nyaa.si"):
				return htmlResp(200, fmt.Sprintf(`<table><tr class="default">
					<td>cat</td>
					<td><a href="/view/1" title="JUR-963-C.mp4">JUR-963-C.mp4</a></td>
					<td><a href="magnet:?xt=urn:btih:%s">mag</a></td>
					<td>4.20 GiB</td>
					<td>2026-05-24 12:00</td>
				</tr></table>`, sharedHash)), nil
			case strings.Contains(host, "u3c3.com") && r.URL.RawQuery == "":
				return htmlResp(200, `<script>var nmefafej = "tok999";</script>`), nil
			case strings.Contains(host, "u3c3.com"):
				// Returns same torrent via base32 hash (must deduplicate!) + unique LTX torrent
				return htmlResp(200, fmt.Sprintf(`<table>
					<tr class="default"><td>cat</td><td><a href="/t/1">JUR-963-C 4K</a></td><td><a href="magnet:?xt=urn:btih:%s">m</a></td><td>4.50 GB</td><td>2026-05-25</td></tr>
					<tr class="success"><td>cat</td><td><a href="/t/2">JUR-963-LTX.mp4</a></td><td><a href="magnet:?xt=urn:btih:%s">m</a></td><td>3.10 GB</td><td>2026-05-24</td></tr>
					<tr class="default"><td>cat</td><td><a href="/t/3">UNRELATED-001.mp4</a></td><td><a href="magnet:?xt=urn:btih:dddddddddddddddddddddddddddddddddddddddd">m</a></td><td>9.00 GB</td><td>2026-05-24</td></tr>
				</table>`, sharedB32, u3Hash)), nil
			case strings.Contains(host, "u9a9.com"):
				return htmlResp(200, fmt.Sprintf(`<table>
					<tr class="default"><td>cat</td><td><a href="/t/9">JUR-963 中文字幕版</a></td><td><a href="magnet:?xt=urn:btih:%s">m</a></td><td>5.10 GB</td><td>2026-05-26</td></tr>
				</table>`, skHash)), nil
			case strings.Contains(host, "xn--mag-zna.net") && strings.HasPrefix(r.URL.Path, "/search"):
				return htmlResp(200, `<table></table>`), nil
			default:
				return htmlResp(404, "not found"), nil
			}
		}),
	}

	res := agg.Search(context.Background(), "JUR-963", false, nil)
	if !res.OK || res.Keyword != "JUR-963" {
		t.Fatalf("unexpected search result: %+v", res)
	}
	if res.Stats.TotalSites != 4 || res.Stats.FailedSites != 0 {
		t.Fatalf("expected 4 stable sites with 0 failures, got %+v", res.Stats)
	}
	// Shared hash (sukebei+u3c3 merged), u3c3 LTX, u9a9 = 3 unique items (unrelated filtered out)
	if res.Stats.UniqueTotal != 3 || res.Stats.MergedTotal != 1 {
		t.Fatalf("expected 3 unique (1 merged), got %+v items=%+v", res.Stats, res.Items)
	}
	// LTX sorts first!
	if !res.Items[0].IsLTX || res.Items[0].Hash != u3Hash {
		t.Fatalf("expected LTX item first, got %+v", res.Items[0])
	}
	var mergedItem *AggregatedItem
	for i := range res.Items {
		if res.Items[i].Hash == sharedHash {
			mergedItem = &res.Items[i]
		}
	}
	if mergedItem == nil || mergedItem.SourceCount != 2 {
		t.Fatalf("expected shared hash merged across 2 sources, got %+v", mergedItem)
	}

	// Second call hits cache for all 4 stable sites
	callsBefore := hits.Load()
	res2 := agg.Search(context.Background(), "JUR-963", false, []string{"sukebei", "u3c3", "u9a9"})
	if !res2.Cached || hits.Load() != callsBefore {
		t.Fatalf("expected cached response with 0 extra HTTP hits, cached=%v delta=%d", res2.Cached, hits.Load()-callsBefore)
	}
}
