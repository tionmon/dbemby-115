package emby

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dbemby-115/internal/media"
	"dbemby-115/internal/mttlite"
)

// WorkHints carries optional page-extracted metadata from JavDB as fast fallback/enrichment.
type WorkHints struct {
	Title       string   `json:"title,omitempty"`
	CoverURL    string   `json:"coverUrl,omitempty"`
	ReleaseDate string   `json:"releaseDate,omitempty"`
	Maker       string   `json:"maker,omitempty"`
	Actors      []string `json:"actors,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	TrailerURL  string   `json:"trailerUrl,omitempty"`
}

// ScrapedWork is the normalized metadata payload ready to write to movie.nfo + artwork.
type ScrapedWork struct {
	Code          string
	Provider      string
	ProviderID    string
	Title         string
	OriginalTitle string
	Summary       string
	ReleaseDate   string
	Year          string
	Runtime       int
	Maker         string
	Label         string
	Director      string
	Series        string
	Rating        float64
	Actors        []string
	Genres        []string
	Tags          []string
	Homepage      string
	CoverURL      string
	BigCoverURL   string
	ThumbURL      string
	PreviewImages []string
	TrailerURL    string
	Source        string
}

type nfoMovie struct {
	XMLName       xml.Name      `xml:"movie"`
	Title         string        `xml:"title"`
	OriginalTitle string        `xml:"originaltitle,omitempty"`
	SortTitle     string        `xml:"sorttitle,omitempty"`
	Plot          string        `xml:"plot,omitempty"`
	Outline       string        `xml:"outline,omitempty"`
	Runtime       int           `xml:"runtime,omitempty"`
	Premiered     string        `xml:"premiered,omitempty"`
	ReleaseDate   string        `xml:"releasedate,omitempty"`
	Year          string        `xml:"year,omitempty"`
	Rating        string        `xml:"rating,omitempty"`
	Studio        string        `xml:"studio,omitempty"`
	Maker         string        `xml:"maker,omitempty"`
	Label         string        `xml:"label,omitempty"`
	Director      string        `xml:"director,omitempty"`
	Set           string        `xml:"set,omitempty"`
	Genres        []string      `xml:"genre,omitempty"`
	Tags          []string      `xml:"tag,omitempty"`
	Actors        []nfoActor    `xml:"actor,omitempty"`
	UniqueIDs     []nfoUniqueID `xml:"uniqueid,omitempty"`
	MetaTubeID    string        `xml:"metatubeid,omitempty"`
	Num           string        `xml:"num,omitempty"`
}

type nfoActor struct {
	Name  string `xml:"name"`
	Type  string `xml:"type"`
	Thumb string `xml:"thumb,omitempty"`
}

type nfoUniqueID struct {
	Type    string `xml:"type,attr"`
	Default bool   `xml:"default,attr,omitempty"`
	Value   string `xml:",chardata"`
}

// EnsureBucketDirs pre-creates the 37 single-character bucket folders (0-9, A-Z, _) under
// strmLocalDir once so future ingests never create a brand-new folder directly under /strm
// (which would trigger an Emby root /strm refresh instead of an O(1) single-bucket scan).
func EnsureBucketDirs(strmLocalDir string) error {
	base := strings.TrimSpace(strmLocalDir)
	if base == "" {
		return nil
	}
	clean := filepath.Clean(base)
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return err
	}
	const buckets = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_"
	for i := 0; i < len(buckets); i++ {
		_ = os.MkdirAll(filepath.Join(clean, buckets[i:i+1]), 0o755)
	}
	return nil
}

// LocalWorkDir computes the host filesystem folder `<strmLocalDir>/<FirstLetter>/<CODE>`.
func LocalWorkDir(strmLocalDir, rawCode string) (string, string, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" || strings.Contains(code, "..") || strings.ContainsAny(code, `/\`) {
		return "", "", fmt.Errorf("无效番号: %q", rawCode)
	}
	base := strings.TrimSpace(strmLocalDir)
	if base == "" {
		return "", "", fmt.Errorf("未配置本地 STRM 目录 (strmLocalDir)")
	}
	first := media.FirstLetterForCode(code)
	dir := filepath.Join(filepath.Clean(base), first, code)
	return code, dir, nil
}

// EmbyWorkDir computes the POSIX path seen inside Emby `<strmEmbyPath>/<FirstLetter>/<CODE>`.
func EmbyWorkDir(strmEmbyPath, rawCode string) string {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return ""
	}
	base := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(strmEmbyPath), `\`, "/"), "/")
	if base == "" {
		base = "/strm"
	}
	return path.Join(base, media.FirstLetterForCode(code), code)
}

func writeFileAtomic(dstPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(dstPath)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func renderMovieNFO(w *ScrapedWork) ([]byte, error) {
	title := strings.TrimSpace(w.Title)
	if title == "" {
		title = w.Code
	}
	orig := strings.TrimSpace(w.OriginalTitle)
	if orig == "" {
		orig = title
	}
	relDate := strings.TrimSpace(w.ReleaseDate)
	if len(relDate) >= 10 && strings.Contains(relDate, "T") {
		relDate = relDate[:10]
	}
	year := strings.TrimSpace(w.Year)
	if year == "" && len(relDate) >= 4 {
		year = relDate[:4]
	}

	doc := nfoMovie{
		Title:         title,
		OriginalTitle: orig,
		SortTitle:     w.Code,
		Plot:          strings.TrimSpace(w.Summary),
		Outline:       strings.TrimSpace(w.Summary),
		Runtime:       w.Runtime,
		Premiered:     relDate,
		ReleaseDate:   relDate,
		Year:          year,
		Studio:        strings.TrimSpace(w.Maker),
		Maker:         strings.TrimSpace(w.Maker),
		Label:         strings.TrimSpace(w.Label),
		Director:      strings.TrimSpace(w.Director),
		Set:           strings.TrimSpace(w.Series),
		Genres:        dedupStrings(w.Genres),
		Tags:          dedupStrings(append(append([]string(nil), w.Tags...), w.Series)),
		Num:           w.Code,
	}
	if w.Rating > 0 {
		doc.Rating = strconv.FormatFloat(w.Rating, 'f', 1, 64)
	}
	for _, a := range dedupStrings(w.Actors) {
		doc.Actors = append(doc.Actors, nfoActor{Name: a, Type: "Actor"})
	}
	if w.Provider != "" && w.ProviderID != "" {
		mtID := w.Provider + ":" + w.ProviderID
		doc.MetaTubeID = mtID
		doc.UniqueIDs = append(doc.UniqueIDs, nfoUniqueID{
			Type:    "metatube",
			Default: true,
			Value:   mtID,
		})
	} else {
		doc.UniqueIDs = append(doc.UniqueIDs, nfoUniqueID{
			Type:    "javcode",
			Default: true,
			Value:   w.Code,
		})
	}

	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="utf-8" standalone="yes"?>` + "\n")
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

