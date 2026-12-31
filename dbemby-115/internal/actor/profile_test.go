package actor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"dbemby-115/internal/media"
)

func TestParseAVBaseTalentHTMLAndAge(t *testing.T) {
	sampleHTML := `
	<html><body>
		<img src="https://pics.dmm.co.jp/mono/actjpgs/matumoto_itika.jpg" />
		<div><span>生年月日</span><span>2000-02-19</span></div>
		<div><span>出身地</span><span>宮城県</span></div>
		<div><span>身長</span><span>153 cm</span></div>
		<div><span>サイズ</span><span>B83 (B) / W50 / H83</span></div>
		<div><span>血液型</span><span>A</span></div>
		<div><span>趣味</span><span>お菓子作り</span></div>
	</body></html>`

	prof := parseAVBaseTalentHTML("松本いちか", "https://www.avbase.net/talents/test", sampleHTML)
	if !prof.Found {
		t.Fatalf("expected profile found, got %+v", prof)
	}
	if prof.Birthday != "2000-02-19" || prof.Height != "153 cm" || prof.Measurements != "B83 (B) / W50 / H83" {
		t.Fatalf("unexpected parsed fields: %+v", prof)
	}
	if prof.Birthplace != "宮城県" || prof.BloodType != "A" || prof.Hobby != "お菓子作り" {
		t.Fatalf("unexpected secondary fields: %+v", prof)
	}
	if prof.Avatar != "https://pics.dmm.co.jp/mono/actjpgs/matumoto_itika.jpg" {
		t.Fatalf("unexpected avatar: %q", prof.Avatar)
	}

	refBefore := time.Date(2026, 2, 18, 0, 0, 0, 0, time.UTC)
	if got := CalculateAge("2000-02-19", refBefore); got != 25 {
		t.Fatalf("expected 25 before birthday, got %d", got)
	}
	refOn := time.Date(2026, 2, 19, 0, 0, 0, 0, time.UTC)
	if got := CalculateAge("2000-02-19", refOn); got != 26 {
		t.Fatalf("expected 26 on birthday, got %d", got)
	}
}

func TestActorProfileSQLiteCacheHit(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "actors.db")
	store, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	svc := NewService(store)
	svc.saveCache("测试演员", Profile{
		Name:         "测试演员",
		Found:        true,
		Birthday:     "1999-05-10",
		Height:       "160 cm",
		Measurements: "B85 (D) / W58 / H86",
	})

	// Construct a fresh service sharing the same SQLite DB (cold RAM) -> must hit SQLite with 0 HTTP calls!
	svc2 := NewService(store)
	got := svc2.Lookup(context.Background(), "测试演员", false)
	if !got.Found || !got.Cached || got.Height != "160 cm" || got.Age <= 0 {
		t.Fatalf("expected cached SQLite hit, got %+v", got)
	}
}
