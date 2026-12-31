package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestQuickSeekAndInstantCloseAlignment(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "playlog.db"))
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer store.Close()
	ts := httptest.NewServer(newHandler(store))
	defer ts.Close()

	post := func(path string, body any) map[string]any {
		b, _ := json.Marshal(body)
		resp, err := http.Post(ts.URL+path, "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("POST %s failed: err=%v status=%v", path, err, resp)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}

	// Scenario 1: Rapid seek + instant close where close (seq=5) arrives BEFORE delayed seek (seq=4)!
	post("/api/playlog/report", PlayEvent{
		EventID: "ev-close-5", SessionID: "s1", Seq: 5, Event: "close",
		Code: "JUR-952", PickCode: "pc952", FileName: "JUR-952.mp4",
		SourceURL: "http://192.168.1.164:11513/p/pc952/JUR-952.mp4",
		PositionSec: 1842, DurationSec: 7200, WatchedSec: 4.5, SeekCount: 6, ClientTSMs: 2000,
	})
	// Delayed earlier seek packet arrives 30ms later -> MUST NOT roll back position from 1842 to 900!
	resOld := post("/api/playlog/report", PlayEvent{
		EventID: "ev-seek-4", SessionID: "s1", Seq: 4, Event: "seek",
		Code: "JUR-952", PickCode: "pc952", FileName: "JUR-952.mp4",
		PositionSec: 900, DurationSec: 7200, WatchedSec: 3.0, SeekCount: 5, ClientTSMs: 1950,
	})
	if resOld["applied"] != false {
		t.Fatalf("expected stale out-of-order seq=4 to be ignored, got %+v", resOld)
	}

	// Duplicate spool replay of ev-close-5 must be idempotent
	resDup := post("/api/playlog/report", PlayEvent{
		EventID: "ev-close-5", SessionID: "s1", Seq: 5, Event: "close",
		Code: "JUR-952", PickCode: "pc952", PositionSec: 1842, DurationSec: 7200, WatchedSec: 4.5, ClientTSMs: 2000,
	})
	if resDup["duplicate"] != true {
		t.Fatalf("expected duplicate=true, got %+v", resDup)
	}

	rec, ok := store.GetResume("JUR-952", "pc952")
	if !ok {
		t.Fatal("expected JUR-952 resume record")
	}
	if rec.PositionSec != 1842 || rec.Status != "quick_preview" || rec.LastSeekCount != 6 || rec.PlayCount != 1 {
		t.Fatalf("unexpected aligned quick-close record: %+v", rec)
	}

	// Scenario 2: Meaningful watching session via batch spool flush -> transitions to in_progress & enables resume
	post("/api/playlog/batch", map[string]any{
		"events": []PlayEvent{
			{EventID: "s2-1", SessionID: "s2", Seq: 1, Event: "start", Code: "MIDV-777", PickCode: "pc777", FileName: "MIDV-777.mp4", PositionSec: 0, DurationSec: 8000, WatchedSec: 0, ClientTSMs: 3000},
			{EventID: "s2-2", SessionID: "s2", Seq: 2, Event: "close", Code: "MIDV-777", PickCode: "pc777", FileName: "MIDV-777.mp4", PositionSec: 2500, DurationSec: 8000, WatchedSec: 180, SeekCount: 2, ClientTSMs: 4000},
		},
	})
	resp, err := http.Get(ts.URL + "/api/playlog/resume?code=MIDV-777")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("resume query failed: %v", err)
	}
	var resResume map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&resResume)
	resp.Body.Close()
	if resResume["shouldResume"] != true || resResume["positionSec"] != float64(2500) || resResume["status"] != "in_progress" {
		t.Fatalf("unexpected resume response: %+v", resResume)
	}

	// Scenario 3: Re-opening MIDV-777 emits start(pos=0) -> MUST NOT wipe saved 2500s progress!
	post("/api/playlog/report", PlayEvent{
		EventID: "s3-start", SessionID: "s3", Seq: 1, Event: "start",
		Code: "MIDV-777", PickCode: "pc777", PositionSec: 0, DurationSec: 8000, WatchedSec: 0, ClientTSMs: 5000,
	})
	rec3, ok := store.GetResume("MIDV-777", "pc777")
	if !ok || rec3.PositionSec != 2500 || rec3.Status != "in_progress" {
		t.Fatalf("start(pos=0) must preserve previous 2500s progress, got %+v", rec3)
	}
}