var (
	reStandardJAVCode = regexp.MustCompile(`^[A-Z]{2,6}-\d{2,5}$`)
	reNumericMGSPrefix = regexp.MustCompile(`^\d{3}[A-Z]{2,6}-\d{2,5}$`)
	reUncensoredDate   = regexp.MustCompile(`^\d{6}[-_]\d{2,3}$`)
)

// fastProviderForCode picks the highest-hit-rate MetaTube provider for an immediate
// single-provider fast query (~250ms instead of waiting ~2.3s for all slow providers).
// Callers transparently fall back to full multi-provider search on any miss.
func fastProviderForCode(code string, disabled []string) string {
	up := strings.ToUpper(strings.TrimSpace(code))
	if up == "" {
		return ""
	}
	disabledSet := make(map[string]bool, len(disabled))
	for _, p := range disabled {
		disabledSet[strings.ToUpper(strings.TrimSpace(p))] = true
	}
	pick := func(p string) string {
		if disabledSet[strings.ToUpper(p)] {
			return ""
		}
		return p
	}
	if strings.HasPrefix(up, "FC2") {
		return pick("FC2")
	}
	if reUncensoredDate.MatchString(up) ||
		strings.HasPrefix(up, "CARIB") ||
		strings.HasPrefix(up, "1PONDO") ||
		strings.HasPrefix(up, "HEYZO") ||
		strings.HasPrefix(up, "10MUSUME") ||
		strings.HasPrefix(up, "PACO") ||
		strings.HasPrefix(up, "TOKYO-HOT") ||
		strings.HasPrefix(up, "HEYDOUGA") {
		return ""
	}
	if reNumericMGSPrefix.MatchString(up) || strings.HasPrefix(up, "SIRO-") {
		return pick("MGS")
	}
	if reStandardJAVCode.MatchString(up) {
		return pick("FANZA")
	}
	return ""
}

