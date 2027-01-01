package media_test

import (
	"path/filepath"
	"testing"

	"dbemby-115/internal/media"
)

func TestExtractCode_StripsAdDomainsAndDetectsAllVR(t *testing.T) {
	// Audit #4: domain prefix stripping matches userscript
	cases := map[string]string{
		"avfan10.com@juvr00221.part1.mp4":        "JUVR-00221",
		"[44x.me]ABP-368.mp4":                    "ABP-368",
		"woshimo12@www.SexInSex.net@ANX-011.mp4": "ANX-011",
		"https.site.com_JUR-963.mkv":             "JUR-963",
		"1PON-010123-001.mp4":                    "1PON-010123-001",
		"CARIB-010123-001.mp4":                   "CARIB-010123-001",
		"10MUSUME-010123-01.mp4":                 "10MUSUME-010123-01",
	}
	for raw, want := range cases {
		if got := media.ExtractCode(raw); got != want {
			t.Fatalf("ExtractCode(%q) = %q, want %q", raw, got, want)
		}
	}

	// Audit #1: DetectIsVR covers BOTH suffix-VR (SIVR/DSVR/3DSVR) AND prefix-VR (VRKM/VRTM)!
	for _, vr := range []string{"VRKM-1694", "VRTM-500", "SIVR-381", "DSVR-1650", "3DSVR-1650", "KIWVR-349", "VR-001"} {
		if !media.DetectIsVR(vr, vr+".mp4") {
			t.Fatalf("DetectIsVR(%q) should be true", vr)
		}
	}
	if !media.DetectIsVR("SSIS-001", "SSIS-001_180_LR.mp4") {
		t.Fatal("DetectIsVR(SSIS-001_180_LR.mp4) should be true")
	}
	for _, flat := range []string{"JUR-963", "MIDV-777", "JUMS-198", "STARS-804"} {
		if media.DetectIsVR(flat, flat+".mp4") {
			t.Fatalf("DetectIsVR(%q) should be false", flat)
		}
	}
	if media.DetectIsVR("SSIS-001", "SSIS-001_180_min.mp4") {
		t.Fatal("DetectIsVR(SSIS-001_180_min.mp4) must NOT false-positive as VR")
	}
}

func TestStore_IncrementalMemoryUpdateAndWALCheckpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "media.db")
	st, err := media.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	// Insert multi-part VRKM (prefix-VR) and verify O(k) RAM index + ordering + auto isVr
	saved, err := st.UpsertItems([]media.Item{
		{PickCode: "pc2", Code: "VRKM-1694", FileName: "VRKM-1694-CD2.mp4", WebDAVPath: "/nsfw/dbemby/V/VRKM-1694/VRKM-1694-CD2.mp4", FileSize: 4000, PartIndex: 2},
		{PickCode: "pc1", Code: "VRKM-1694", FileName: "VRKM-1694-CD1.mp4", WebDAVPath: "/nsfw/dbemby/V/VRKM-1694/VRKM-1694-CD1.mp4", FileSize: 3000, PartIndex: 1},
	})
	if err != nil || len(saved) != 2 {
		t.Fatalf("UpsertItems failed: err=%v saved=%+v", err, saved)
	}
	if !saved[0].IsVR || !saved[1].IsVR {
		t.Fatalf("expected VRKM-1694 items to have IsVR=true: %+v", saved)
	}
	got := st.LookupByCode("VRKM-01694")
	if len(got) != 2 || got[0].PickCode != "pc1" || got[1].PickCode != "pc2" {
		t.Fatalf("expected sorted CD1 then CD2 via canonical lookup, got %+v", got)
	}

	// Update pc1 to a different code and confirm old bucket is cleaned
	if _, err := st.UpsertItems([]media.Item{
		{PickCode: "pc1", Code: "JUR-952", FileName: "JUR-952.mp4", WebDAVPath: "/nsfw/dbemby/J/JUR-952/JUR-952.mp4", FileSize: 5000},
	}); err != nil {
		t.Fatalf("re-upsert failed: %v", err)
	}
	if rem := st.LookupByCode("VRKM-1694"); len(rem) != 1 || rem[0].PickCode != "pc2" {
		t.Fatalf("expected old VRKM-1694 bucket updated cleanly, got %+v", rem)
	}
	if jur := st.LookupByCode("JUR-952"); len(jur) != 1 || jur[0].PickCode != "pc1" {
		t.Fatalf("expected JUR-952 indexed incrementally, got %+v", jur)
	}

	// Delete pc2 and confirm bucket disappears cleanly
	if ok, err := st.DeletePickCode("pc2"); err != nil || !ok {
		t.Fatalf("DeletePickCode failed: ok=%v err=%v", ok, err)
	}
	if rem := st.LookupByCode("VRKM-1694"); len(rem) != 0 {
		t.Fatalf("expected VRKM-1694 removed, got %+v", rem)
	}
	if err := st.CheckpointWAL(); err != nil {
		t.Fatalf("CheckpointWAL failed: %v", err)
	}

	// PruneUnderPrefixBefore must protect recently pushed items (UpdatedAt >= cutoffSec)
	savedNew, err := st.UpsertItems([]media.Item{
		{PickCode: "pc_fresh", Code: "MIDV-900", FileName: "MIDV-900.mp4", WebDAVPath: "/nsfw/dbemby/M/MIDV-900/MIDV-900.mp4", FileSize: 3000},
	})
	if err != nil || len(savedNew) != 1 {
		t.Fatalf("seed pc_fresh failed: %v", err)
	}
	pruned, err := st.PruneUnderPrefixBefore("/nsfw/dbemby", map[string]struct{}{}, savedNew[0].UpdatedAt-1)
	if err != nil {
		t.Fatalf("PruneUnderPrefixBefore: %v", err)
	}
	if pruned != 0 || len(st.LookupByCode("MIDV-900")) != 1 {
		t.Fatalf("expected fresh item protected from concurrent sync prune, pruned=%d", pruned)
	}
}
