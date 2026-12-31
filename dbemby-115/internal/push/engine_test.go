package push_test

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
	"dbemby-115/internal/push"
)

const (
	gb = int64(1024) * 1024 * 1024
	mb = int64(1024) * 1024
)

type fakeDrive struct {
	mu           sync.Mutex
	dirs         map[string]bool
	children     map[string][]drive.FileItem
	offlineTasks []drive.OfflineTask
	createCalls  int
	addCalls     int
	delTaskCalls int
	moveCalls    int
	renameCalls  int
	batchRenames int
	delFileCalls int
	onAddOffline func(url, saveDirID string) (string, error)
}

func newFakeDrive() *fakeDrive {
	return &fakeDrive{
		dirs: map[string]bool{"0": true, "target": true},
		children: map[string][]drive.FileItem{
			"0":      {{ID: "target", Name: "TEST-001", IsDirectory: true, ParentID: "0"}},
			"target": {},
		},
	}
}

func (f *fakeDrive) addDir(parent, id, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirs[id] = true
	f.children[id] = []drive.FileItem{}
	f.children[parent] = append(f.children[parent], drive.FileItem{ID: id, ParentID: parent, Name: name, IsDirectory: true})
}

func (f *fakeDrive) addFile(parent, id, name string, size int64, pickCode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.children[parent] = append(f.children[parent], drive.FileItem{ID: id, ParentID: parent, Name: name, Size: size, PickCode: pickCode})
}

func (f *fakeDrive) Mode() string                                           { return "fake" }
func (f *fakeDrive) IsLoggedIn() bool                                       { return true }
func (f *fakeDrive) AuthStatus(context.Context) drive.AuthStatus            { return drive.AuthStatus{LoggedIn: true, Mode: "fake"} }
func (f *fakeDrive) SetCookie(context.Context, string, string) (drive.AuthStatus, error) { return drive.AuthStatus{LoggedIn: true}, nil }
func (f *fakeDrive) Logout() error                                          { return nil }
func (f *fakeDrive) StartQRCode(context.Context, string) (*drive.QRSessionState, error) { return nil, nil }
func (f *fakeDrive) PollQRCode(context.Context, string) (*drive.QRSessionState, *drive.AuthStatus, error) { return nil, nil, nil }
func (f *fakeDrive) FindFolderByPath(context.Context, string) (string, error) { return "target", nil }

func (f *fakeDrive) CreateFolderPath(_ context.Context, _, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	return "target", nil
}

func (f *fakeDrive) ListFiles(_ context.Context, cid string) ([]drive.FileItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.dirs[cid] {
		return nil, fmt.Errorf("not found %s", cid)
	}
	out := make([]drive.FileItem, len(f.children[cid]))
	copy(out, f.children[cid])
	return out, nil
}

func (f *fakeDrive) ListAllFiles(_ context.Context, cid string) ([]drive.FileItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []drive.FileItem
	var walk func(cur string)
	walk = func(cur string) {
		for _, it := range f.children[cur] {
			if it.IsDirectory {
				walk(it.ID)
			} else {
				out = append(out, it)
			}
		}
	}
	walk(cid)
	return out, nil
}

func (f *fakeDrive) GetFolderTree(context.Context, string, int) (*drive.FolderNode, error) {
	return &drive.FolderNode{CID: "target", Name: "TEST-001"}, nil
}
func (f *fakeDrive) GetFileDetail(_ context.Context, id string) (*drive.FileDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Walk parent map to return realistic FileName + Paths for resolveParentFolderHints!
	parentOf := make(map[string]string)
	nameOf := map[string]string{"0": "根目录"}
	for pid, items := range f.children {
		for _, it := range items {
			parentOf[it.ID] = pid
			nameOf[it.ID] = it.Name
		}
	}
	var chain []string
	cur := id
	for i := 0; i < 16; i++ {
		pid, ok := parentOf[cur]
		if !ok || pid == "" || pid == "0" {
			break
		}
		if nm := nameOf[pid]; nm != "" {
			chain = append([]string{nm}, chain...)
		}
		cur = pid
	}
	nm := nameOf[id]
	if nm == "" {
		nm = id
	}
	return &drive.FileDetail{FileID: id, FileName: nm, IsDirectory: f.dirs[id], Paths: chain}, nil
}