func (s *Service) scrapeWorkMetadata(ctx context.Context, code string, hints *WorkHints) *ScrapedWork {
	work := &ScrapedWork{
		Code:   code,
		Title:  code,
		Source: "fallback",
	}

	// 1. Primary source: integrated MTT-Lite (MetaTube + cleaner + translations + substitutions + cross-source stills)
	if s.mtt != nil && s.mtt.MetaTube() != nil && !s.mtt.MetaTube().IsCircuitOpen() {
		mtCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
		rt := s.mtt.Settings()
		parsed := mttlite.ParsePath(code+".mp4", mttlite.CleanerConfig{
			Words:   rt.CleanerWords,
			Regexes: rt.CleanerRegexes,
		})
		var hits []mttlite.MovieSearchResult
		var err error
		if fastProv := fastProviderForCode(code, rt.DisabledProviders); fastProv != "" {
			fastCtx, fastCancel := context.WithTimeout(mtCtx, 4*time.Second)
			hits, err = s.mtt.MetaTube().SearchMovieWithFallbackFiltered(fastCtx, parsed, code, "", fastProv, rt.DisabledProviders)
			fastCancel()
		}
		if len(hits) == 0 {
			hits, err = s.mtt.MetaTube().SearchMovieWithFallbackFiltered(mtCtx, parsed, code, "", "", rt.DisabledProviders)
		}
		if err == nil && len(hits) > 0 {
			hits = mttlite.FilterAndSortSearchHits(hits, rt)
			if len(hits) > 0 {
				top := hits[0]
				if info, iErr := s.mtt.MetaTube().GetMovieInfo(mtCtx, top.Provider, top.ID, true); iErr == nil && info != nil {
					work.Provider = info.Provider
					work.ProviderID = info.ID
					work.Actors = mttlite.CleanActors(info.Actors)
					if len(rt.ActorSubstitutions) > 0 {
						work.Actors = applySubstMap(work.Actors, rt.ActorSubstitutions)
					}
					cleanTitle := mttlite.CleanTitle(info.Title, code, work.Actors)
					work.OriginalTitle = cleanTitle
					work.Title = cleanTitle
					work.Summary = strings.TrimSpace(info.Summary)
					work.ReleaseDate = strings.TrimSpace(info.ReleaseDate)
					work.Runtime = info.Runtime
					work.Maker = strings.TrimSpace(info.Maker)
					work.Label = strings.TrimSpace(info.Label)
					work.Director = strings.TrimSpace(info.Director)
					work.Series = strings.TrimSpace(info.Series)
					work.Rating = info.Score
					work.Homepage = strings.TrimSpace(info.Homepage)
					work.CoverURL = strings.TrimSpace(info.CoverURL)
					work.BigCoverURL = strings.TrimSpace(info.BigCoverURL)
					work.ThumbURL = strings.TrimSpace(info.ThumbURL)
					work.Genres = append([]string(nil), info.Genres...)
					if len(rt.GenreSubstitutions) > 0 {
						work.Genres = applySubstMap(work.Genres, rt.GenreSubstitutions)
					}
					for _, u := range info.PreviewImages {
						if !mttlite.IsPlaceholderImageURL(u) {
							work.PreviewImages = append(work.PreviewImages, u)
						}
					}
					work.Source = "mtt:" + info.Provider

					// Parallel enrichment: cross-source stills (if empty) + MTT auto-translate (if enabled) + trailer resolve
					var wg sync.WaitGroup
					var extraStills []string
					var trTitle, trSummary, signedTr string
					if len(work.PreviewImages) == 0 && len(hits) > 1 {
						wg.Add(1)
						go func() {
							defer wg.Done()
							for _, h := range hits[1:] {
								if strings.EqualFold(h.Provider, info.Provider) && h.ID == info.ID {
									continue
								}
								if alt, aErr := s.mtt.MetaTube().GetMovieInfo(mtCtx, h.Provider, h.ID, true); aErr == nil && alt != nil {
									for _, u := range alt.PreviewImages {
										if !mttlite.IsPlaceholderImageURL(u) {
											extraStills = append(extraStills, u)
										}
									}
									if len(extraStills) > 0 {
										return
									}
								}
							}
						}()
					}
					if rt.TranslateEnabled {
						toLang := rt.TranslateTargetLang
						if toLang == "" {
							toLang = "zh-CN"
						}
						if rt.TranslateTitle && work.Title != "" {
							origT := work.Title
							wg.Add(1)
							go func() {
								defer wg.Done()
								if tr, _, tErr := s.mtt.MetaTube().Translate(mtCtx, origT, "auto", toLang, rt, false); tErr == nil && strings.TrimSpace(tr) != "" {
									trTitle = strings.TrimSpace(tr)
								}
							}()
						}
						if rt.TranslateSummary && work.Summary != "" {
							origS := work.Summary
							wg.Add(1)
							go func() {
								defer wg.Done()
								if tr, _, tErr := s.mtt.MetaTube().Translate(mtCtx, origS, "auto", toLang, rt, false); tErr == nil && strings.TrimSpace(tr) != "" {
									trSummary = strings.TrimSpace(tr)
								}
							}()
						}
					}
					if s.mtt.Trailers() != nil {
						// 0ms fast-path: GetMovieInfo already reports PreviewVideoURL/HLSURL, and
						// BuildDynamicSTRMURL signs a dynamic proxy URL resolved on playback —
						// avoiding 1~9s of redundant upstream trailer HEAD/probing during ingest!
						if strings.TrimSpace(info.PreviewVideoURL) != "" || strings.TrimSpace(info.PreviewVideoHLSURL) != "" {
							pubBase := s.effectiveMTTBaseURL()
							signedTr = s.mtt.Trailers().BuildDynamicSTRMURL(pubBase, code, info.Provider, info.ID)
						} else if hints == nil || strings.TrimSpace(hints.TrailerURL) == "" {
							wg.Add(1)
							go func() {
								defer wg.Done()
								trCtx, trCancel := context.WithTimeout(mtCtx, 3500*time.Millisecond)
								defer trCancel()
								if cands, tErr := s.mtt.Trailers().Resolve(trCtx, code, info.Provider, info.ID, nil); tErr == nil && len(cands) > 0 {
									best := cands[0]
									pubBase := s.effectiveMTTBaseURL()
									signedTr = s.mtt.Trailers().BuildDynamicSTRMURL(pubBase, code, best.Provider, best.ID)
								}
							}()
						}
					}
					wg.Wait()

					if len(extraStills) > 0 {
						work.PreviewImages = append(work.PreviewImages, extraStills...)
					}
					if trTitle != "" {
						work.Title = trTitle
					}
					if trSummary != "" {
						work.Summary = trSummary
					}
					if strings.TrimSpace(rt.TitleTemplate) != "" {
						tmpInfo := *info
						tmpInfo.Number = code
						tmpInfo.Title = work.Title
						tmpInfo.Actors = work.Actors
						if rendered := mttlite.RenderTitleTemplate(rt.TitleTemplate, &tmpInfo); rendered != "" {
							work.Title = rendered
						}
					}
					if signedTr != "" {
						work.TrailerURL = signedTr
					}
				}
			}
		}
		cancel()
	}

	// 2. Fallback to local work_metadata & built-in DMM GraphQL if MTT did not find metadata
	if work.Source == "fallback" && s.mediaStore != nil {
		if wm, ok := s.mediaStore.GetWorkMetadata(code); ok && (wm.Title != "" || wm.TitleZh != "") {
			work.OriginalTitle = strings.TrimSpace(wm.Title)
			if strings.TrimSpace(wm.TitleZh) != "" {
				work.Title = strings.TrimSpace(wm.TitleZh)
			} else {
				work.Title = work.OriginalTitle
			}
			work.CoverURL = strings.TrimSpace(wm.CoverURL)
			work.ThumbURL = strings.TrimSpace(wm.ThumbURL)
			work.ReleaseDate = strings.TrimSpace(wm.ReleaseDate)
			work.Maker = strings.TrimSpace(wm.Maker)
			work.Actors = append([]string(nil), wm.Actors...)
			work.Genres = append([]string(nil), wm.Tags...)
			work.Source = "local"
		}
	}
	if work.Source == "fallback" && s.trailer != nil {
		dmmCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if dmm, err := s.trailer.FetchDMMMetadata(dmmCtx, code); err == nil && dmm != nil {
			work.OriginalTitle = strings.TrimSpace(dmm.Title)
			work.Title = work.OriginalTitle
			work.CoverURL = strings.TrimSpace(dmm.CoverURL)
			work.ThumbURL = strings.TrimSpace(dmm.ThumbURL)
			work.ReleaseDate = strings.TrimSpace(dmm.ReleaseDate)
			work.Maker = strings.TrimSpace(dmm.Maker)
			work.Actors = append([]string(nil), dmm.Actors...)
			work.Genres = append([]string(nil), dmm.Genres...)
			work.Source = "dmm"
		}
		cancel()
	}

	// 3. Merge JavDB detail-page hints for any missing fields
	if hints != nil {
		if (work.Title == "" || work.Title == code) && strings.TrimSpace(hints.Title) != "" {
			work.Title = strings.TrimSpace(hints.Title)
			if work.OriginalTitle == "" {
				work.OriginalTitle = work.Title
			}
			if work.Source == "fallback" {
				work.Source = "javdb"
			}
		}
		if work.CoverURL == "" && strings.TrimSpace(hints.CoverURL) != "" {
			work.CoverURL = strings.TrimSpace(hints.CoverURL)
		}
		if work.ReleaseDate == "" && strings.TrimSpace(hints.ReleaseDate) != "" {
			work.ReleaseDate = strings.TrimSpace(hints.ReleaseDate)
		}
		if work.Maker == "" && strings.TrimSpace(hints.Maker) != "" {
			work.Maker = strings.TrimSpace(hints.Maker)
		}
		if len(work.Actors) == 0 && len(hints.Actors) > 0 {
			work.Actors = append([]string(nil), hints.Actors...)
		}
		if len(work.Genres) == 0 && len(hints.Tags) > 0 {
			work.Genres = append([]string(nil), hints.Tags...)
		}
		if work.TrailerURL == "" && strings.TrimSpace(hints.TrailerURL) != "" {
			work.TrailerURL = strings.TrimSpace(hints.TrailerURL)
		}
	}

	// 4. Resolve DMM trailer URL if MTT trailer wasn't resolved yet
	if work.TrailerURL == "" && s.trailer != nil {
		trCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		playBase := s.effectivePlayBaseURL()
		if res, err := s.trailer.Resolve(trCtx, code, playBase, false); err == nil && res != nil {
			if strings.TrimSpace(res.URL) != "" {
				work.TrailerURL = strings.TrimSpace(res.URL)
			} else if strings.TrimSpace(res.RawURL) != "" {
				work.TrailerURL = strings.TrimSpace(res.RawURL)
			}
		}
		cancel()
	}

	if len(work.ReleaseDate) >= 10 && strings.Contains(work.ReleaseDate, "T") {
		work.ReleaseDate = work.ReleaseDate[:10]
	}
	if len(work.ReleaseDate) >= 4 {
		work.Year = work.ReleaseDate[:4]
	}
	return work
}

