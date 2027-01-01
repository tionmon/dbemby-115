package push_test

import (
	"reflect"
	"testing"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/push"
)

func vfile(id, parentID, name string, gb float64) drive.FileItem {
	return drive.FileItem{
		ID:       id,
		ParentID: parentID,
		Name:     name,
		Size:     int64(gb * 1024 * 1024 * 1024),
		PickCode: "pc_" + id,
	}
}

func keptMap(plan *push.SelectionPlan) map[string]string {
	out := make(map[string]string, len(plan.Videos))
	for _, v := range plan.Videos {
		out[v.File.ID] = v.TargetName
	}
	return out
}

func droppedIDs(plan *push.SelectionPlan) []string {
	out := make([]string, 0, len(plan.DedupDropped))
	for _, f := range plan.DedupDropped {
		out = append(out, f.ID)
	}
	return out
}

func TestSelectFiles_VRMultiVersionAndSafetyGuards(t *testing.T) {
	t.Run("1. VR_8K01/4K01/8K02/4K02 attached format keeps 8K CD1/CD2 and drops 4K", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("f1", "dir1", "SIVR-381_VR_4K01.mp4", 4.2),
			vfile("f2", "dir1", "SIVR-381_VR_8K01.mp4", 9.5),
			vfile("f3", "dir1", "SIVR-381_VR_4K02.mp4", 4.5),
			vfile("f4", "dir1", "SIVR-381_VR_8K02.mp4", 9.8),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"f2": "SIVR-381-CD1.mp4",
			"f4": "SIVR-381-CD2.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v (warnings=%v)", keptMap(plan), want, plan.Warnings)
		}
		if len(plan.DedupDropped) != 2 || !plan.MultiPart || plan.PartCount != 2 {
			t.Fatalf("expected 2 dedup dropped & 2 parts, got dropped=%v parts=%d", droppedIDs(plan), plan.PartCount)
		}
	})

	t.Run("2. DMM official vrv18k1/vrv14k1/vrv18k2/vrv14k2 zero-padded code", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("a1", "d", "sivr00381vrv14k1.mp4", 4.0),
			vfile("a2", "d", "sivr00381vrv14k2.mp4", 4.1),
			vfile("a3", "d", "sivr00381vrv18k1.mp4", 9.2),
			vfile("a4", "d", "sivr00381vrv18k2.mp4", 9.4),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"a3": "SIVR-381-CD1.mp4",
			"a4": "SIVR-381-CD2.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("3. DMM VR 8K + HQ + SP (Smartphone low-res) keeps 8K, SP NOT misread as explicit episode", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("s1", "d", "sivr00381_sp_01.mp4", 1.5),
			vfile("h1", "d", "sivr00381_hq_01.mp4", 4.5),
			vfile("k1", "d", "sivr00381_8k_01_180_LR.mp4", 10.2),
			vfile("s2", "d", "sivr00381_sp_02.mp4", 1.6),
			vfile("h2", "d", "sivr00381_hq_02.mp4", 4.6),
			vfile("k2", "d", "sivr00381_8k_02_180_LR.mp4", 10.5),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"k1": "SIVR-381-CD1_180_LR.mp4",
			"k2": "SIVR-381-CD2_180_LR.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
		if len(plan.DedupDropped) != 4 {
			t.Fatalf("expected 4 dropped (hq+sp), got %d", len(plan.DedupDropped))
		}
	})

	t.Run("4. Single-episode 8K + 4K + 2K deduplicates to single file WITHOUT -CD1", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("v2k", "d", "SIVR-381_2K_180_LR.mp4", 2.5),
			vfile("v4k", "d", "SIVR-381_4K_180_LR.mp4", 5.2),
			vfile("v8k", "d", "SIVR-381_8K_180_LR.mp4", 11.4),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{"v8k": "SIVR-381_180_LR.mp4"}
		if !reflect.DeepEqual(keptMap(plan), want) || plan.MultiPart {
			t.Fatalf("kept=%+v multiPart=%v, want=%+v", keptMap(plan), plan.MultiPart, want)
		}
	})

	t.Run("5. VR + 2D coexistence (even VR 2-part + single 2D) drops 2D and keeps VR only", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("vr1", "d", "SIVR-381_VR_8K01_180_LR.mp4", 8.5),
			vfile("vr2", "d", "SIVR-381_VR_8K02_180_LR.mp4", 8.7),
			vfile("f2d", "d", "SIVR-381_2D_1080p.mp4", 3.4),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"vr1": "SIVR-381-CD1_180_LR.mp4",
			"vr2": "SIVR-381-CD2_180_LR.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
		if len(plan.DedupDropped) != 1 || plan.DedupDropped[0].ID != "f2d" {
			t.Fatalf("expected 2D file dropped, got %v", droppedIDs(plan))
		}
	})

	t.Run("6. Subfolder split (8K/01.mp4 vs 4K/01.mp4) using parentHints", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("k1", "dir_8k", "SIVR-381-01.mp4", 9.5),
			vfile("k2", "dir_8k", "SIVR-381-02.mp4", 9.6),
			vfile("l1", "dir_4k", "SIVR-381-01.mp4", 4.1),
			vfile("l2", "dir_4k", "SIVR-381-02.mp4", 4.3),
		}
		hints := map[string]string{
			"dir_8k": "SIVR-381/8K",
			"dir_4k": "SIVR-381/4K",
		}
		plan, err := push.SelectFilesWithHints(files, "SIVR-381", push.DefaultMinSizeBytes, hints)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"k1": "SIVR-381-CD1.mp4",
			"k2": "SIVR-381-CD2.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("7. Cross-version missing-part protection: 8K has part1 only, 4K has part1+part2 -> keeps 8K01 + 4K02!", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("k1", "d", "SIVR-381_VR_8K01.mp4", 9.5),
			vfile("l1", "d", "SIVR-381_VR_4K01.mp4", 4.2),
			vfile("l2", "d", "SIVR-381_VR_4K02.mp4", 4.5),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"k1": "SIVR-381-CD1.mp4",
			"l2": "SIVR-381-CD2.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("8. Multi-angle / making bonus strictly protected from deletion", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("m8", "d", "SIVR-381_8K_180_LR.mp4", 10.0),
			vfile("m4", "d", "SIVR-381_4K_180_LR.mp4", 4.5),
			vfile("mk", "d", "SIVR-381_making_2D.mp4", 2.1),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		km := keptMap(plan)
		if km["m8"] != "SIVR-381_180_LR.mp4" || km["mk"] == "" {
			t.Fatalf("expected 8K main AND making bonus both kept (4K dropped), got %+v", km)
		}
		if _, has4k := km["m4"]; has4k {
			t.Fatalf("4K main duplicate should be dropped, got %+v", km)
		}
	})

	t.Run("9. Multi-cam (cam1 vs cam2) strictly preserved without deleting either", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("c1", "d", "SIVR-381_cam1_8K_180_LR.mp4", 8.0),
			vfile("c2", "d", "SIVR-381_cam2_8K_180_LR.mp4", 7.8),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(plan.Videos) != 2 || len(plan.DedupDropped) != 0 {
			t.Fatalf("cam1 and cam2 MUST both be kept, got videos=%+v dropped=%v", keptMap(plan), droppedIDs(plan))
		}
	})

	t.Run("10. Projection 180_LR does NOT clobber bare part 1/2, and zero-padded SIVR-00088 does NOT become CD88", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("p1", "d", "SIVR-00088-1_180_LR.mp4", 6.1),
			vfile("p2", "d", "SIVR-00088-2_180_LR.mp4", 6.4),
		}
		plan, err := push.SelectFiles(files, "SIVR-088", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"p1": "SIVR-088-CD1_180_LR.mp4",
			"p2": "SIVR-088-CD2_180_LR.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("11. Same resolution 8K 60fps beats 8K 30fps, and MKX200 projection preserved on winner", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("f30", "d", "SIVR-381_8K_30fps_180_LR.mp4", 8.0),
			vfile("f60", "d", "SIVR-381_8K_60fps_MKX200.mp4", 9.5),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{"f60": "SIVR-381_MKX200.mp4"}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("12. Merged low-res 4K.mp4 alongside 8K01+8K02 cleanly dropped; reverse (unnumbered 8K + split 4K01/4K02) conservatively kept!", func(t *testing.T) {
		// Safe direction: 8K01 + 8K02 + 4K.mp4 -> drop 4K.mp4
		files1 := []drive.FileItem{
			vfile("k1", "d", "SIVR-381_8K01.mp4", 9.0),
			vfile("k2", "d", "SIVR-381_8K02.mp4", 9.0),
			vfile("l0", "d", "SIVR-381_4K.mp4", 8.0),
		}
		p1, err := push.SelectFiles(files1, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want1 := map[string]string{"k1": "SIVR-381-CD1.mp4", "k2": "SIVR-381-CD2.mp4"}
		if !reflect.DeepEqual(keptMap(p1), want1) {
			t.Fatalf("p1 kept=%+v, want=%+v", keptMap(p1), want1)
		}

		// Conservative direction: unnumbered 8K + split 4K01/4K02 -> keep all (never risk 8K being Part 1 only!)
		files2 := []drive.FileItem{
			vfile("k0", "d", "SIVR-381_8K.mp4", 10.0),
			vfile("l1", "d", "SIVR-381_4K01.mp4", 4.5),
			vfile("l2", "d", "SIVR-381_4K02.mp4", 4.5),
		}
		p2, err := push.SelectFiles(files2, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(p2.Videos) != 3 || len(p2.DedupDropped) != 0 {
			t.Fatalf("conservative guard failed: should keep all 3 when 8K is unnumbered, got %+v", keptMap(p2))
		}
	})

	t.Run("13. Non-VR 2D movie + SP1 special episode keeps BOTH (SP not misclassified as low-res)", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("main", "d", "ABP-123.mp4", 5.2),
			vfile("sp1", "d", "ABP-123-SP1.mp4", 2.0),
		}
		plan, err := push.SelectFiles(files, "ABP-123", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(plan.Videos) != 2 || len(plan.DedupDropped) != 0 {
			t.Fatalf("non-VR SP1 must NOT be deleted, got kept=%+v dropped=%v", keptMap(plan), droppedIDs(plan))
		}
	})

	t.Run("14. Ambiguous duplicate filenames with NO quality/VR/fps clues conservatively kept (zero blind delete)", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("x1", "d", "ABP-999.mp4", 5.0),
			vfile("x2", "d", "ABP-999 (copy).mp4", 4.8),
		}
		plan, err := push.SelectFiles(files, "ABP-999", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(plan.Videos) != 2 || len(plan.DedupDropped) != 0 {
			t.Fatalf("ambiguous videos without version clues MUST both be kept, got %+v", keptMap(plan))
		}
	})

	t.Run("15. Pixel dimensions 7680x3840 beats 3840x1920 cleanly", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("lo", "d", "SIVR-381_3840x1920_180_LR.mp4", 4.5),
			vfile("hi", "d", "SIVR-381_7680x3840_180_LR.mp4", 10.5),
		}
		plan, err := push.SelectFiles(files, "SIVR-381", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{"hi": "SIVR-381_180_LR.mp4"}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("16. Shared release-group tag across all parts (LTX-01/LTX-02) produces clean CD1/CD2 without noise", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("l1", "d", "[44x.me]JUR-939-LTX-01.mp4", 4.0),
			vfile("l2", "d", "[44x.me]JUR-939-LTX-02.mp4", 4.2),
		}
		plan, err := push.SelectFiles(files, "JUR-939", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		want := map[string]string{
			"l1": "JUR-939-CD1.mp4",
			"l2": "JUR-939-CD2.mp4",
		}
		if !reflect.DeepEqual(keptMap(plan), want) {
			t.Fatalf("kept=%+v, want=%+v", keptMap(plan), want)
		}
	})

	t.Run("17. Non-VR 2D 1080p main + SP bonus keeps BOTH (SP only low-res in VR batches)", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("main", "d", "ABP-123-1080p.mp4", 5.8),
			vfile("sp", "d", "ABP-123-SP.mp4", 2.1),
		}
		plan, err := push.SelectFiles(files, "ABP-123", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(plan.Videos) != 2 || len(plan.DedupDropped) != 0 {
			t.Fatalf("2D 1080p + SP bonus MUST both be kept, got kept=%+v dropped=%v", keptMap(plan), droppedIDs(plan))
		}
	})

	t.Run("18. UTF-8 multi-byte uppercase expansion characters in filename never panic", func(t *testing.T) {
		files := []drive.FileItem{
			vfile("u1", "d", "ſıɐ_JUR-952_特典.mp4", 4.5),
			vfile("u2", "d", "JUR-952_ſıɐ_CD2.mp4", 4.2),
		}
		plan, err := push.SelectFiles(files, "JUR-952", push.DefaultMinSizeBytes)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(plan.Videos) != 2 {
			t.Fatalf("expected 2 videos kept without panic, got %+v", keptMap(plan))
		}
	})
}