func (f *fakeDrive) AddOfflineDownload(_ context.Context, u, saveDir string) (string, error) {
	f.mu.Lock()
	f.addCalls++
	cb := f.onAddOffline
	f.mu.Unlock()
	if cb != nil {
		return cb(u, saveDir)
	}
	return push.MagnetInfoHash(u), nil
}

func (f *fakeDrive) ListOfflineTasks(_ context.Context, _ int) (*drive.OfflineListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]drive.OfflineTask, len(f.offlineTasks))
	copy(out, f.offlineTasks)
	return &drive.OfflineListResult{Tasks: out, Quota: 100}, nil
}

func (f *fakeDrive) DeleteOfflineTask(_ context.Context, _ string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delTaskCalls++
	return nil
}

func (f *fakeDrive) UploadFile(_ context.Context, _ string, _ string, _ []byte) error {
	return nil
}

func (f *fakeDrive) MoveFiles(_ context.Context, fileIDs []string, toCID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.moveCalls++
	want := make(map[string]bool, len(fileIDs))
	for _, id := range fileIDs {
		want[id] = true
	}
	for pid, items := range f.children {
		if pid == toCID {
			continue
		}
		var kept []drive.FileItem
		for _, it := range items {
			if want[it.ID] {
				for _, existing := range f.children[toCID] {
					if existing.Name == it.Name {
						return fmt.Errorf("move collision: %s already exists in %s", it.Name, toCID)
					}
				}
				it.ParentID = toCID
				f.children[toCID] = append(f.children[toCID], it)
			} else {
				kept = append(kept, it)
			}
		}
		f.children[pid] = kept
	}
	return nil
}

func (f *fakeDrive) RenameFile(_ context.Context, fid, newName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renameCalls++
	for pid, items := range f.children {
		for i := range items {
			if items[i].ID == fid {
				for j := range items {
					if j != i && items[j].Name == newName {
						return fmt.Errorf("duplicate filename %s in %s", newName, pid)
					}
				}
				items[i].Name = newName
				f.children[pid] = items
				return nil
			}
		}
	}
	return fmt.Errorf("not found %s", fid)
}

