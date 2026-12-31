package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// WordGloss represents one Japanese keyword/word and its concise Simplified Chinese meaning.
type WordGloss struct {
	Word   string `json:"word"`
	Zh     string `json:"zh"`
	Source string `json:"source,omitempty"` // glossary | google | openai
}

type glossaryEntry struct {
	word string
	zh   string
}

var (
	builtinGlossaryList []glossaryEntry
	builtinGlossaryMap  map[string]string
	reKanjiChunk        = regexp.MustCompile(`[\p{Han}]{2,6}`)
	reKataChunk         = regexp.MustCompile(`[\p{Katakana}ー]{3,10}`)
	reJSONArrayFence    = regexp.MustCompile("(?s)```(?:json)?\\s*(\\[.*?\\])\\s*```")
)

func init() {
	raw := []glossaryEntry{
		// 高频修饰 / 品质 / 剧情词汇
		{"極上", "最好的、顶级的"},
		{"超絶", "超绝、极其出色的"},
		{"究極", "终极、极致的"},
		{"最高", "最棒的、顶级的"},
		{"最強", "最强的"},
		{"奇跡", "奇迹"},
		{"衝撃", "震撼、冲击"},
		{"濃厚", "浓烈、深入缠绵"},
		{"濃密", "亲密浓烈"},
		{"密着", "贴身、紧贴"},
		{"完全", "完全、彻底"},
		{"限定", "限定版"},
		{"禁欲", "禁欲"},
		{"禁断", "禁忌"},
		{"背徳", "背德、违背伦理"},
		{"不倫", "婚外情、出轨"},
		{"寝取られ", "被夺爱 (NTR)"},
		{"寝取り", "夺爱 (NTR)"},
		{"誘惑", "诱惑"},
		{"挑発", "挑逗、挑衅"},
		{"無防備", "毫无防备"},
		{"濡れ透け", "湿身透视"},
		{"ノーブラ", "真空、未穿内衣"},
		{"ノーパン", "未穿内裤"},
		{"パンチラ", "走光"},
		{"絶頂", "高潮"},
		{"悶絶", "极度销魂、沉醉"},
		{"痙攣", "痉挛、颤抖"},
		{"失神", "晕厥、失神"},
		{"暴発", "失控爆发"},
		{"暴走", "失控"},
		{"鬼畜", "残暴、非人道"},
		{"悪徳", "黑心、无良"},
		{"変態", "变态"},
		{"淫乱", "放荡、淫乱"},
		{"淫語", "挑逗情话"},
		{"痴女", "主动进攻型女性"},
		{"ドS", "强势支配型"},
		{"ドM", "受虐顺从型"},
		{"清楚", "清纯端庄"},
		{"地味", "朴素低调"},
		{"天然", "天然呆、纯天然"},
		{"完熟", "成熟韵味"},
		{"無修正", "无码"},
		{"流出", "流出"},
		{"解禁", "解禁、首次开放"},
		{"初撮り", "首次拍摄"},
		{"専属", "专属签约"},
		{"新人", "新人"},
		{"デビュー", "出道、首次亮相"},
		{"引退", "引退"},
		{"復活", "复出"},
		{"逆ナン", "女方主动搭讪"},
		{"逆転", "逆转"},
		{"相部屋", "合住一间房"},
		{"出張", "出差"},
		{"同窓会", "同学会"},
		{"温泉", "温泉"},
		{"旅館", "旅馆"},
		{"密室", "密室"},
		{"秘密", "秘密"},
		{"週末", "周末"},
		{"残業", "加班"},
		{"夜勤", "夜班"},
		{"深夜", "深夜"},
		{"書類", "文件、资料"},
		{"落とす", "弄掉、掉落"},
		{"我慢", "忍耐、克制"},
		{"限界", "极限"},
		{"連続", "连续"},
		{"無限", "无限"},
		{"発射", "发射、释放"},
		{"本番", "正式上场、真枪实弹"},
		{"生ハメ", "无套直接进入"},
		{"ハメ撮り", "第一视角自拍"},
		{"主観", "第一人称视角"},
		{"盗撮", "偷拍"},
		{"覗き", "偷窥"},
		{"露出", "露出"},
		{"拘束", "束缚、捆绑"},
		{"緊縛", "紧缚、捆绑"},
		{"調教", "调教"},
		{"催眠", "催眠"},
		{"凌辱", "凌辱"},
		{"輪姦", "多人侵犯"},
		{"監禁", "监禁"},
		{"媚薬", "催情药"},
		{"絶倫", "精力极强"},
		{"中出し", "内射"},
		{"顔射", "颜射"},
		{"口内射精", "口内射精"},
		{"潮吹き", "潮吹"},
		{"放尿", "排尿"},
		{"失禁", "失禁"},
		{"乱交", "多人互动"},
		{"手コキ", "手交"},
		{"足コキ", "足交"},
		{"フェラ", "口交"},
		{"パイズリ", "乳交"},
		{"クンニ", "舔阴"},
		{"アナル", "后庭"},
		{"レズ", "女同"},
		{"騎乗位", "女上位"},
		{"バック", "后入式"},
		{"正常位", "传统体位"},

		// 人物与身份关系
		{"美少女", "美少女"},
		{"美人", "美女"},
		{"美熟女", "美熟女"},
		{"熟女", "熟女"},
		{"人妻", "已婚女性、人妻"},
		{"若妻", "年轻少妇"},
		{"新妻", "新婚妻子"},
		{"素人", "素人、普通人"},
		{"処女", "处女"},
		{"童貞", "处男"},
		{"女子大生", "女大学生"},
		{"女教師", "女教师"},
		{"家庭教師", "家教老师"},
		{"看護婦", "护士"},
		{"看護師", "护士"},
		{"女医", "女医生"},
		{"秘書", "秘书"},
		{"女上司", "女上司"},
		{"上司", "上司"},
		{"部下", "下属"},
		{"先輩", "前辈、学姐"},
		{"後輩", "后辈、学妹"},
		{"同僚", "同事"},
		{"幼馴染", "青梅竹马"},
		{"彼女", "女朋友"},
		{"嫁", "妻子、媳妇"},
		{"義母", "继母、岳母"},
		{"義父", "继父、公公"},
		{"義姉", "嫂子、大姨子"},
		{"義妹", "小姨子、继妹"},
		{"姉", "姐姐"},
		{"妹", "妹妹"},
		{"母", "母亲"},
		{"娘", "女儿"},
		{"隣人", "邻居"},
		{"大家", "房东"},
		{"店長", "店长"},
		{"社長", "社长、老板"},

		// 外形与穿搭
		{"巨乳", "巨乳"},
		{"爆乳", "爆乳"},
		{"美乳", "美乳"},
		{"貧乳", "娇小身材"},
		{"美脚", "美腿"},
		{"美尻", "美臀"},
		{"巨尻", "丰臀"},
		{"黒ギャル", "黑皮辣妹"},
		{"ギャル", "辣妹"},
		{"スレンダー", "苗条纤细"},
		{"ムチムチ", "丰满肉感"},
		{"ロリ", "萝莉系"},
		{"制服", "制服"},
		{"着衣", "穿衣"},
		{"競泳水着", "竞泳泳衣"},
		{"水着", "泳衣"},
		{"浴衣", "浴衣"},
		{"着物", "和服"},
		{"下着", "内衣"},
		{"ランジェリー", "情趣内衣"},
		{"ストッキング", "丝袜"},
		{"パンスト", "连裤袜"},
		{"ニーハイ", "过膝袜"},
		{"メイド", "女仆"},
		{"ナース", "护士"},
		{"バニー", "兔女郎"},
		{"コスプレ", "角色扮演"},

		// 场景、类型与常见片假名
		{"マッサージ", "按摩"},
		{"エステ", "美容推拿"},
		{"オイル", "精油"},
		{"デリヘル", "上门服务"},
		{"ソープ", "泡泡浴"},
		{"風俗", "风俗服务"},
		{"デリバリー", "配送、外卖"},
		{"グラビア", "写真"},
		{"アイドル", "偶像"},
		{"モデル", "模特"},
		{"ベスト", "精选合集"},
		{"総集編", "总集篇"},
		{"メモリアル", "纪念版"},
		{"スペシャル", "特别篇"},
		{"プレミアム", "尊享、顶级"},
		{"ドキュメンタリー", "纪录片"},
		{"ドキュメント", "纪实"},
		{"ドラマ", "剧情片"},
		{"プライベート", "私下、私人"},
		{"テクニック", "技巧"},
		{"サービス", "服务"},
		{"ボディ", "身材、躯体"},
		{"フェチ", "恋物、癖好"},
		{"エロ", "色情、诱人"},
		{"セックス", "性爱"},
		{"オナニー", "自慰"},
		{"エクスタシー", "极乐、狂喜"},
		{"リストラ", "裁员、解雇"},
		{"マンション", "公寓"},
		{"ホテル", "酒店"},
		{"オフィス", "办公室"},
	}

	// Longest-first matching avoids short substrings shadowing longer compound words.
	sort.SliceStable(raw, func(i, j int) bool {
		return utf8.RuneCountInString(raw[i].word) > utf8.RuneCountInString(raw[j].word)
	})
	builtinGlossaryList = raw
	builtinGlossaryMap = make(map[string]string, len(raw))
	for _, e := range raw {
		if _, exists := builtinGlossaryMap[e.word]; !exists {
			builtinGlossaryMap[e.word] = e.zh
		}
	}
}