func applySubstMap(list []string, subs map[string]string) []string {
	if len(list) == 0 || len(subs) == 0 {
		return list
	}
	out := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for _, it := range list {
		v := strings.TrimSpace(it)
		if v == "" {
			continue
		}
		if rep, ok := subs[v]; ok {
			v = strings.TrimSpace(rep)
			if v == "" {
				continue
			}
		}
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

func inferImageReferer(rawURL, fallback string) string {
	if clean := strings.TrimSpace(fallback); clean != "" {
		return clean
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	switch {
	case strings.Contains(host, "jdbstatic.com") || strings.Contains(host, "javdb"):
		return "https://javdb.com/"
	case strings.Contains(host, "javbus"):
		return "https://www.javbus.com/"
	case strings.Contains(host, "dmm.co.jp"):
		return "https://www.dmm.co.jp/"
	case strings.Contains(host, "mgstage.com"):
		return "https://www.mgstage.com/"
	default:
		return ""
	}
}

func (s *Service) downloadSafeImage(ctx context.Context, imgHC *http.Client, rawURL, referer string, minW, minH int) ([]byte, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return nil, fmt.Errorf("empty image url")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	if effRef := inferImageReferer(u, referer); effRef != "" {
		req.Header.Set("Referer", effRef)
	}
	resp, err := imgHC.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("image HTTP %d", resp.StatusCode)
	}
	const maxBytes = 12 * 1024 * 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw) > maxBytes {
		return nil, fmt.Errorf("invalid image size %d", len(raw))
	}
	if _, err := mttlite.InspectImage(raw, minW, minH); err != nil {
		return nil, err
	}
	return raw, nil
}

// normalizePosterForEmby guarantees a crisp portrait poster matching Emby's 2:3 Movie Primary slot.
// - Already 2:3-ish portrait (0.58 <= w/h <= 0.78): untouched raw bytes (zero re-encoding loss).
// - Full JAV DVD jacket (w/h >= 1.32, e.g. 2184x1468 or 800x538): right-aligned 2:3 crop (front cover only).
// - Square or 4:3 cover (0.78 < w/h < 1.32, e.g. FC2/digital/VR): center-horizontal 2:3 crop.
// - Ultra-tall banner (w/h < 0.58): top-biased 2:3 vertical crop so faces near the top stay intact.
func normalizePosterForEmby(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return raw
	}
	ratio := float64(cfg.Width) / float64(cfg.Height)
	if ratio >= 0.58 && ratio <= 0.78 {
		return raw
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return raw
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return raw
	}
	var crop image.Rectangle
	const targetRatio = 2.0 / 3.0
	if ratio >= 1.32 {
		// Classic JAV DVD full jacket: right side is the front cover.
		tw := int(math.Round(float64(h) * targetRatio))
		if tw > w {
			tw = w
		}
		crop = image.Rect(b.Max.X-tw, b.Min.Y, b.Max.X, b.Max.Y)
	} else if ratio > 0.78 {
		// Square / 4:3 cover: center-crop horizontally to 2:3.
		tw := int(math.Round(float64(h) * targetRatio))
		if tw > w {
			tw = w
		}
		x0 := b.Min.X + (w-tw)/2
		crop = image.Rect(x0, b.Min.Y, x0+tw, b.Max.Y)
	} else {
		// Ultra-tall banner: top-biased 2:3 crop.
		th := int(math.Round(float64(w) / targetRatio))
		if th > h {
			th = h
		}
		y0 := b.Min.Y + (h-th)/5
		crop = image.Rect(b.Min.X, y0, b.Max.X, y0+th)
	}
	dst := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
	draw.Draw(dst, dst.Bounds(), img, crop.Min, draw.Src)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 92}); err != nil || out.Len() == 0 {
		return raw
	}
	return out.Bytes()
}