func (f *fakeDrive) BatchRename(_ context.Context, renames map[string]string) error {
	f.mu.Lock()
	f.batchRenames++
	f.mu.Unlock()
	for id, name := range renames {
		if err := f.RenameFile(context.Background(), id, name); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeDrive) DeleteFiles(_ context.Context, fileIDs []string, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delFileCalls++
	want := make(map[string]bool, len(fileIDs))
	for _, id := range fileIDs {
		want[id] = true
		delete(f.dirs, id)
		delete(f.children, id)
	}
	for pid, items := range f.children {
		var kept []drive.FileItem
		for _, it := range items {
			if !want[it.ID] {
				kept = append(kept, it)
			}
		}
		f.children[pid] = kept
	}
	return nil
}

func (f *fakeDrive) GetDownloadURL(_ context.Context, pc, ua string) (*drive.DownloadResult, error) {
	return &drive.DownloadResult{
		URL:      "https://cdn.115.test/" + pc + "?t=9999999999",
		PickCode: pc,
		Headers:  http.Header{"User-Agent": {ua}},
	}, nil
}

func TestRunPush_DeepNestedLiftAndEarlyReady(t *testing.T) {
	fd := newFakeDrive()
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fd.onAddOffline = func(_, _ string) (string, error) {
		fd.addDir("target", "dirA", "A")
		fd.addDir("dirA", "dirB", "B")
		fd.addDir("dirB", "dirC", "C")
		fd.addFile("dirA", "j1", "promo.mp4", 15*mb, "pcj1")
		fd.addFile("dirB", "j2", "sub.srt", 4096, "pcj2")
		fd.addFile("dirC", "vid1", "ad.com@WRONG-999.mkv", 6*gb, "pcvid1")
		fd.offlineTasks = []drive.OfflineTask{{InfoHash: hash, Name: "A", Status: 2, DisplayStatus: "finished", Percent: 100, WPPathID: "target"}}
		return hash, nil
	}

	var readyItems []media.Item
	res, err := push.RunPush(context.Background(), fd, push.PushRequest{
		Code:         "TEST-001",
		Magnet:       "magnet:?xt=urn:btih:" + hash,
		Root:         "nsfw/dbemby",
		MinSizeBytes: gb,
		InitialDelay: 0,
		PollDelays:   []time.Duration{5 * time.Millisecond},
		OnFilesReady: func(items []media.Item) { readyItems = items },
	})
	if err != nil {
		t.Fatalf("RunPush failed: %v", err)
	}
	if res.Suspended || !res.CleanupOK || !res.OfflineTaskDeleted {
		t.Fatalf("unexpected push result: %+v", res)
	}
	if len(readyItems) != 1 || readyItems[0].PickCode != "pcvid1" || readyItems[0].FileName != "TEST-001.mkv" {
		t.Fatalf("unexpected readyItems: %+v", readyItems)
	}
	top, _ := fd.ListFiles(context.Background(), "target")
	if len(top) != 1 || top[0].Name != "TEST-001.mkv" || top[0].IsDirectory {
		t.Fatalf("expected clean single TEST-001.mkv in target, got %+v", top)
	}
}

func TestRunPush_SlowSuspendAndCheckpointResume(t *testing.T) {
	fd := newFakeDrive()
	hash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	fd.onAddOffline = func(_, _ string) (string, error) {
		fd.offlineTasks = []drive.OfflineTask{{InfoHash: hash, Name: "SlowPack", Status: 1, DisplayStatus: "downloading", Percent: 12.5, WPPathID: "target"}}
		return hash, nil
	}

	// Phase 1: Suspends cleanly after 35ms without deleting offline task!
	res1, err := push.RunPush(context.Background(), fd, push.PushRequest{
		Code:         "TEST-001",
		Magnet:       "magnet:?xt=urn:btih:" + hash,
		Root:         "nsfw/dbemby",
		MinSizeBytes: gb,
		SuspendAfter: 35 * time.Millisecond,
		InitialDelay: 0,
		PollDelays:   []time.Duration{10 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("Phase 1 failed: %v", err)
	}
	if !res1.Suspended || res1.Checkpoint == nil || fd.delTaskCalls != 0 || fd.addCalls != 1 {
		t.Fatalf("expected clean suspend with checkpoint, got %+v (del=%d add=%d)", res1, fd.delTaskCalls, fd.addCalls)
	}

	// Phase 2: Offline finishes later -> resume from checkpoint -> 0 duplicate createFolderPath / addOfflineDownload!
	fd.addFile("target", "vid2", "TEST-001.mp4", 5*gb, "pcvid2")
	fd.addFile("target", "junk2", "ad.txt", 100, "pcjunk2")
	finishedTask := drive.OfflineTask{InfoHash: hash, Name: "SlowPack", Status: 2, DisplayStatus: "finished", Percent: 100, WPPathID: "target"}
	res2, err := push.RunPush(context.Background(), fd, push.PushRequest{
		Code:             "TEST-001",
		Magnet:           "magnet:?xt=urn:btih:" + hash,
		Root:             "nsfw/dbemby",
		MinSizeBytes:     gb,
		ResumeCheckpoint: res1.Checkpoint,
		PreResolvedTask:  &finishedTask,
	})
	if err != nil {
		t.Fatalf("Phase 2 resume failed: %v", err)
	}
	if res2.Suspended || !res2.CleanupOK || fd.createCalls != 1 || fd.addCalls != 1 || fd.delTaskCalls != 1 {
		t.Fatalf("resume duplicated calls or failed cleanup: create=%d add=%d delTask=%d res=%+v", fd.createCalls, fd.addCalls, fd.delTaskCalls, res2)
	}
}

func TestSelectFiles_StrictAbortAndMultiPart(t *testing.T) {
	// Strict abort when nothing >= 1GB
	_, err := push.SelectFiles([]drive.FileItem{{ID: "1", Name: "TEST-001.mp4", Size: 500 * mb}}, "TEST-001", gb)
	if err == nil {
		t.Fatal("expected strict abort error when no file >= threshold")
	}

	// Multi-P with VR tag
	plan, err := push.SelectFiles([]drive.FileItem{
		{ID: "p2", Name: "s123.com@SIVR-381_part2_180_LR.mp4", Size: 4 * gb, PickCode: "pc2"},
		{ID: "p1", Name: "s123.com@SIVR-381_part1_180_LR.mp4", Size: 4 * gb, PickCode: "pc1"},
		{ID: "j1", Name: "SIVR-381.srt", Size: 8000, PickCode: "pcj"},
	}, "SIVR-381", gb)
	if err != nil {
		t.Fatalf("multi-part select failed: %v", err)
	}
	if !plan.MultiPart || len(plan.Videos) != 2 || plan.Videos[0].TargetName != "SIVR-381-CD1_180_LR.mp4" || plan.Videos[1].TargetName != "SIVR-381-CD2_180_LR.mp4" || len(plan.Junk) != 1 {
		t.Fatalf("unexpected multi-part plan: %+v", plan)
	}
}

func TestRunPush_FlatCollisionWithSmallJunk(t *testing.T) {
	fd := newFakeDrive()
	hash := "cccccccccccccccccccccccccccccccccccccccc"
	fd.onAddOffline = func(_, _ string) (string, error) {
		fd.addFile("target", "vid-main", "TEST-001-HD.mp4", 5*gb, "pcmain")
		fd.addFile("target", "junk-dup", "TEST-001.mp4", 30*mb, "pcjunk")
		fd.offlineTasks = []drive.OfflineTask{{InfoHash: hash, Name: "TEST-001", Status: 2, DisplayStatus: "finished", Percent: 100, WPPathID: "target"}}
		return hash, nil
	}
	var ready []media.Item
	res, err := push.RunPush(context.Background(), fd, push.PushRequest{
		Code:         "TEST-001",
		Magnet:       "magnet:?xt=urn:btih:" + hash,
		Root:         "nsfw/dbemby",
		MinSizeBytes: gb,
		InitialDelay: 0,
		PollDelays:   []time.Duration{5 * time.Millisecond},
		OnFilesReady: func(items []media.Item) { ready = items },
	})
	if err != nil {
		t.Fatalf("flat junk collision push failed: %v", err)
	}
	if !res.CleanupOK || len(ready) != 1 || ready[0].FileName != "TEST-001.mp4" {
		t.Fatalf("unexpected result: res=%+v ready=%+v", res, ready)
	}
	top, _ := fd.ListFiles(context.Background(), "target")
	if len(top) != 1 || top[0].ID != "vid-main" || top[0].Name != "TEST-001.mp4" {
		t.Fatalf("expected only vid-main renamed to TEST-001.mp4, got %+v", top)
	}
}

func TestMagnetInfoHash_HexAndBase32(t *testing.T) {
	hexHash := push.MagnetInfoHash("magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=test")
	if hexHash != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Fatalf("unexpected hex hash: %q", hexHash)
	}
	// Base32 of 20 zero bytes is 32 'A's -> 40 '0's in hex
	b32Hash := push.MagnetInfoHash("magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	if b32Hash != "0000000000000000000000000000000000000000" {
		t.Fatalf("unexpected base32->hex hash: %q", b32Hash)
	}
}

func TestRunPush_NestedVideoCollidesWithTopLevelJunk(t *testing.T) {
	fd := newFakeDrive()
	hash := "dddddddddddddddddddddddddddddddddddddddd"
	fd.onAddOffline = func(_, _ string) (string, error) {
		fd.addDir("target", "dirSub", "Sub")
		fd.addFile("dirSub", "vid-sub", "TEST-001.mp4", 6*gb, "pcsub")
		fd.addFile("target", "junk-top", "TEST-001.mp4", 20*mb, "pctopjunk")
		fd.offlineTasks = []drive.OfflineTask{{InfoHash: hash, Name: "Pack", Status: 2, DisplayStatus: "finished", Percent: 100, WPPathID: "target"}}
		return hash, nil
	}
	res, err := push.RunPush(context.Background(), fd, push.PushRequest{
		Code:         "TEST-001",
		Magnet:       "magnet:?xt=urn:btih:" + hash,
		Root:         "nsfw/dbemby",
		MinSizeBytes: gb,
		InitialDelay: 0,
		PollDelays:   []time.Duration{5 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("nested vs top-level junk collision failed: %v", err)
	}
	top, _ := fd.ListFiles(context.Background(), "target")
	if !res.CleanupOK || len(top) != 1 || top[0].ID != "vid-sub" || top[0].Name != "TEST-001.mp4" {
		t.Fatalf("expected clean lifted TEST-001.mp4, got res=%+v top=%+v", res, top)
	}
}

func TestRunPush_VRMultiVersionNestedSubdirsCleanup(t *testing.T) {
	fd := newFakeDrive()
	hash := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	fd.onAddOffline = func(_, _ string) (string, error) {
		fd.addDir("target", "dirPack", "SIVR-381")
		fd.addDir("dirPack", "dir8k", "8K")
		fd.addDir("dirPack", "dir4k", "4K")
		fd.addDir("dirPack", "dir2d", "2D")
		fd.addFile("dir8k", "v8_1", "SIVR-381-01_180_LR.mp4", 9*gb, "pc8k1")
		fd.addFile("dir8k", "v8_2", "SIVR-381-02_180_LR.mp4", 9*gb, "pc8k2")
		fd.addFile("dir4k", "v4_1", "SIVR-381-01_180_LR.mp4", 4*gb, "pc4k1")
		fd.addFile("dir4k", "v4_2", "SIVR-381-02_180_LR.mp4", 4*gb, "pc4k2")
		fd.addFile("dir2d", "v2d", "SIVR-381.mp4", 3*gb, "pc2d")
		fd.offlineTasks = []drive.OfflineTask{{
			InfoHash:      hash,
			Name:          "SIVR-381",
			Status:        2,
			DisplayStatus: "finished",
			Percent:       100,
			Size:          29 * gb,
			WPPathID:      "target",
		}}
		return hash, nil
	}

	res, err := push.RunPush(context.Background(), fd, push.PushRequest{
		Code:         "SIVR-381",
		Magnet:       "magnet:?xt=urn:btih:" + hash,
		Root:         "nsfw/dbemby",
		MinSizeBytes: gb,
		InitialDelay: 0,
		PollDelays:   []time.Duration{5 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("VR nested multi-version push failed: %v", err)
	}
	if !res.CleanupOK || len(res.CleanupWarnings) != 0 {
		t.Fatalf("expected clean subdir deletion including dropped 4K/2D duplicates, got cleanupOK=%v warnings=%v", res.CleanupOK, res.CleanupWarnings)
	}
	if !res.MultiPart || res.PartCount != 2 || len(res.PlayItems) != 2 {
		t.Fatalf("expected 2 kept 8K parts, got multiPart=%v partCount=%d items=%+v", res.MultiPart, res.PartCount, res.PlayItems)
	}
	top, _ := fd.ListFiles(context.Background(), "target")
	if len(top) != 2 {
		t.Fatalf("expected ONLY 2 lifted 8K videos in target folder (all subdirs & 4K/2D cleaned), got %+v", top)
	}
	gotNames := map[string]string{top[0].ID: top[0].Name, top[1].ID: top[1].Name}
	if gotNames["v8_1"] != "SIVR-381-CD1_180_LR.mp4" || gotNames["v8_2"] != "SIVR-381-CD2_180_LR.mp4" {
		t.Fatalf("unexpected final files: %+v", gotNames)
	}
}
