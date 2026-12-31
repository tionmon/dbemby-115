package trailer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"dbemby-115/internal/media"
)

var (
	reDMMPathCID   = regexp.MustCompile(`(?i)/(?:cid|id)=([a-z0-9_]{4,32})`)
	reDMMPlainCID  = regexp.MustCompile(`(?i)^[a-z0-9_]{4,32}$`)
	reDMMContentID = regexp.MustCompile(`(?i)(?:cid|id)=([a-z0-9_]{4,32})`)
)

// ExtractDMMContentID parses a FANZA/DMM detail URL or raw content_id into a clean lowercase content_id.
func ExtractDMMContentID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if reDMMPlainCID.MatchString(s) && !strings.Contains(s, "http") {
		return strings.ToLower(s)
	}
	if u, err := url.Parse(s); err == nil {
		for _, k := range []string{"id", "cid"} {
			if v := strings.TrimSpace(u.Query().Get(k)); v != "" && reDMMPlainCID.MatchString(v) {
				return strings.ToLower(v)
			}
		}
		if m := reDMMPathCID.FindStringSubmatch(u.Path); len(m) == 2 {
			return strings.ToLower(m[1])
		}
	}
	if m := reDMMContentID.FindStringSubmatch(s); len(m) == 2 {
		return strings.ToLower(m[1])
	}
	return ""
}

const fanzaMetaFields = `
	id
	makerContentId
	contentType
	title
	makerReleasedAt
	deliveryStartDate
	duration
	packageImage { largeUrl mediumUrl }
	actresses { name }
	genres { name }
	maker { name }
	series { name }
	sample2DMovie { highestMovieUrl }
	sampleVRMovie { highestMovieUrl }
`

// DMMWorkMeta holds structured metadata fetched directly from FANZA/DMM GraphQL.
type DMMWorkMeta struct {
	Code        string
	ContentID   string
	Title       string
	CoverURL    string
	ThumbURL    string
	ReleaseDate string
	DurationSec int
	Maker       string
	Series      string
	Actors      []string
	Genres      []string
	IsVR        bool
}

type fanzaMetaDetail struct {
	ID                string `json:"id"`
	MakerContentID    string `json:"makerContentId"`
	ContentType       string `json:"contentType"`
	Title             string `json:"title"`
	MakerReleasedAt   string `json:"makerReleasedAt"`
	DeliveryStartDate string `json:"deliveryStartDate"`
	Duration          int    `json:"duration"`
	PackageImage      *struct {
		LargeURL  string `json:"largeUrl"`
		MediumURL string `json:"mediumUrl"`
	} `json:"packageImage"`
	Actresses []struct {
		Name string `json:"name"`
	} `json:"actresses"`
	Genres []struct {
		Name string `json:"name"`
	} `json:"genres"`
	Maker *struct {
		Name string `json:"name"`
	} `json:"maker"`
	Series *struct {
		Name string `json:"name"`
	} `json:"series"`
	Sample2DMovie *struct {
		HighestMovieURL string `json:"highestMovieUrl"`
	} `json:"sample2DMovie"`
	SampleVRMovie *struct {
		HighestMovieURL string `json:"highestMovieUrl"`
	} `json:"sampleVRMovie"`
}

func (d *fanzaMetaDetail) toBasic() *fanzaDetail {
	if d == nil {
		return nil
	}
	return &fanzaDetail{
		ID:             d.ID,
		MakerContentID: d.MakerContentID,
		ContentType:    d.ContentType,
	}
}

func (r *Resolver) fetchMetaDetailsBatch(ctx context.Context, ids []string, net NetworkConfig) ([]*fanzaMetaDetail, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var varDefs, fields []string
	vars := make(map[string]any, len(ids))
	for i, id := range ids {
		varDefs = append(varDefs, fmt.Sprintf("$id%d: ID!", i))
		fields = append(fields, fmt.Sprintf("c%d: ppvContent(id: $id%d) { %s }", i, i, fanzaMetaFields))
		vars[fmt.Sprintf("id%d", i)] = id
	}
	query := fmt.Sprintf("query BatchMeta(%s) { %s }", strings.Join(varDefs, ", "), strings.Join(fields, "\n"))
	data, err := r.postGraphQL(ctx, query, vars, net)
	if err != nil {
		return nil, err
	}
	out := make([]*fanzaMetaDetail, 0, len(ids))
	for i := range ids {
		raw, ok := data[fmt.Sprintf("c%d", i)]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var det fanzaMetaDetail
		if err := json.Unmarshal(raw, &det); err == nil && det.ID != "" {
			out = append(out, &det)
		}
	}
	return out, nil
}

func normalizeISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

