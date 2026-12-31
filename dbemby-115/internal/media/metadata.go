package media

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// WorkMetadata stores merged DMM + JavDB metadata (direct image URLs only; zero image bytes saved locally).
type WorkMetadata struct {
	Code        string   `json:"code"`
	ContentID   string   `json:"contentId,omitempty"`
	Title       string   `json:"title,omitempty"`
	TitleZh     string   `json:"titleZh,omitempty"`
	CoverURL    string   `json:"coverUrl,omitempty"`
	ThumbURL    string   `json:"thumbUrl,omitempty"`
	ReleaseDate string   `json:"releaseDate,omitempty"`
	DurationSec int      `json:"durationSec,omitempty"`
	Maker       string   `json:"maker,omitempty"`
	Series      string   `json:"series,omitempty"`
	Actors      []string `json:"actors"`
	DMMTags     []string `json:"dmmTags,omitempty"`
	JavDBTags   []string `json:"javdbTags,omitempty"`
	Tags        []string `json:"tags"`
	JavDBID     string   `json:"javdbId,omitempty"`
	IsVR        bool     `json:"isVr,omitempty"`
	Sources     string   `json:"sources,omitempty"`
	UpdatedAt   int64    `json:"updatedAt,omitempty"`
}

// WorkMetadataPatch is used to merge partial metadata from DMM or JavDB without clobbering the other source.
type WorkMetadataPatch struct {
	Source      string // "dmm" | "javdb"
	Code        string
	ContentID   string
	Title       string
	TitleZh     string
	CoverURL    string
	ThumbURL    string
	ReleaseDate string
	DurationSec int
	Maker       string
	Series      string
	Actors      []string
	Tags        []string
	JavDBID     string
	IsVR        bool
}

var (
	reActorParenAlias = regexp.MustCompile(`[（(][^）)]+[）)]`)
	reMultiSpace      = regexp.MustCompile(`\s+`)
)

// CleanActorName strips parenthetical reading/former-name suffixes like "みなみ羽琉（みなと羽琉）" -> "みなみ羽琉".
func CleanActorName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	cleaned := strings.TrimSpace(reActorParenAlias.ReplaceAllString(s, ""))
	if cleaned != "" {
		s = cleaned
	}
	return reMultiSpace.ReplaceAllString(s, " ")
}

// dmmNoiseTags filters out DMM storefront/platform housekeeping tags that carry no content meaning.
var dmmNoiseTags = map[string]bool{
	"独占配信":     true,
	"配信専用":     true,
	"ハイビジョン":   true,
	"サンプル動画":   true,
	"割引":       true,
	"キャンペーン":   true,
	"DMM限定":    true,
	"FANZA限定":  true,
	"アウトレット":   true,
	"高画質":      true,
	"HD":       true,
	"デジモ":      true,
	"4K配信":     false,
}