func imageDimensions(raw []byte) (int, int) {
	if meta, err := mttlite.InspectImage(raw, 0, 0); err == nil && meta.Width > 0 && meta.Height > 0 {
		return meta.Width, meta.Height
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// writeWorkAssets writes movie.nfo, trailers/trailer.strm, poster.jpg, fanart.jpg, and backdrop1..N.jpg concurrently.
func (s *Service) writeWorkAssets(ctx context.Context, cfg Config, work *ScrapedWork, localDir string, forceOverwrite bool) (wroteTrailer bool, wroteImages int, err error) {
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return false, 0, fmt.Errorf("创建 Emby STRM 目录失败: %w", err)
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	setErr := func(e error) {
		if e == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		mu.Unlock()
	}

	// 1. Write movie.nfo
	if cfg.WriteNFO {
		nfoPath := filepath.Join(localDir, "movie.nfo")
		if forceOverwrite || !fileExistsNonEmpty(nfoPath) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				raw, e := renderMovieNFO(work)
				if e != nil {
					setErr(e)
					return
				}
				if e := writeFileAtomic(nfoPath, raw, 0o644); e != nil {
					setErr(e)
				}
			}()
		}
	}

	// 2. Write trailers/trailer.strm
	if cfg.WriteTrailer && strings.TrimSpace(work.TrailerURL) != "" {
		trPath := filepath.Join(localDir, "trailers", "trailer.strm")
		if forceOverwrite || !fileExistsNonEmpty(trPath) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if e := writeFileAtomic(trPath, []byte(strings.TrimSpace(work.TrailerURL)+"\n"), 0o644); e != nil {
					setErr(e)
					return
				}
				mu.Lock()
				wroteTrailer = true
				mu.Unlock()
			}()
		} else {
			wroteTrailer = true
		}
	}

	// 3. Download & write fanart.jpg (+ zero-cost thumb.jpg), poster.jpg (2:3 Emby-normalized), and backdrop1..N.jpg concurrently
	if cfg.WriteArtwork {
		proxyURL := ""
		var mtRT *mttlite.RuntimeSettings
		if s.mtt != nil {
			mtRT = s.mtt.Settings()
			proxyURL = strings.TrimSpace(mtRT.ProxyURL)
		}
		// Fallback to configured standard forward proxy in trailer settings when MTT-Lite proxy is blank.
		if proxyURL == "" && s.trailer != nil {
			tn := s.trailer.NetworkConfig()
			if cand := strings.TrimSpace(tn.ProxyURL); cand != "" && strings.TrimSpace(tn.ProxyToken) == "" {
				if pu, pErr := url.Parse(cand); pErr == nil && pu != nil && (pu.Path == "" || pu.Path == "/") {
					switch strings.ToLower(pu.Scheme) {
					case "http", "https", "socks5", "socks5h":
						proxyURL = cand
					}
				}
			}
		}
		imgHC := s.getPooledImageClient(proxyURL)

		// Shared fanart bytes channel so poster fallback reuses the downloaded cover with ZERO extra round-trip,
		// and HD widescreen stills can upgrade tiny/square fanart (e.g. 300x300 amateur covers).
		fanartDone := make(chan struct{})
		var (
			fanartMu       sync.Mutex
			fanartRaw      []byte
			fanartNeedsHD  bool
			fanartUpgraded bool
		)

		// Fanart (direct download first for ~0.25s speed; fall back to MetaTube backdrop only if direct fails)
		fanartPath := filepath.Join(localDir, "fanart.jpg")
		thumbPath := filepath.Join(localDir, "thumb.jpg")
		needFanart := forceOverwrite || !fileExistsNonEmpty(fanartPath) || !fileExistsNonEmpty(thumbPath)
		if needFanart {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer close(fanartDone)
				var raw []byte
				for _, u := range []string{work.BigCoverURL, work.CoverURL, work.ThumbURL} {
					if b, e := s.downloadSafeImage(ctx, imgHC, u, work.Homepage, 160, 100); e == nil {
						raw = b
						break
					}
				}
				if len(raw) == 0 && s.mtt != nil && s.mtt.MetaTube() != nil && work.Provider != "" && work.ProviderID != "" {
					mtCtx, mtCancel := context.WithTimeout(ctx, 3*time.Second)
					if b, _, e := s.mtt.MetaTube().FetchImageBytes(mtCtx, "backdrop", work.Provider, work.ProviderID, nil); e == nil && len(b) > 0 {
						raw = b
					}
					mtCancel()
				}
				if len(raw) > 0 {
					fw, fh := imageDimensions(raw)
					weak := fw < 480 || fh <= 0 || float64(fw)/float64(fh) < 1.15
					fanartMu.Lock()
					fanartRaw = raw
					fanartNeedsHD = weak
					fanartMu.Unlock()
					if writeFileAtomic(fanartPath, raw, 0o644) == nil {
						mu.Lock()
						wroteImages++
						mu.Unlock()
					}
					if forceOverwrite || !fileExistsNonEmpty(thumbPath) {
						_ = writeFileAtomic(thumbPath, raw, 0o644)
					}
				} else {
					fanartMu.Lock()
					fanartNeedsHD = true
					fanartMu.Unlock()
				}
			}()
		} else {
			close(fanartDone)
		}

		// Poster (prefer MetaTube face-aware 2:3 crop with tight 3s timeout; fall back to zero-network local 2:3 crop!)
		posterPath := filepath.Join(localDir, "poster.jpg")
		if forceOverwrite || !fileExistsNonEmpty(posterPath) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var raw []byte
				if s.mtt != nil && s.mtt.MetaTube() != nil && work.Provider != "" && work.ProviderID != "" {
					q := url.Values{}
					if mtRT != nil && mtRT.ImageOverrideEnabled {
						if mtRT.ImagePrimaryRatio > 0 {
							q.Set("ratio", strconv.FormatFloat(mtRT.ImagePrimaryRatio, 'f', -1, 64))
						}
						if mtRT.ImagePrimaryPos >= 0 {
							q.Set("pos", strconv.FormatFloat(mtRT.ImagePrimaryPos, 'f', -1, 64))
						}
						if mtRT.ImageAutoCrop {
							q.Set("auto", "true")
						}
						if mtRT.ImageQuality >= 10 && mtRT.ImageQuality <= 100 {
							q.Set("quality", strconv.Itoa(mtRT.ImageQuality))
						}
					} else {
						// Explicit Emby 2:3 Movie Primary defaults with face-aware auto crop.
						q.Set("ratio", "0.667")
						q.Set("auto", "true")
						q.Set("pos", "1")
						q.Set("quality", "92")
					}
					mtCtx, mtCancel := context.WithTimeout(ctx, 3*time.Second)
					if b, _, e := s.mtt.MetaTube().FetchImageBytes(mtCtx, "primary", work.Provider, work.ProviderID, q); e == nil && len(b) > 0 {
						raw = b
					}
					mtCancel()
				}
				if len(raw) == 0 {
					// Reuse already-fetched fanart cover bytes first (0ms extra network), or fetch directly if needed.
					select {
					case <-fanartDone:
					case <-ctx.Done():
					}
					fanartMu.Lock()
					if len(fanartRaw) > 0 {
						raw = fanartRaw
					}
					fanartMu.Unlock()
				}
				if len(raw) == 0 {
					for _, u := range []string{work.BigCoverURL, work.CoverURL, work.ThumbURL} {
						if b, e := s.downloadSafeImage(ctx, imgHC, u, work.Homepage, 80, 80); e == nil {
							raw = b
							break
						}
					}
				}
				if len(raw) > 0 {
					raw = normalizePosterForEmby(raw)
					if writeFileAtomic(posterPath, raw, 0o644) == nil {
						mu.Lock()
						wroteImages++
						mu.Unlock()
					}
				}
			}()
		}

		// HD Backdrops (stills) in bounded concurrency of 6 (1 single wave over pooled keep-alive!)
		maxBD := cfg.MaxBackdrops
		if maxBD > 0 && len(work.PreviewImages) > 0 {
			limit := len(work.PreviewImages)
			if limit > maxBD {
				limit = maxBD
			}
			stills := work.PreviewImages[:limit]
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem := make(chan struct{}, 6)
				var bdWg sync.WaitGroup
				var seenMu sync.Mutex
				seenSHA := make(map[string]struct{}, limit)
				for idx, u := range stills {
					bdPath := filepath.Join(localDir, fmt.Sprintf("backdrop%d.jpg", idx+1))
					if !forceOverwrite && fileExistsNonEmpty(bdPath) {
						continue
					}
					bdWg.Add(1)
					go func(targetPath, imgURL string) {
						defer bdWg.Done()
						select {
						case sem <- struct{}{}:
							defer func() { <-sem }()
						case <-ctx.Done():
							return
						}
						raw, e := s.downloadSafeImage(ctx, imgHC, imgURL, work.Homepage, 300, 160)
						if e != nil {
							return
						}
						sum := sha256.Sum256(raw)
						h := hex.EncodeToString(sum[:])
						seenMu.Lock()
						if _, dup := seenSHA[h]; dup {
							seenMu.Unlock()
							return
						}
						seenSHA[h] = struct{}{}
						seenMu.Unlock()
						if writeFileAtomic(targetPath, raw, 0o644) == nil {
							mu.Lock()
							wroteImages++
							mu.Unlock()
						}
						// If primary fanart was square or low-res (e.g. 300x300 amateur cover), promote the first crisp HD widescreen still!
						if needFanart {
							sw, sh := imageDimensions(raw)
							if sw >= 640 && sh > 0 && float64(sw)/float64(sh) >= 1.3 {
								select {
								case <-fanartDone:
								case <-ctx.Done():
									return
								}
								fanartMu.Lock()
								doUpgrade := fanartNeedsHD && !fanartUpgraded
								if doUpgrade {
									fanartUpgraded = true
								}
								fanartMu.Unlock()
								if doUpgrade {
									_ = writeFileAtomic(fanartPath, raw, 0o644)
									_ = writeFileAtomic(thumbPath, raw, 0o644)
								}
							}
						}
					}(bdPath, u)
				}
				bdWg.Wait()
			}()
		}
	}

	wg.Wait()
	return wroteTrailer, wroteImages, firstErr
}