// FetchDMMMetadata resolves cover direct URLs, title, actresses, genres (tags), maker, series, duration and release date
// via FANZA GraphQL using our existing 3-layer prefix learning pipeline, also warming trailer_items as a bonus!
func (r *Resolver) FetchDMMMetadata(ctx context.Context, rawCode string) (*DMMWorkMeta, error) {
	norm := media.NormalizeCode(rawCode)
	if norm == "" {
		return nil, fmt.Errorf("无效番号: %q", rawCode)
	}
	series, rawNum, numInt, err := splitCode(norm)
	if err != nil {
		return nil, err
	}
	net := r.NetworkConfig()

	var cachedCID string
	var knownPref *media.TrailerPrefix
	if r.store != nil {
		if item, ok := r.store.GetTrailerItem(norm); ok && item.ContentID != "" {
			cachedCID = item.ContentID
		}
		if p, ok := r.store.GetTrailerPrefix(series); ok {
			knownPref = &p
		}
	}

	pickMatch := func(list []*fanzaMetaDetail) *fanzaMetaDetail {
		for _, det := range list {
			if det != nil && isMatchingFanzaContent(det.toBasic(), norm, series, numInt) {
				return det
			}
		}
		return nil
	}

	checked := make(map[string]struct{})
	directIDs := buildDirectContentIDs(series, rawNum, numInt, cachedCID, knownPref)
	for _, id := range directIDs {
		checked[strings.ToLower(id)] = struct{}{}
	}

	var hit *fanzaMetaDetail
	if len(directIDs) > 0 {
		if list, err := r.fetchMetaDetailsBatch(ctx, directIDs, net); err == nil {
			hit = pickMatch(list)
		}
	}

	if hit == nil {
		words := []string{
			fmt.Sprintf("%s %d", series, numInt),
			fmt.Sprintf("%s-%s", series, rawNum),
			fmt.Sprintf("%s %05d", series, numInt),
		}
		if searched, err := r.searchCandidatesBatch(ctx, words, net); err == nil {
			var candIDs []string
			for _, id := range searched {
				low := strings.ToLower(id)
				if _, seen := checked[low]; seen {
					continue
				}
				checked[low] = struct{}{}
				candIDs = append(candIDs, id)
				if len(candIDs) >= 16 {
					break
				}
			}
			if len(candIDs) > 0 {
				if list, err := r.fetchMetaDetailsBatch(ctx, candIDs, net); err == nil {
					hit = pickMatch(list)
				}
			}
		}
	}

	if hit == nil {
		return nil, fmt.Errorf("未在 DMM 找到 %s 的作品元数据", norm)
	}

	isVR := strings.EqualFold(strings.TrimSpace(hit.ContentType), "VR") || media.DetectIsVR(norm, hit.ID)

	// Bonus: persist learned content_id, prefix & warm trailer URL so trailer clicks become instant!
	if r.store != nil {
		videoURL := ""
		exp := int64(0)
		if hit.SampleVRMovie != nil && strings.TrimSpace(hit.SampleVRMovie.HighestMovieURL) != "" {
			videoURL = strings.TrimSpace(hit.SampleVRMovie.HighestMovieURL)
			exp = time.Now().Add(r.hotTTL).Unix()
			isVR = true
		} else if hit.Sample2DMovie != nil && strings.TrimSpace(hit.Sample2DMovie.HighestMovieURL) != "" {
			videoURL = strings.TrimSpace(hit.Sample2DMovie.HighestMovieURL)
			exp = time.Now().Add(r.hotTTL).Unix()
		}
		_ = r.store.UpsertTrailerItem(media.TrailerItem{
			Code:         norm,
			ContentID:    hit.ID,
			ContentType:  hit.ContentType,
			IsVR:         isVR,
			VideoURL:     videoURL,
			URLExpiresAt: exp,
		})
		r.InvalidateCode(norm)
		if pref, pad, ok := extractLearnedPrefix(series, hit.ID); ok {
			_ = r.store.UpsertTrailerPrefix(media.TrailerPrefix{
				Series: series,
				Prefix: pref,
				Pad:    pad,
				Source: "learned",
			})
		}
	}

	out := &DMMWorkMeta{
		Code:        norm,
		ContentID:   hit.ID,
		Title:       strings.TrimSpace(hit.Title),
		ReleaseDate: normalizeISODate(hit.MakerReleasedAt),
		DurationSec: hit.Duration,
		IsVR:        isVR,
	}
	if out.ReleaseDate == "" {
		out.ReleaseDate = normalizeISODate(hit.DeliveryStartDate)
	}
	if hit.PackageImage != nil {
		out.CoverURL = strings.TrimSpace(hit.PackageImage.LargeURL)
		out.ThumbURL = strings.TrimSpace(hit.PackageImage.MediumURL)
	}
	if out.CoverURL == "" && hit.ID != "" {
		out.CoverURL = fmt.Sprintf("https://pics.dmm.co.jp/digital/video/%s/%spl.jpg", hit.ID, hit.ID)
	}
	if hit.Maker != nil {
		out.Maker = strings.TrimSpace(hit.Maker.Name)
	}
	if hit.Series != nil {
		out.Series = strings.TrimSpace(hit.Series.Name)
	}
	for _, a := range hit.Actresses {
		if n := strings.TrimSpace(a.Name); n != "" {
			out.Actors = append(out.Actors, n)
		}
	}
	for _, g := range hit.Genres {
		if n := strings.TrimSpace(g.Name); n != "" {
			out.Genres = append(out.Genres, n)
		}
	}
	return out, nil
}