// dmmGenreZhMap translates common Japanese DMM/FANZA genres into clean Simplified Chinese tags
// so DMM tags and JavDB Chinese tags merge naturally without duplicates.
var dmmGenreZhMap = map[string]string{
	"単体作品":         "单体作品",
	"巨乳":           "巨乳",
	"爆乳":           "爆乳",
	"美乳":           "美乳",
	"貧乳・微乳":        "贫乳/微乳",
	"美少女":          "美少女",
	"美女":           "美女",
	"美脚":           "美腿",
	"美尻":           "美臀",
	"巨尻":           "巨臀",
	"スレンダー":        "苗条",
	"長身":           "高挑",
	"ミニ系":          "娇小",
	"色白":           "白皙",
	"パイパン":         "白虎",
	"中出し":          "中出",
	"顔射":           "颜射",
	"口内射精":         "口爆",
	"ごっくん":         "吞精",
	"潮吹き":          "潮吹",
	"騎乗位":          "骑乘位",
	"バック":          "后入",
	"フェラ":          "口交",
	"パイズリ":         "乳交",
	"手コキ":          "手交",
	"足コキ":          "足交",
	"クンニ":          "舔阴",
	"シックスナイン":      "69",
	"3P・4P":        "3P/4P",
	"乱交":           "群交",
	"痴女":           "痴女",
	"淫乱・ハード系":      "淫乱",
	"寝取り・寝取られ・NTR": "NTR",
	"NTR":          "NTR",
	"人妻・主婦":        "人妻",
	"人妻":           "人妻",
	"熟女":           "熟女",
	"お姉さん":         "姐姐",
	"義母":           "义母",
	"女上司":          "女上司",
	"OL":           "OL",
	"女教師":          "女教师",
	"女子校生":         "女学生",
	"女子大生":         "女大学生",
	"制服":           "制服",
	"セーラー服":        "水手服",
	"ナース":          "护士",
	"メイド":          "女仆",
	"コスプレ":         "Cosplay",
	"パンスト・タイツ":     "丝袜",
	"ニーソックス":       "过膝袜",
	"ランジェリー":       "情趣内衣",
	"水着":           "泳装",
	"競泳・スクール水着":    "死库水",
	"メガネ":          "眼镜",
	"浴衣":           "浴衣",
	"和服・喪服":        "和服",
	"エステ":          "按摩",
	"マッサージ":        "按摩",
	"温泉":           "温泉",
	"不倫":           "出轨",
	"ドラマ":          "剧情",
	"主観":           "主观视角",
	"ハメ撮り":         "自拍/第一视角",
	"ドキュメンタリー":     "纪录片",
	"デビュー作品":       "出道作",
	"ベスト・総集編":      "精选合集",
	"4時間以上作品":      "4小时以上",
	"VR専用":         "VR",
	"8KVR":         "8K VR",
	"ハイクオリティVR":    "高清VR",
	"長尺VR":         "长篇VR",
	"近親相姦":         "家庭伦理",
	"拘束":           "拘束",
	"SM":           "SM",
	"M男":           "M男",
	"調教":           "调教",
	"イラマチオ":        "深喉",
	"辱め":           "凌辱",
	"露出":           "露出",
	"羞恥":           "羞耻",
	"妄想":           "妄想",
	"企画":           "企划",
	"ナンパ":          "搭讪",
	"素人":           "素人",
	"カップル":         "情侣",
	"同棲":           "同居",
	"汗だく":          "大汗淋漓",
	"オイル":          "精油",
	"ローション":        "润滑油",
	"バイブ":          "震动棒",
	"電マ":           "电击棒",
	"おもちゃ":         "玩具",
	"指マン":          "指交",
	"乳首責め":         "玩弄乳头",
	"キス・接吻":        "深吻",
	"レズ":           "百合",
	"アナル":          "后庭",
	"逆ナン":          "倒追",
	"筆おろし":         "破处",
	"童貞":           "童贞",
	"キャバ嬢・風俗嬢":     "风俗娘",
	"ソープ":          "泡泡浴",
	"デリヘル":         "上门服务",
	"アイドル・芸能人":     "偶像/艺人",
	"現役女子大生":       "现役女大学生",
	"アスリート":        "运动系",
	"スポーツ":         "运动系",
	"ギャル":          "辣妹",
	"黒ギャル":         "黑皮辣妹",
	"地味":           "素朴",
	"清楚":           "清纯",
	"純情":           "纯情",
	"姉":            "姐姐",
	"妹":            "妹妹",
	"幼なじみ":         "青梅竹马",
	"家庭教師":         "家庭教师",
	"部活・マネージャー":    "社团经理",
	"秘書":           "秘书",
	"CA・スチュワーデス":   "空姐",
	"バニーガール":       "兔女郎",
	"チャイナドレス":      "旗袍",
	"体操服・ブルマ":      "体操服",
	"巨乳フェチ":        "巨乳控",
	"脚フェチ":         "美腿控",
	"尻フェチ":         "美臀控",
	"着エロ":          "着衣诱惑",
	"着衣":           "着衣",
	"4K":           "4K",
	"お母さん":         "母亲",
	"姉・妹":          "姐妹",
	"淫語":           "淫语",
	"罵倒":           "骂倒",
	"アクメ・オーガズム":    "高潮",
	"ヘルス・ソープ":      "泡泡浴/风俗",
	"ローション・オイル":    "精油/润滑",
	"職業色々":         "职业",
	"マッサージ・リフレ":    "按摩",
	"盗撮・のぞき":       "偷拍",
	"中出し・放尿":       "中出",
	"熟女・人妻":        "人妻熟女",
	"不倫・浮気":        "出轨",
	"女医":           "女医生",
	"ボディコン":        "包臀裙",
	"尻コキ":          "臀交",
	"素股":           "素股",
	"電マ・バイブ":       "玩具",
}

