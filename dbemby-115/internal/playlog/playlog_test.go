package playlog

import (
	"path/filepath"
	"testing"
	"time"
	_ "time/tzdata"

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

func TestCronNext_SpringForwardDSTNoInfiniteLoop(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("load America/New_York: %v", err)
	}
	sc, err := ParseCron5("30 2 * * *")
	if err != nil {
		t.Fatalf("ParseCron5: %v", err)
	}
	// 2026-03-08 02:00..02:59 does not exist in America/New_York (spring forward).
	base := time.Date(2026, 3, 8, 1, 30, 0, 0, loc)
	done := make(chan time.Time, 1)
	go func() {
		next, ok := sc.Next(base)
		if !ok {
			done <- time.Time{}
			return
		}
		done <- next
	}()
	select {
	case next := <-done:
		if next.IsZero() || !next.After(base) {
			t.Fatalf("expected valid future next time across DST gap, got %v", next)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CronSchedule.Next hung in DST spring-forward infinite loop")
	}
}

func TestPlaylogFutureClockClampAndStartProtection(t *testing.T) {
	store, err := media.OpenStore(filepath.Join(t.TempDir(), "clock.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	svc := NewService(store)
	defer svc.Close()

	nowMs := time.Now().UnixMilli()
	// Event with bogus far-future clock (+1 year) must be clamped so real subsequent events still apply.
	if _, _, err := svc.IngestEvent(PlayEvent{
		EventID:     "e_future",
		SessionID:   "s1",
		Seq:         1,
		Event:       "close",
		Code:        "SSIS-777",
		PositionSec: 1800,
		DurationSec: 5400,
		WatchedSec:  120,
		ClientTSMs:  nowMs + 365*24*3600*1000,
	}); err != nil {
		t.Fatalf("ingest future event: %v", err)
	}

	// Late start event at 1.2s (after resume timeout) must NOT overwrite 1800s saved progress.
	if _, _, err := svc.IngestEvent(PlayEvent{
		EventID:     "e_late_start",
		SessionID:   "s2",
		Seq:         1,
		Event:       "start",
		Code:        "SSIS-777",
		PositionSec: 1.2,
		DurationSec: 5400,
		WatchedSec:  1.2,
		ClientTSMs:  nowMs + 10*60*1000,
	}); err != nil {
		t.Fatalf("ingest start event: %v", err)
	}
	rec, ok := svc.GetResume("SSIS-777", "")
	if !ok || rec.PositionSec != 1800 {
		t.Fatalf("expected saved 1800s preserved against start(1.2s), got %+v", rec)
	}
}
