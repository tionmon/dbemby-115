package mttlite

import (
	"strings"
	"testing"
)

func TestParsePathEdgeCases(t *testing.T) {
	cfg := DefaultCleanerConfig()
	cases := []struct {
		name       string
		path       string
		wantNum    string
		wantShort  string
		wantPart   int
		wantSub    bool
		wantUncens bool
		wantExtra  bool
		wantRes    string
		wantSTRM   bool
	}{
		{
			name:    "psoriasis website prefix and resolution",
			path:    "/dl/[hhd800.com]@SSIS-001-4K60FPS.mp4",
			wantNum: "SSIS-001", wantShort: "SSIS-001", wantRes: "4K",
		},
		{
			name:    "forum prefix and chinese sub",
			path:    "/dl/[ThZu.Cc]sis001.com-MIDA-00850-C.mkv",
			wantNum: "MIDA-850", wantShort: "MIDA-850", wantSub: true,
		},
		{
			name:    "protected T28 compact label",
			path:    "/dl/t2800586.mp4",
			wantNum: "T28-586", wantShort: "T28-586",
		},
		{
			name:    "protected T28 hyphen",
			path:    "/dl/T28-613.mp4",
			wantNum: "T28-613", wantShort: "T28-613",
		},
		{
			name:    "amateur maker numeric prefix",
			path:    "/dl/200GANA-2348_1080p.mp4",
			wantNum: "200GANA-2348", wantShort: "GANA-2348", wantRes: "1080P",
		},
		{
			name:    "year-like 1997 number preserved",
			path:    "/dl/ABP-1997.mp4",
			wantNum: "ABP-1997", wantShort: "ABP-1997",
		},
		{
			name:    "uncensored 091 date not misclassified as 91",
			path:    "/dl/091224_001.mp4",
			wantNum: "091224_001", wantShort: "091224_001", wantUncens: true, wantPart: 0,
		},
		{
			name:    "H264 codec not misclassified as part",
			path:    "/dl/PRED-456.H.264.1080p.mp4",
			wantNum: "PRED-456", wantShort: "PRED-456", wantPart: 0, wantRes: "1080P",
		},
		{
			name:    "cd10 multipart",
			path:    "/dl/IPX-123-cd10.mp4",
			wantNum: "IPX-123", wantShort: "IPX-123", wantPart: 10,
		},
		{
			name:    "part C plus sub -C-C",
			path:    "/dl/SONE-100-C-C.mp4",
			wantNum: "SONE-100", wantShort: "SONE-100", wantPart: 3, wantSub: true,
		},
		{
			name:    "UC combo tag",
			path:    "/dl/MIDV-321_UC.mp4",
			wantNum: "MIDV-321", wantShort: "MIDV-321", wantSub: true, wantUncens: true,
		},
		{
			name:    "FC2 with SP extra",
			path:    "/dl/FC2-PPV-3456789-SP.mp4",
			wantNum: "FC2-PPV-3456789", wantShort: "FC2-PPV-3456789", wantExtra: true,
		},
		{
			name:    "parent folder Chinese sub fallback",
			path:    "/dl/中文字幕/STARS-888.mp4",
			wantNum: "STARS-888", wantShort: "STARS-888", wantSub: true,
		},
		{
			name:    "xxch word not misclassified as sub",
			path:    "/dl/beach-ABC-123.mp4",
			wantNum: "ABC-123", wantShort: "ABC-123", wantSub: false,
		},
		{
			name:    "real emby strm 4k2.me@juvr00294_1_8k",
			path:    "/media/Winlog/imtt/juvr-294/4k2.me@juvr00294_1_8k.strm",
			wantNum: "JUVR-294", wantShort: "JUVR-294", wantPart: 1, wantRes: "8K", wantSTRM: true,
		},
		{
			name:    "real emby strm 4k2.me@juvr00294_2_8k",
			path:    "/media/Winlog/imtt/juvr-294/4k2.me@juvr00294_2_8k.strm",
			wantNum: "JUVR-294", wantShort: "JUVR-294", wantPart: 2, wantRes: "8K", wantSTRM: true,
		},
		{
			name:    "real emby strm 4k688.com@300MIUM-1307",
			path:    "/media/Winlog/imtt/300MIUM-1307/4k688.com@300MIUM-1307.strm",
			wantNum: "300MIUM-1307", wantShort: "MIUM-1307", wantSTRM: true,
		},
		{
			name:    "compact FANZA maker prefix CID 118abw00001",
			path:    "/dl/118abw00001.mp4",
			wantNum: "118ABW-001", wantShort: "ABW-001",
		},
		{
			name:    "heyzo uncensored",
			path:    "/dl/HEYZO-2345.mp4",
			wantNum: "HEYZO-2345", wantShort: "HEYZO-2345", wantUncens: true,
		},
		{
			name:    "western date release",
			path:    "/dl/BrazzersExxtra.24.05.12.mp4",
			wantNum: "BrazzersExxtra.2024.05.12", wantShort: "BrazzersExxtra.2024.05.12",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParsePath(tc.path, cfg)
			if got.Number != tc.wantNum {
				t.Errorf("Number = %q, want %q (cleaned=%q)", got.Number, tc.wantNum, got.CleanedName)
			}
			if got.ShortNumber != tc.wantShort {
				t.Errorf("ShortNumber = %q, want %q", got.ShortNumber, tc.wantShort)
			}
			if got.PartIndex != tc.wantPart {
				t.Errorf("PartIndex = %d, want %d", got.PartIndex, tc.wantPart)
			}
			if got.HasChineseSub != tc.wantSub {
				t.Errorf("HasChineseSub = %v, want %v", got.HasChineseSub, tc.wantSub)
			}
			if got.IsUncensored != tc.wantUncens {
				t.Errorf("IsUncensored = %v, want %v", got.IsUncensored, tc.wantUncens)
			}
			if got.IsExtra != tc.wantExtra {
				t.Errorf("IsExtra = %v, want %v", got.IsExtra, tc.wantExtra)
			}
			if tc.wantRes != "" && got.Resolution != tc.wantRes {
				t.Errorf("Resolution = %q, want %q", got.Resolution, tc.wantRes)
			}
			if got.IsSTRM != tc.wantSTRM {
				t.Errorf("IsSTRM = %v, want %v", got.IsSTRM, tc.wantSTRM)
			}
		})
	}
}