// tradToSimpTag normalizes common JavDB Traditional Chinese tags so they deduplicate cleanly with DMM tags.
var tradToSimpTag = map[string]string{
	"單體作品": "单体作品",
	"中出":   "中出",
	"顏射":   "颜射",
	"騎乘位":  "骑乘位",
	"潮吹":   "潮吹",
	"癡女":   "痴女",
	"熟女":   "熟女",
	"人妻":   "人妻",
	"女教師":  "女教师",
	"女學生":  "女学生",
	"女大學生": "女大学生",
	"美腿":   "美腿",
	"美尻":   "美臀",
	"巨尻":   "巨臀",
	"絲襪":   "丝袜",
	"褲襪":   "丝袜",
	"過膝襪":  "过膝袜",
	"眼鏡":   "眼镜",
	"泳裝":   "泳装",
	"護士":   "护士",
	"女僕":   "女仆",
	"劇情":   "剧情",
	"出軌":   "出轨",
	"寢取":   "NTR",
	"綠帽":   "NTR",
	"精選":   "精选合集",
	"合集":   "精选合集",
	"出道作":  "出道作",
	"紀錄片":  "纪录片",
	"主觀視角": "主观视角",
	"調教":   "调教",
	"拘束":   "拘束",
	"凌辱":   "凌辱",
	"羞恥":   "羞耻",
	"搭訕":   "搭讪",
	"情侶":   "情侣",
	"深喉":   "深喉",
	"吞精":   "吞精",
	"口爆":   "口爆",
	"口交":   "口交",
	"乳交":   "乳交",
	"手交":   "手交",
	"足交":   "足交",
	"貧乳":   "贫乳/微乳",
	"微乳":   "贫乳/微乳",
	"苗條":   "苗条",
	"高挑":   "高挑",
	"嬌小":   "娇小",
	"後入":   "后入",
	"風俗娘":  "风俗娘",
	"泡泡浴":  "泡泡浴",
	"辣妹":   "辣妹",
	"清純":   "清纯",
	"兔女郎":  "兔女郎",
	"體操服":  "体操服",
	"旗袍":   "旗袍",
	"空姐":   "空姐",
	"溫泉":   "温泉",
	"無碼流出": "无码流出",
	"中文字幕": "中文字幕",
	"高清":   "",
	"高畫質":  "",
	"數碼馬賽克": "",
}

// NormalizeDMMTag maps a DMM Japanese genre to a clean Chinese tag (or empty if filtered noise).
func NormalizeDMMTag(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" || dmmNoiseTags[t] {
		return ""
	}
	if zh, ok := dmmGenreZhMap[t]; ok {
		return zh
	}
	return t
}

// NormalizeJavDBTag normalizes a JavDB Chinese tag for clean deduplication.
func NormalizeJavDBTag(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	if simp, ok := tradToSimpTag[t]; ok {
		return simp
	}
	return t
}

