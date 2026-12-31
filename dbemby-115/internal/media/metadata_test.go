package media_test

import (
	"path/filepath"
	"slices"
	"testing"

	"dbemby-115/internal/media"
)

func TestWorkMetadataMergeDMMAndJavDB(t *testing.T) {
	store, err := media.OpenStore(filepath.Join(t.TempDir(), "meta.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// 1. Merge DMM metadata first (Japanese genres + noisy storefront tags + parenthetical actor alias)
	m1, err := store.MergeWorkMetadata(media.WorkMetadataPatch{
		Source:      "dmm",
		Code:        "MIDV-777",
		ContentID:   "midv00777",
		Title:       "社内一ビッチなKカップ爆乳上司",
		CoverURL:    "https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/midv00777/midv00777pl.jpg",
		ReleaseDate: "2024-07-01",
		DurationSec: 8911,
		Maker:       "ムーディーズ",
		Actors:      []string{"二羽紗愛（ふたばさら）"},
		Tags:        []string{"寝取り・寝取られ・NTR", "痴女", "単体作品", "独占配信", "ハイビジョン", "巨乳"},
	})
	if err != nil {
		t.Fatalf("merge dmm: %v", err)
	}
	if len(m1.Actors) != 1 || m1.Actors[0] != "二羽紗愛" {
		t.Fatalf("expected cleaned actor name 二羽紗愛, got %+v", m1.Actors)
	}
	if slices.Contains(m1.Tags, "独占配信") || slices.Contains(m1.Tags, "ハイビジョン") {
		t.Fatalf("expected noise tags to be stripped, got %+v", m1.Tags)
	}
	if !slices.Contains(m1.Tags, "NTR") || !slices.Contains(m1.Tags, "单体作品") || !slices.Contains(m1.Tags, "巨乳") {
		t.Fatalf("expected normalized Chinese DMM tags, got %+v", m1.Tags)
	}

	// 2. Merge JavDB metadata on top -> preserves DMM cover/tags, deduplicates Trad/Simp tags, adds JavDB-only tag
	m2, err := store.MergeWorkMetadata(media.WorkMetadataPatch{
		Source:   "javdb",
		Code:     "MIDV-777",
		JavDBID:  "Bz8D6O",
		CoverURL: "https://c0.jdbstatic.com/covers/bz/Bz8D6O.jpg",
		Actors:   []string{"二羽紗愛"},
		Tags:     []string{"單體作品", "癡女", "中文字幕", "巨乳"},
	})
	if err != nil {
		t.Fatalf("merge javdb: %v", err)
	}
	if m2.Sources != "dmm+javdb" {
		t.Fatalf("expected sources dmm+javdb, got %q", m2.Sources)
	}
	// DMM CDN cover stays primary; JavDB cover kept as fallback thumb
	if m2.CoverURL != "https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/midv00777/midv00777pl.jpg" {
		t.Fatalf("expected DMM cover preserved, got %q", m2.CoverURL)
	}
	if m2.ThumbURL != "https://c0.jdbstatic.com/covers/bz/Bz8D6O.jpg" {
		t.Fatalf("expected JavDB cover saved as fallback thumb, got %q", m2.ThumbURL)
	}
	// Tags must contain both NTR (from DMM) and 中文字幕 (from JavDB) with zero duplicates for 单体作品/痴女/巨乳
	if !slices.Contains(m2.Tags, "NTR") || !slices.Contains(m2.Tags, "中文字幕") {
		t.Fatalf("expected merged DMM+JavDB tags, got %+v", m2.Tags)
	}
	count := 0
	for _, tg := range m2.Tags {
		if tg == "单体作品" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected deduplicated 单体作品 tag count=1, got %d (%+v)", count, m2.Tags)
	}
}