func TestNumbersMatchCleanTitleAndJapaneseNFC(t *testing.T) {
	// NumbersMatch strictness
	if !NumbersMatch("SSIS-001", "SSIS-00001") {
		t.Fatal("expected SSIS-001 == SSIS-00001")
	}
	if !NumbersMatch("200GANA-2348", "GANA-2348") {
		t.Fatal("expected 200GANA-2348 == GANA-2348")
	}
	if !NumbersMatch("FC2-PPV-1234567", "FC2-1234567") {
		t.Fatal("expected FC2-PPV-1234567 == FC2-1234567")
	}
	if NumbersMatch("DV-114", "DV-1141") {
		t.Fatal("DV-114 must NOT match DV-1141")
	}

	// BuildFallbackCodes
	codes := BuildFallbackCodes("200GANA-005", "GANA-005")
	if len(codes) < 3 || codes[0] != "200GANA-005" || codes[1] != "GANA-005" {
		t.Fatalf("unexpected fallback codes: %v", codes)
	}

	// CleanTitle preserves Japanese punctuation and strips duplicate number & trailing actor
	cleaned := CleanTitle("SSIS-001 「禁欲」・3日間 葵つかさ", "SSIS-001", []string{"葵つかさ"})
	if !strings.Contains(cleaned, "「禁欲」・3日間") || strings.Contains(cleaned, "SSIS-001") || strings.Contains(cleaned, "葵つかさ") {
		t.Fatalf("CleanTitle unexpected: %q", cleaned)
	}

	// CleanActors & CleanDirector & CleanSummary
	actors := CleanActors([]string{"葵つかさ（28歳）", "葵つかさ\u200B", "----", "乙白さやか 22歳"})
	if len(actors) != 2 || actors[0] != "葵つかさ" || actors[1] != "乙白さやか" {
		t.Fatalf("CleanActors unexpected: %v", actors)
	}
	if d := CleanDirector("----"); d != "" {
		t.Fatalf("CleanDirector('----') = %q, want empty", d)
	}
	if s := CleanSummary("<p>テスト &amp; <b>概要</b></p>\x02"); s != "テスト & 概要" {
		t.Fatalf("CleanSummary unexpected: %q", s)
	}

	// Pure-Go Japanese NFD -> NFC combining (dakuten U+3099 & handakuten U+309A)
	nfd := "か\u3099き\u3099く\u3099 は\u309Aひ\u309Aふ\u309A ウ\u3099ハ\u309A"
	wantNFC := "がぎぐ ぱぴぷ ヴパ"
	if got := NormalizeNFC(nfd); got != wantNFC {
		t.Fatalf("NormalizeNFC(%q) = %q, want %q", nfd, got, wantNFC)
	}

	// NFD actor name + zero-width char cleanly deduplicates against NFC form
	nfdActor := "さ\u3099か\u3099ら\u200B" // ざがら in NFD + ZWSP
	nfcActor := "ざがら"
	dedup := CleanActors([]string{nfdActor, nfcActor})
	if len(dedup) != 1 || dedup[0] != nfcActor {
		t.Fatalf("NFD/NFC actor dedup failed: %v", dedup)
	}
}