func mergeStringSlices(lists ...[]string) []string {
	out := make([]string, 0, 16)
	seen := make(map[string]struct{})
	for _, list := range lists {
		for _, raw := range list {
			item := strings.TrimSpace(raw)
			if item == "" {
				continue
			}
			key := strings.ToLower(item)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}

func parseJSONStrings(raw string) []string {
	var out []string
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func encodeJSONStrings(list []string) string {
	if list == nil {
		list = []string{}
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func mergeSourcesTag(cur, add string) string {
	parts := make([]string, 0, 2)
	seen := make(map[string]bool)
	for _, s := range append(strings.Split(cur, "+"), add) {
		c := strings.ToLower(strings.TrimSpace(s))
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		parts = append(parts, c)
	}
	return strings.Join(parts, "+")
}

func cloneWorkMetadata(m WorkMetadata) WorkMetadata {
	if len(m.Actors) > 0 {
		cp := make([]string, len(m.Actors))
		copy(cp, m.Actors)
		m.Actors = cp
	} else {
		m.Actors = []string{}
	}
	if len(m.DMMTags) > 0 {
		cp := make([]string, len(m.DMMTags))
		copy(cp, m.DMMTags)
		m.DMMTags = cp
	}
	if len(m.JavDBTags) > 0 {
		cp := make([]string, len(m.JavDBTags))
		copy(cp, m.JavDBTags)
		m.JavDBTags = cp
	}
	if len(m.Tags) > 0 {
		cp := make([]string, len(m.Tags))
		copy(cp, m.Tags)
		m.Tags = cp
	} else {
		m.Tags = []string{}
	}
	return m
}

func (s *Store) refreshMetadataCacheFromDB() {
	rows, err := s.ReadDB().Query(`
		SELECT code, content_id, title, title_zh, cover_url, thumb_url, release_date,
		       duration_sec, maker, series, actors_json, dmm_tags_json, javdb_tags_json,
		       tags_json, javdb_id, is_vr, sources, updated_at
		FROM work_metadata
	`)
	if err != nil {
		return
	}
	defer rows.Close()
	next := make(map[string]WorkMetadata)
	for rows.Next() {
		var (
			m                                        WorkMetadata
			actorsJSON, dmmJSON, javdbJSON, tagsJSON string
			isVR                                     int
		)
		if err := rows.Scan(
			&m.Code, &m.ContentID, &m.Title, &m.TitleZh, &m.CoverURL, &m.ThumbURL, &m.ReleaseDate,
			&m.DurationSec, &m.Maker, &m.Series, &actorsJSON, &dmmJSON, &javdbJSON,
			&tagsJSON, &m.JavDBID, &isVR, &m.Sources, &m.UpdatedAt,
		); err == nil {
			m.Actors = parseJSONStrings(actorsJSON)
			m.DMMTags = parseJSONStrings(dmmJSON)
			m.JavDBTags = parseJSONStrings(javdbJSON)
			m.Tags = parseJSONStrings(tagsJSON)
			m.IsVR = isVR != 0
			next[m.Code] = m
		}
	}
	s.mu.Lock()
	s.metaCache = next
	s.mu.Unlock()
}

// GetWorkMetadata returns persisted metadata for one normalized work code from RAM cache (zero DB / zero json.Unmarshal).
func (s *Store) GetWorkMetadata(rawCode string) (WorkMetadata, bool) {
	code := NormalizeCode(rawCode)
	if code == "" {
		return WorkMetadata{}, false
	}
	s.mu.RLock()
	m, ok := s.metaCache[code]
	s.mu.RUnlock()
	if !ok {
		return WorkMetadata{}, false
	}
	return cloneWorkMetadata(m), true
}

// ListAllWorkMetadata returns a copy of all persisted work metadata from RAM cache (zero SQLite / zero json.Unmarshal).
func (s *Store) ListAllWorkMetadata() map[string]WorkMetadata {
	s.mu.RLock()
	out := make(map[string]WorkMetadata, len(s.metaCache))
	for k, v := range s.metaCache {
		out[k] = cloneWorkMetadata(v)
	}
	s.mu.RUnlock()
	return out
}

// MergeWorkMetadata merges a DMM or JavDB metadata patch into SQLite atomically without holding s.mu across I/O.
func (s *Store) MergeWorkMetadata(patch WorkMetadataPatch) (WorkMetadata, error) {
	code := NormalizeCode(patch.Code)
	if code == "" {
		return WorkMetadata{}, nil
	}
	s.dbWriteMu.Lock()
	defer s.dbWriteMu.Unlock()

	s.mu.RLock()
	existing, hasMem := s.metaCache[code]
	s.mu.RUnlock()
	if hasMem {
		existing = cloneWorkMetadata(existing)
	}
	existing.Code = code

	src := strings.ToLower(strings.TrimSpace(patch.Source))
	if src == "" {
		src = "dmm"
	}

	if strings.TrimSpace(patch.ContentID) != "" {
		existing.ContentID = strings.TrimSpace(patch.ContentID)
	}
	if strings.TrimSpace(patch.JavDBID) != "" {
		existing.JavDBID = strings.TrimSpace(patch.JavDBID)
	}
	if strings.TrimSpace(patch.Title) != "" {
		if existing.Title == "" || src == "dmm" {
			existing.Title = strings.TrimSpace(patch.Title)
		}
	}
	if strings.TrimSpace(patch.TitleZh) != "" {
		existing.TitleZh = strings.TrimSpace(patch.TitleZh)
	}
	if strings.TrimSpace(patch.CoverURL) != "" {
		// Prefer DMM CloudFront/CDN direct URL if present; fall back to JavDB direct URL.
		if existing.CoverURL == "" || src == "dmm" {
			existing.CoverURL = strings.TrimSpace(patch.CoverURL)
		} else if existing.ThumbURL == "" {
			existing.ThumbURL = strings.TrimSpace(patch.CoverURL)
		}
	}
	if strings.TrimSpace(patch.ThumbURL) != "" {
		if existing.ThumbURL == "" || src == "dmm" {
			existing.ThumbURL = strings.TrimSpace(patch.ThumbURL)
		}
	}
	if strings.TrimSpace(patch.ReleaseDate) != "" {
		if existing.ReleaseDate == "" || src == "dmm" {
			existing.ReleaseDate = strings.TrimSpace(patch.ReleaseDate)
		}
	}
	if patch.DurationSec > 0 {
		existing.DurationSec = patch.DurationSec
	}
	if strings.TrimSpace(patch.Maker) != "" {
		if existing.Maker == "" || src == "dmm" {
			existing.Maker = strings.TrimSpace(patch.Maker)
		}
	}
	if strings.TrimSpace(patch.Series) != "" {
		if existing.Series == "" || src == "dmm" {
			existing.Series = strings.TrimSpace(patch.Series)
		}
	}
	if patch.IsVR {
		existing.IsVR = true
	}

	// Clean & merge actors from both DMM and JavDB
	cleanedNewActors := make([]string, 0, len(patch.Actors))
	for _, a := range patch.Actors {
		if cn := CleanActorName(a); cn != "" {
			cleanedNewActors = append(cleanedNewActors, cn)
		}
	}
	if src == "dmm" {
		existing.Actors = mergeStringSlices(cleanedNewActors, existing.Actors)
	} else {
		existing.Actors = mergeStringSlices(existing.Actors, cleanedNewActors)
	}

	// Normalize & preserve source-specific tag lists, then compute deduplicated merged tags
	if src == "dmm" {
		normDMM := make([]string, 0, len(patch.Tags))
		for _, t := range patch.Tags {
			if nt := NormalizeDMMTag(t); nt != "" {
				normDMM = append(normDMM, nt)
			}
		}
		if len(normDMM) > 0 {
			existing.DMMTags = mergeStringSlices(normDMM)
		}
	} else {
		normJDB := make([]string, 0, len(patch.Tags))
		for _, t := range patch.Tags {
			if nt := NormalizeJavDBTag(t); nt != "" {
				normJDB = append(normJDB, nt)
			}
		}
		if len(normJDB) > 0 {
			existing.JavDBTags = mergeStringSlices(normJDB)
		}
	}
	// Put JavDB Chinese tags and normalized DMM tags together cleanly without duplicates
	existing.Tags = mergeStringSlices(existing.JavDBTags, existing.DMMTags)
	existing.Sources = mergeSourcesTag(existing.Sources, src)
	existing.UpdatedAt = time.Now().Unix()

	isVRInt := 0
	if existing.IsVR {
		isVRInt = 1
	}

	_, err := s.db.Exec(`
		INSERT INTO work_metadata(
			code, content_id, title, title_zh, cover_url, thumb_url, release_date,
			duration_sec, maker, series, actors_json, dmm_tags_json, javdb_tags_json,
			tags_json, javdb_id, is_vr, sources, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(code) DO UPDATE SET
			content_id      = excluded.content_id,
			title           = excluded.title,
			title_zh        = excluded.title_zh,
			cover_url       = excluded.cover_url,
			thumb_url       = excluded.thumb_url,
			release_date    = excluded.release_date,
			duration_sec    = excluded.duration_sec,
			maker           = excluded.maker,
			series          = excluded.series,
			actors_json     = excluded.actors_json,
			dmm_tags_json   = excluded.dmm_tags_json,
			javdb_tags_json = excluded.javdb_tags_json,
			tags_json       = excluded.tags_json,
			javdb_id        = excluded.javdb_id,
			is_vr           = excluded.is_vr,
			sources         = excluded.sources,
			updated_at      = excluded.updated_at
	`,
		existing.Code, existing.ContentID, existing.Title, existing.TitleZh, existing.CoverURL, existing.ThumbURL,
		existing.ReleaseDate, existing.DurationSec, existing.Maker, existing.Series,
		encodeJSONStrings(existing.Actors), encodeJSONStrings(existing.DMMTags),
		encodeJSONStrings(existing.JavDBTags), encodeJSONStrings(existing.Tags),
		existing.JavDBID, isVRInt, existing.Sources, existing.UpdatedAt,
	)
	if err != nil {
		return WorkMetadata{}, err
	}
	stored := cloneWorkMetadata(existing)
	s.mu.Lock()
	s.metaCache[code] = stored
	s.mu.Unlock()
	return cloneWorkMetadata(stored), nil
}