// WriteSTRMFiles writes single (<CODE>.strm) or stacked multi-part (<CODE>-cd1.strm, <CODE>-cd2.strm...) files atomically.
func WriteSTRMFiles(strmLocalDir, rawCode string, items []media.Item, playBaseURL string) (localDir string, writtenNames []string, err error) {
	if len(items) == 0 {
		return "", nil, fmt.Errorf("缺少 115 视频索引记录，无法生成 STRM")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(playBaseURL), "/")
	if baseURL == "" {
		return "", nil, fmt.Errorf("缺少 .strm 播放基址 (playBaseUrl)")
	}
	code, dir, err := LocalWorkDir(strmLocalDir, rawCode)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, fmt.Errorf("创建 STRM 目录失败: %w", err)
	}

	sorted := append([]media.Item(nil), items...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].PartIndex != sorted[j].PartIndex {
			return sorted[i].PartIndex < sorted[j].PartIndex
		}
		return sorted[i].FileName < sorted[j].FileName
	})

	multi := len(sorted) > 1
	writtenSet := make(map[string]struct{}, len(sorted))
	for i, it := range sorted {
		var name string
		if !multi {
			name = code + ".strm"
		} else {
			part := it.PartIndex
			if part <= 0 {
				part = i + 1
			}
			for {
				cand := fmt.Sprintf("%s-cd%d.strm", code, part)
				if _, exists := writtenSet[strings.ToLower(cand)]; !exists {
					name = cand
					break
				}
				part++
			}
		}
		fileName := strings.TrimSpace(it.FileName)
		if fileName == "" {
			fileName = code + ".mp4"
		}
		playURL := fmt.Sprintf("%s/p/%s/%s", baseURL, url.PathEscape(it.PickCode), url.PathEscape(fileName))
		dstPath := filepath.Join(dir, name)
		wantBytes := []byte(playURL + "\n")
		if existing, rErr := os.ReadFile(dstPath); rErr != nil || !bytes.Equal(existing, wantBytes) {
			if err := writeFileAtomic(dstPath, wantBytes, 0o644); err != nil {
				return dir, writtenNames, fmt.Errorf("写入 %s 失败: %w", name, err)
			}
		}
		writtenNames = append(writtenNames, name)
		writtenSet[strings.ToLower(name)] = struct{}{}
	}

	// Clean up stale root .strm files belonging to a different part count (never touch trailers/).
	if entries, readErr := os.ReadDir(dir); readErr == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			nm := ent.Name()
			low := strings.ToLower(nm)
			if strings.HasSuffix(low, ".strm") && !strings.HasSuffix(low, "-trailer.strm") {
				if _, keep := writtenSet[low]; !keep {
					_ = os.Remove(filepath.Join(dir, nm))
				}
			}
		}
	}

	return dir, writtenNames, nil
}

func fileExistsNonEmpty(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Size() > 0
}