func TestCleanFileNameUnicodeCaseFoldNoPanicOrHang(t *testing.T) {
	// Turkish dotted capital İ (U+0130: 2 bytes -> strings.ToLower is 3 bytes "i\u0307")
	// and Kelvin sign K (U+212A: 3 bytes -> strings.ToLower is 1 byte "k").
	// Previously the byte-index slicing loop on strings.ToLower panicked or hung!
	cfg := CleanerConfig{
		Words:   []string{"1080p", "4k", "hhd800.com", "k", "i"},
		Regexes: DefaultCleanerRegexes(),
	}
	inputs := []string{
		"İİİİİİ-1080P-SSIS-001",
		"KKKK-4K-SSIS-001",
		strings.Repeat("İ", 50) + "hhd800.com@ABP-123" + strings.Repeat("K", 50),
		"İ_K_1080p_SSIS-999_K_İ",
	}
	for _, in := range inputs {
		cleaned := CleanFileName(in, cfg)
		if cleaned == "" {
			t.Fatalf("CleanFileName(%q) unexpectedly returned empty string", in)
		}
	}

	parsed := ParsePath("/dl/İİİ-hhd800.com@SSIS-001-4K.mp4", DefaultCleanerConfig())
	if parsed.Number != "SSIS-001" {
		t.Fatalf("expected SSIS-001 from Unicode case-fold filename, got %+v", parsed)
	}
}

func TestNumbersMatchEditionPrefix(t *testing.T) {
	if !NumbersMatchEditionPrefix("IAN-045", "PRIAN-045") {
		t.Fatal("expected IAN-045 to match FANZA Blu-ray SKU PRIAN-045")
	}
	if !NumbersMatchEditionPrefix("PRIAN-045", "IAN-045") {
		t.Fatal("expected PRIAN-045 to match IAN-045")
	}
	if NumbersMatchEditionPrefix("IAN-045", "IANF-045") {
		t.Fatal("must NOT match unrelated studio suffix IANF-045")
	}
	if NumbersMatchEditionPrefix("RO-001", "PRRO-001") {
		t.Fatal("must NOT match 2-letter base prefix RO-001")
	}
	if NumbersMatchEditionPrefix("IAN-045", "PRIAN-046") {
		t.Fatal("must NOT match different number PRIAN-046")
	}
}