// FetchDMMMetadataByContentID fetches DMM metadata directly using a user-specified DMM URL or content_id,
// bypassing code-matching heuristics and binding the result directly to rawCode.
func (r *Resolver) FetchDMMMetadataByContentID(ctx context.Context, rawCode, rawDMM string) (*DMMWorkMeta, error) {
	norm := media.NormalizeCode(rawCode)
	if norm == "" {
		return nil, fmt.Errorf("无效番号: %q", rawCode)
	}
	cid := ExtractDMMContentID(rawDMM)
	if cid == "" {
		return nil, fmt.Errorf("无法从输入中解析有效的 DMM 链接或 content_id: %q", rawDMM)
	}
	net := r.NetworkConfig()
	list, err := r.fetchMetaDetailsBatch(ctx, []string{cid}, net)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || list[0] == nil {
		return nil, fmt.Errorf("DMM 未找到 content_id=%s 对应的作品（请检查链接是否正确）", cid)
	}
	hit := list[0]
	isVR := strings.EqualFold(strings.TrimSpace(hit.ContentType), "VR") || media.DetectIsVR(norm, hit.ID)

	if r.store != nil {
		videoURL := ""
		exp := int64(0)
		if hit.SampleVRMovie != nil && strings.TrimSpace(hit.SampleVRMovie.HighestMovieURL) != "" {
			videoURL = strings.TrimSpace(hit.SampleVRMovie.HighestMovieURL)
			exp = time.Now().Add(r.hotTTL).Unix()
			isVR = true
		} else if hit.Sample2DMovie != nil && strings.TrimSpace(hit.Sample2DMovie.HighestMovieURL) != "" {
			videoURL = strings.TrimSpace(hit.Sample2DMovie.HighestMovieURL)
			exp = time.Now().Add(r.hotTTL).Unix()
		}
		_ = r.store.UpsertTrailerItem(media.TrailerItem{
			Code:         norm,
			ContentID:    hit.ID,
			ContentType:  hit.ContentType,
			IsVR:         isVR,
			VideoURL:     videoURL,
			URLExpiresAt: exp,
		})
		r.InvalidateCode(norm)
		if series, _, _, sErr := splitCode(norm); sErr == nil {
			if pref, pad, ok := extractLearnedPrefix(series, hit.ID); ok {
				_ = r.store.UpsertTrailerPrefix(media.TrailerPrefix{
					Series: series,
					Prefix: pref,
					Pad:    pad,
					Source: "learned",
				})
			}
		}
	}

	out := &DMMWorkMeta{
		Code:        norm,
		ContentID:   hit.ID,
		Title:       strings.TrimSpace(hit.Title),
		ReleaseDate: normalizeISODate(hit.MakerReleasedAt),
		DurationSec: hit.Duration,
		IsVR:        isVR,
	}
	if out.ReleaseDate == "" {
		out.ReleaseDate = normalizeISODate(hit.DeliveryStartDate)
	}
	if hit.PackageImage != nil {
		out.CoverURL = strings.TrimSpace(hit.PackageImage.LargeURL)
		out.ThumbURL = strings.TrimSpace(hit.PackageImage.MediumURL)
	}
	if out.CoverURL == "" && hit.ID != "" {
		out.CoverURL = fmt.Sprintf("https://pics.dmm.co.jp/digital/video/%s/%spl.jpg", hit.ID, hit.ID)
	}
	if hit.Maker != nil {
		out.Maker = strings.TrimSpace(hit.Maker.Name)
	}
	if hit.Series != nil {
		out.Series = strings.TrimSpace(hit.Series.Name)
	}
	for _, a := range hit.Actresses {
		if n := strings.TrimSpace(a.Name); n != "" {
			out.Actors = append(out.Actors, n)
		}
	}
	for _, g := range hit.Genres {
		if n := strings.TrimSpace(g.Name); n != "" {
			out.Genres = append(out.Genres, n)
		}
	}
	return out, nil
}
