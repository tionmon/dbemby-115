package playlog

import (
	"path/filepath"
	"testing"
	"time"

	"dbemby-115/internal/media"
)

func TestParseCron5AndNext(t *testing.T) {
	sc, err := ParseCron5("0 4 * * *")
	if err != nil {
		t.Fatalf("ParseCron5 daily failed: %v", err)
	}
	base := time.Date(2026, 12, 30, 15, 0, 0, 0, time.Local)
	next, ok := sc.Next(base)
	if !ok || next.Year() != 2026 || next.Month() != 12 || next.Day() != 31 || next.Hour() != 4 || next.Minute() != 0 {
		t.Fatalf("unexpected next daily run: ok=%v next=%v", ok, next)
	}

	scSun, err := ParseCron5("30 2 * * 7")
	if err != nil {
		t.Fatalf("ParseCron5 sunday=7 failed: %v", err)
	}
	if !scSun.DayOfWeek[0] {
		t.Fatal("expected cron weekday 7 to map to Sunday (0)")
	}

	scStep, err := ParseCron5("*/15 0-6 1,15 * 1-5")
	if err != nil || !scStep.Minute[0] || !scStep.Minute[15] || !scStep.Minute[45] || scStep.Minute[10] {
		t.Fatalf("unexpected step cron parse: err=%v sc=%+v", err, scStep)
	}

	for _, bad := range []string{"", "0 4 * *", "0 4 * * * *", "60 4 * * *", "0 25 * * *", "0 4 32 * *", "0 4 * 13 *", "*/0 * * * *"} {
		if _, err := ParseCron5(bad); err == nil {
			t.Fatalf("expected invalid cron %q to fail", bad)
		}
	}
}

func TestPlaylogServiceIngestPagingRetentionAndClear(t *testing.T) {
	store, err := media.OpenStore(filepath.Join(t.TempDir(), "main.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	svc := NewService(store)
	defer svc.Close()

	// Insert 3 works
	for i, code := range []string{"JUR-952", "MIDV-777", "DVDMS-912"} {
		applied, dup, err := svc.IngestEvent(PlayEvent{
			EventID:     "e_" + code,
			SessionID:   "s_" + code,
			Seq:         2,
			Event:       "close",
			Code:        code,
			PositionSec: float64(600 + i*100),
			DurationSec: 5000,
			WatchedSec:  60,
			SeekCount:   2,
			ClientTSMs:  time.Now().UnixMilli() + int64(i*1000),
		})
		if err != nil || !applied || dup {
			t.Fatalf("ingest %s failed: applied=%v dup=%v err=%v", code, applied, dup, err)
		}
	}

	// start(pos=0) must never wipe saved progress
	_, _, err = svc.IngestEvent(PlayEvent{
		EventID:     "e_start_wipe",
		SessionID:   "s_new",
		Seq:         1,
		Event:       "start",
		Code:        "JUR-952",
		PositionSec: 0,
		DurationSec: 5000,
		WatchedSec:  0,
		ClientTSMs:  time.Now().UnixMilli() + 5000,
	})
	if err != nil {
		t.Fatalf("start event: %v", err)
	}
	rec, ok := svc.GetResume("JUR-952", "")
	if !ok || rec.PositionSec != 600 {
		t.Fatalf("expected JUR-952 position preserved at 600, got %+v", rec)
	}

	// Paginated query caps items per page
	p1 := svc.ListProgressPaged("all", "", 1, 2)
	if p1.Total != 3 || p1.TotalPages != 2 || len(p1.Items) != 2 {
		t.Fatalf("unexpected page 1: %+v", p1)
	}

	// Retention save & validation
	ret, err := svc.UpdateRetention(RetentionConfig{Enabled: true, Mode: "cron", CronExpr: "15 3 * * 1", KeepDays: 7})
	if err != nil || !ret.Enabled || ret.NextRunAt == 0 {
		t.Fatalf("UpdateRetention failed: err=%v ret=%+v", err, ret)
	}
	if _, err := svc.UpdateRetention(RetentionConfig{Enabled: true, Mode: "cron", CronExpr: "bad cron", KeepDays: 7}); err == nil {
		t.Fatal("expected invalid cron to fail validation")
	}

	// KeepDays=0 clears everything
	n, err := svc.CleanByKeepDays(0)
	if err != nil || n != 3 {
		t.Fatalf("expected 3 records deleted on KeepDays=0, got n=%d err=%v", n, err)
	}
	if svc.Stats()["total"] != 0 {
		t.Fatalf("expected 0 records left, got %+v", svc.Stats())
	}
}
