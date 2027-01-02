package drive_test

import (
	"testing"
	"time"

	"dbemby-115/internal/drive"
)

func TestParseCookieCredential(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantUID string
		wantCID string
		wantSED string
		wantKID string
		wantErr bool
	}{
		{
			name:    "full browser header with trailing semicolon and base64 padding",
			input:   "Cookie: acw_tc=abc123==; UID=123_A1_999; CID=cidval; SEID=seidval; KID=kidval; other=1;",
			wantUID: "123_A1_999", wantCID: "cidval", wantSED: "seidval", wantKID: "kidval",
		},
		{
			name:    "newline separated without KID",
			input:   "uid=100_B2_1\ncid=c2\nseid=s2\n",
			wantUID: "100_B2_1", wantCID: "c2", wantSED: "s2", wantKID: "",
		},
		{
			name:    "json format",
			input:   `{"UID":"u3","CID":"c3","SEID":"s3","KID":"k3"}`,
			wantUID: "u3", wantCID: "c3", wantSED: "s3", wantKID: "k3",
		},
		{
			name:    "missing SEID rejected cleanly",
			input:   "UID=u4; CID=c4;",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cr, err := drive.ParseCookieCredential(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", cr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if cr.UID != tc.wantUID || cr.CID != tc.wantCID || cr.SEID != tc.wantSED || cr.KID != tc.wantKID {
				t.Fatalf("got %+v, want UID=%s CID=%s SEID=%s KID=%s", cr, tc.wantUID, tc.wantCID, tc.wantSED, tc.wantKID)
			}
		})
	}
}

func TestEvaluateDirectLanding(t *testing.T) {
	const gb = int64(1024 * 1024 * 1024)
	t0 := time.Date(2026, 12, 29, 18, 30, 0, 0, time.UTC)

	t.Run("Case A: instant-complete single movie matches >=98% declared size immediately", func(t *testing.T) {
		task := drive.OfflineTask{InfoHash: "aaa", Size: 6*gb + 2*1024*1024, Status: 1}
		files := []drive.FileItem{
			{ID: "1", Name: "JUR-143.mp4", Size: 6 * gb},
			{ID: "2", Name: "poster.jpg", Size: 2 * 1024 * 1024},
		}
		done, _, _, total, maxV := drive.EvaluateDirectLanding(task, files, "", time.Time{}, t0)
		if !done {
			t.Fatalf("expected instant completion match, got done=false (total=%d maxV=%d)", total, maxV)
		}
	})

	t.Run("Case A: START-671 failed 99% torrent with only junk files strictly rejected", func(t *testing.T) {
		task := drive.OfflineTask{InfoHash: "bbb", Size: 12 * gb, Status: 1, Percent: 99}
		files := []drive.FileItem{
			{ID: "1", Name: "ad.txt", Size: 1404},
			{ID: "2", Name: "cover.jpg", Size: 982720},
			{ID: "3", Name: "bbs.html", Size: 48334},
		}
		done, _, _, _, _ := drive.EvaluateDirectLanding(task, files, "", time.Time{}, t0)
		if done {
			t.Fatalf("junk-only partial torrent MUST NOT be promoted as finished")
		}
	})

	t.Run("Case A: multi-part torrent with only Part 1 landed strictly rejected", func(t *testing.T) {
		task := drive.OfflineTask{InfoHash: "ccc", Size: 6 * gb, Status: 1}
		files := []drive.FileItem{
			{ID: "1", Name: "JUR-999-cd1.mp4", Size: 3 * gb},
		}
		done, _, _, _, _ := drive.EvaluateDirectLanding(task, files, "", time.Time{}, t0)
		if done {
			t.Fatalf("half-landed multi-part torrent (50%%) MUST NOT be promoted as finished")
		}

		// Once Part 2 also lands -> 100% -> immediately done!
		files = append(files, drive.FileItem{ID: "2", Name: "JUR-999-cd2.mp4", Size: 3 * gb})
		done2, _, _, _, _ := drive.EvaluateDirectLanding(task, files, "", time.Time{}, t0.Add(time.Second))
		if !done2 {
			t.Fatalf("fully landed 2-part torrent should promote to finished")
		}
	})

	t.Run("Case B: task.Size==0 requires large video AND >=700ms identical snapshot stability", func(t *testing.T) {
		task := drive.OfflineTask{InfoHash: "ddd", Size: 0, Status: 0}
		files := []drive.FileItem{
			{ID: "1", Name: "JUR-863.mp4", Size: 5 * gb},
			{ID: "2", Name: "info.txt", Size: 512},
		}
		// Probe 1: records signature, NOT done yet!
		done1, sig1, st1, _, _ := drive.EvaluateDirectLanding(task, files, "", time.Time{}, t0)
		if done1 {
			t.Fatalf("Case B must wait for stability window on first probe")
		}
		// Probe 2 at +300ms: still < 700ms -> NOT done yet!
		done2, sig2, st2, _, _ := drive.EvaluateDirectLanding(task, files, sig1, st1, t0.Add(300*time.Millisecond))
		if done2 {
			t.Fatalf("Case B must not trigger before 700ms stability window")
		}
		// Probe 3 at +800ms: identical sig & >=700ms -> DONE!
		done3, _, _, _, _ := drive.EvaluateDirectLanding(task, files, sig2, st2, t0.Add(800*time.Millisecond))
		if !done3 {
			t.Fatalf("Case B should promote after >=700ms stable >=300MB video snapshot")
		}
	})

	t.Run("Case B: task.Size==0 with only small junk files rejected even after 5s", func(t *testing.T) {
		task := drive.OfflineTask{InfoHash: "eee", Size: 0, Status: 0}
		files := []drive.FileItem{
			{ID: "1", Name: "sample.jpg", Size: 2 * 1024 * 1024},
		}
		done1, sig1, st1, _, _ := drive.EvaluateDirectLanding(task, files, "", time.Time{}, t0)
		done2, _, _, _, _ := drive.EvaluateDirectLanding(task, files, sig1, st1, t0.Add(5*time.Second))
		if done1 || done2 {
			t.Fatalf("small junk files must never satisfy Case B")
		}
	})

	t.Run("Unlisted synthetic task carrying KnownSize from poll 1 completes immediately without stability wait", func(t *testing.T) {
		// Reproduces SNOS-465/458/529 where poll 1 saw size=7GB (0 files yet),
		// then poll 2 task temporarily disappeared from task_lists while full 7GB landed.
		synthetic := drive.OfflineTask{InfoHash: "fff", Name: "SNOS-465", Size: 7 * gb, WPPathID: "cid-465"}
		files := []drive.FileItem{
			{ID: "1", Name: "SNOS-465.mp4", Size: 7 * gb},
		}
		done, _, _, total, maxV := drive.EvaluateDirectLanding(synthetic, files, "", time.Time{}, t0)
		if !done || total != 7*gb || maxV != 7*gb {
			t.Fatalf("unlisted task with KnownSize should trigger Case A immediately: done=%v total=%d maxV=%d", done, total, maxV)
		}
	})
}