// LookupGlossary checks whether a word matches the built-in Japanese-to-Chinese glossary.
func LookupGlossary(word string) (string, bool) {
	zh, ok := builtinGlossaryMap[strings.TrimSpace(word)]
	return zh, ok
}

// MatchGlossary scans a title and returns built-in glossary hits ordered by first appearance in text.
func MatchGlossary(text string, limit int) []WordGloss {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil
	}
	type hit struct {
		pos int
		end int
		g   WordGloss
	}
	var hits []hit
	seen := make(map[string]struct{})
	overlaps := func(start, end int) bool {
		for _, h := range hits {
			if start < h.end && end > h.pos {
				return true
			}
		}
		return false
	}

	for _, entry := range builtinGlossaryList {
		if _, dup := seen[entry.word]; dup {
			continue
		}
		idx := strings.Index(clean, entry.word)
		if idx < 0 {
			continue
		}
		end := idx + len(entry.word)
		if overlaps(idx, end) {
			continue
		}
		seen[entry.word] = struct{}{}
		hits = append(hits, hit{
			pos: idx,
			end: end,
			g:   WordGloss{Word: entry.word, Zh: entry.zh, Source: "glossary"},
		})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]WordGloss, len(hits))
	for i, h := range hits {
		out[i] = h.g
	}
	return out
}

func extractExtraJapaneseTerms(text string, already map[string]struct{}, maxTerms int) []string {
	if maxTerms <= 0 {
		return nil
	}
	type cand struct {
		pos  int
		term string
	}
	var cands []cand
	addMatches := func(re *regexp.Regexp) {
		for _, loc := range re.FindAllStringIndex(text, -1) {
			term := strings.TrimSpace(text[loc[0]:loc[1]])
			if term == "" {
				continue
			}
			cands = append(cands, cand{pos: loc[0], term: term})
		}
	}
	addMatches(reKanjiChunk)
	addMatches(reKataChunk)
	sort.Slice(cands, func(i, j int) bool { return cands[i].pos < cands[j].pos })

	var out []string
	seen := make(map[string]struct{})
	for _, c := range cands {
		if _, dup := seen[c.term]; dup {
			continue
		}
		covered := false
		for w := range already {
			if strings.Contains(w, c.term) || strings.Contains(c.term, w) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		seen[c.term] = struct{}{}
		out = append(out, c.term)
		if len(out) >= maxTerms {
			break
		}
	}
	return out
}

// ExtractWords returns concise word-by-word Simplified Chinese glosses for key Japanese terms in a title.
func (t *Translator) ExtractWords(ctx context.Context, text string, override *Config) []WordGloss {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return nil
	}
	cfg := t.Config()
	if override != nil {
		cfg = sanitizeConfig(*override)
	}

	// Check SQLite/RAM cache for previously extracted words on this title
	cacheKey := makeCacheKey("words:"+cfg.Provider, cfg.TargetLang, clean)
	if cachedJSON, ok := t.readCache(cacheKey); ok {
		var cached []WordGloss
		if json.Unmarshal([]byte(cachedJSON), &cached) == nil && len(cached) > 0 {
			return cached
		}
	}

	ch := t.sf.DoChan("words:"+cacheKey, func() (any, error) {
		fCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		const maxWords = 8
		glosses := MatchGlossary(clean, maxWords)
		seen := make(map[string]struct{}, len(glosses))
		for _, g := range glosses {
			seen[g.Word] = struct{}{}
		}

		if len(glosses) < maxWords {
			need := maxWords - len(glosses)
			if cfg.Provider == "openai" {
				if aiWords, err := t.extractWordsOpenAI(fCtx, clean, cfg); err == nil {
					for _, w := range aiWords {
						w.Word = strings.TrimSpace(w.Word)
						w.Zh = strings.TrimSpace(w.Zh)
						if w.Word == "" || w.Zh == "" || w.Word == w.Zh {
							continue
						}
						if _, dup := seen[w.Word]; dup {
							continue
						}
						seen[w.Word] = struct{}{}
						w.Source = "openai"
						glosses = append(glosses, w)
						if len(glosses) >= maxWords {
							break
						}
					}
				}
			} else {
				extraLimit := need
				if extraLimit > 4 {
					extraLimit = 4
				}
				extras := extractExtraJapaneseTerms(clean, seen, extraLimit)
				if len(extras) > 0 {
					translated, _, _ := t.TranslateBatch(fCtx, extras, &cfg)
					for _, term := range extras {
						zh := strings.Trim(strings.TrimSpace(translated[term]), "。.,，\"'「」")
						if zh == "" || strings.EqualFold(zh, term) {
							continue
						}
						seen[term] = struct{}{}
						glosses = append(glosses, WordGloss{Word: term, Zh: zh, Source: "google"})
						if len(glosses) >= maxWords {
							break
						}
					}
				}
			}
		}

		if len(glosses) > 0 {
			if raw, err := json.Marshal(glosses); err == nil {
				t.saveCache(cacheKey, "words:"+cfg.Provider, cfg.TargetLang, clean, string(raw))
			}
		}
		return glosses, nil
	})
	select {
	case <-ctx.Done():
		return MatchGlossary(clean, 8)
	case res := <-ch:
		out, _ := res.Val.([]WordGloss)
		return out
	}
}

func (t *Translator) extractWordsOpenAI(ctx context.Context, text string, cfg Config) ([]WordGloss, error) {
	sys := fmt.Sprintf("从输入的日文影视标题中提取 3 到 6 个最关键的日文词语（跳过编号和人名），给出它们简明准确的%s释义。仅输出纯 JSON 数组，格式为 [{\"word\":\"極上\",\"zh\":\"最好的\"}]，不要输出其他任何说明。", targetLangName(cfg.TargetLang))
	rawOut, err := t.callOpenAIChat(ctx, cfg, sys, text)
	if err != nil {
		return nil, err
	}
	jsonText := rawOut
	if m := reJSONArrayFence.FindStringSubmatch(rawOut); len(m) == 2 {
		jsonText = m[1]
	} else if sIdx, eIdx := strings.IndexByte(rawOut, '['), strings.LastIndexByte(rawOut, ']'); sIdx >= 0 && eIdx > sIdx {
		jsonText = rawOut[sIdx : eIdx+1]
	}
	var parsed []WordGloss
	if err := json.Unmarshal([]byte(jsonText), &parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}
