package push

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
)

// Checkpoint stores resumable state so slow-suspended or restarted jobs never duplicate offline submits.
type Checkpoint struct {
	TargetCID       string           `json:"targetCid"`
	TargetDir       string           `json:"targetDir"`
	TargetHash      string           `json:"targetHash"`
	PreExisting     []drive.FileItem `json:"preExisting"`
	SubmittedAt     int64            `json:"submittedAt"`
	OfflineFinished bool             `json:"offlineFinished"`
	TaskFileID      string           `json:"taskFileId,omitempty"`
}

// PushRequest holds execution options for RunPush.
type PushRequest struct {
	Code                string
	Magnet              string
	Root                string
	MinSizeBytes        int64
	AllowZeroMinSize    bool
	PreparedCID         string
	PreparedPreExisting []drive.FileItem
	ResumeCheckpoint    *Checkpoint
	PreResolvedTask     *drive.OfflineTask
	SuspendAfter        time.Duration
	InitialDelay        time.Duration
	PollDelays          []time.Duration
	NotFoundTimeout     time.Duration
	OnLog               func(line string)
	OnCheckpoint        func(cp Checkpoint)
	OnFilesReady        func(items []media.Item)
}

type freshEmptyChecker interface {
	IsFreshEmptyDir(cid string) bool
}

// PushResult describes either a completed archive or a cleanly suspended slow offline download.
type PushResult struct {
	Suspended          bool               `json:"suspended"`
	Code               string             `json:"code"`
	TargetDir          string             `json:"targetDir"`
	FinalFolderID      string             `json:"finalFolderId"`
	TargetHash         string             `json:"targetHash,omitempty"`
	MultiPart          bool               `json:"multiPart"`
	PartCount          int                `json:"partCount"`
	TargetVideos       []string           `json:"targetVideos,omitempty"`
	PlayItems          []media.Item       `json:"playItems,omitempty"`
	CleanupWarnings    []string           `json:"cleanupWarnings,omitempty"`
	CleanupOK          bool               `json:"cleanupOk"`
	OfflineTaskDeleted bool               `json:"offlineTaskDeleted"`
	Task               *drive.OfflineTask `json:"task,omitempty"`
	Checkpoint         *Checkpoint        `json:"checkpoint,omitempty"`
}

// RunPush executes the complete direct-landing 115 offline push & organize flow.
func RunPush(ctx context.Context, client drive.DriveClient, req PushRequest) (*PushResult, error) {
	startedAt := time.Now()
	logFn := req.OnLog
	if logFn == nil {
		logFn = func(string) {}
	}
	emitCP := func(cp Checkpoint) {
		if req.OnCheckpoint != nil {
			req.OnCheckpoint(cp)
		}
	}

	code := media.NormalizeCode(req.Code)
	if code == "" {
		return nil, fmt.Errorf("无效番号: %q", req.Code)
	}
	root := strings.Trim(strings.TrimSpace(req.Root), "/")
	if root == "" {
		root = "nsfw/dbemby"
	}
	minSize := req.MinSizeBytes
	if minSize < 0 || (minSize == 0 && !req.AllowZeroMinSize) {
		minSize = DefaultMinSizeBytes
	}
	first := media.FirstLetterForCode(code)
	targetDir := media.TargetDirFor(root, code)

	hasResume := req.ResumeCheckpoint != nil &&
		strings.TrimSpace(req.ResumeCheckpoint.TargetCID) != "" &&
		(strings.TrimSpace(req.ResumeCheckpoint.TargetHash) != "" || req.ResumeCheckpoint.OfflineFinished)

	var targetCID string
	var preExisting []drive.FileItem
	targetHash := MagnetInfoHash(req.Magnet)
	submittedAt := startedAt.UnixMilli()

	if hasResume {
		targetCID = strings.TrimSpace(req.ResumeCheckpoint.TargetCID)
		preExisting = req.ResumeCheckpoint.PreExisting
		if req.ResumeCheckpoint.TargetHash != "" {
			targetHash = strings.ToLower(strings.TrimSpace(req.ResumeCheckpoint.TargetHash))
		}
		if req.ResumeCheckpoint.SubmittedAt > 0 {
			submittedAt = req.ResumeCheckpoint.SubmittedAt
		}
		logFn(fmt.Sprintf("续接已提交的 115 离线任务：%s（info_hash=%s）", targetDir, targetHash))
	} else {
		var err error
		if strings.TrimSpace(req.PreparedCID) != "" {
			targetCID = strings.TrimSpace(req.PreparedCID)
			preExisting = req.PreparedPreExisting
		} else {
			targetCID, err = client.CreateFolderPath(ctx, "0", root+"/"+first+"/"+code)
			if err != nil {
				return nil, fmt.Errorf("创建目标目录 %s 失败: %w", targetDir, err)
			}
			// Skip redundant ListFiles when Mkdir just created a brand-new empty leaf folder (-75ms & -1 API call).
			if fc, ok := client.(freshEmptyChecker); ok && fc.IsFreshEmptyDir(targetCID) {
				preExisting = nil
			} else {
				preExisting, err = client.ListFiles(ctx, targetCID)
				if err != nil {
					return nil, fmt.Errorf("读取目标目录失败: %w", err)
				}
			}
		}
		if len(preExisting) > 0 {
			logFn(fmt.Sprintf("直落目标目录: %s（已有 %d 项，绝不覆盖）", targetDir, len(preExisting)))
		} else {
			logFn(fmt.Sprintf("直落目标目录: %s", targetDir))
		}

		// Submit offline download with 1 automatic retry on transient network timeout.
		var respHash string
		for attempt := 0; attempt < 2; attempt++ {
			respHash, err = client.AddOfflineDownload(ctx, req.Magnet, targetCID)
			if err == nil {
				break
			}
			if attempt == 0 && isTransientErr(err) {
				logFn(fmt.Sprintf("115 离线提交瞬时超时（%v），正在自动重试…", err))
				if errSleep := sleepCtx(ctx, 600*time.Millisecond); errSleep != nil {
					return nil, errSleep
				}
				continue
			}
			return nil, fmt.Errorf("添加离线任务失败: %w", err)
		}
		if respHash != "" {
			targetHash = respHash
		}
		submittedAt = time.Now().UnixMilli()
		logFn(fmt.Sprintf("已直接提交离线（info_hash=%s）", targetHash))
		emitCP(Checkpoint{
			TargetCID:       targetCID,
			TargetDir:       targetDir,
			TargetHash:      targetHash,
			PreExisting:     preExisting,
			SubmittedAt:     submittedAt,
			OfflineFinished: false,
		})
	}

	preExistingIDs := make(map[string]struct{}, len(preExisting))
	for _, it := range preExisting {
		preExistingIDs[it.ID] = struct{}{}
	}

	var task *drive.OfflineTask
	if req.PreResolvedTask != nil && req.PreResolvedTask.IsFinished() {
		t := *req.PreResolvedTask
		task = &t
		logFn(fmt.Sprintf("离线任务已完成：%s | finished", task.Name))
	} else if hasResume && req.ResumeCheckpoint.OfflineFinished {
		task = &drive.OfflineTask{
			InfoHash:      targetHash,
			Name:          code,
			Status:        2,
			DisplayStatus: "finished",
			Percent:       100,
			FileID:        req.ResumeCheckpoint.TaskFileID,
			WPPathID:      targetCID,
		}
		logFn("离线阶段已完成，直接继续整理网盘文件…")
	} else {
		initDelay := req.InitialDelay
		if initDelay == 0 && !hasResume {
			initDelay = 300 * time.Millisecond
		}
		if hasResume {
			initDelay = 0
		}
		pollDelays := req.PollDelays
		if len(pollDelays) == 0 {
			pollDelays = []time.Duration{
				650 * time.Millisecond,
				900 * time.Millisecond,
				1800 * time.Millisecond,
				3500 * time.Millisecond,
				7000 * time.Millisecond,
				15000 * time.Millisecond,
			}
		}
		notFoundTimeout := req.NotFoundTimeout
		if notFoundTimeout <= 0 {
			notFoundTimeout = 30 * time.Second
		}
		priorElapsed := time.Duration(0)
		if hasResume {
			if d := time.Since(time.UnixMilli(submittedAt)); d > 0 {
				priorElapsed = d
			}
		}
		resTask, suspended, err := waitForOfflineTask(ctx, client, targetHash, targetCID, req.Magnet, preExistingIDs, hasResume, initDelay, pollDelays, notFoundTimeout, req.SuspendAfter, priorElapsed, logFn)
		if err != nil {
			return nil, err
		}
		if suspended {
			h := targetHash
			if resTask != nil && resTask.InfoHash != "" {
				h = resTask.InfoHash
			}
			cp := Checkpoint{
				TargetCID:       targetCID,
				TargetDir:       targetDir,
				TargetHash:      h,
				PreExisting:     preExisting,
				SubmittedAt:     submittedAt,
				OfflineFinished: false,
			}
			emitCP(cp)
			return &PushResult{
				Suspended:     true,
				Code:          code,
				TargetDir:     targetDir,
				FinalFolderID: targetCID,
				TargetHash:    h,
				Task:          resTask,
				Checkpoint:    &cp,
			}, nil
		}
		task = resTask
	}

	taskHash := targetHash
	if task != nil && task.InfoHash != "" {
		taskHash = task.InfoHash
	}
	taskFileID := ""
	if task != nil {
		taskFileID = task.FileID
	}
	emitCP(Checkpoint{
		TargetCID:       targetCID,
		TargetDir:       targetDir,
		TargetHash:      taskHash,
		PreExisting:     preExisting,
		SubmittedAt:     submittedAt,
		OfflineFinished: true,
		TaskFileID:      taskFileID,
	})

	// Clean up completed offline task record in parallel (never deleting cloud files!).
	type taskCleanOutcome struct {
		deleted bool
		warning string
	}
	taskCleanCh := make(chan taskCleanOutcome, 1)
	if taskHash != "" {
		go func() {
			delCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := client.DeleteOfflineTask(delCtx, taskHash, false); err != nil {
				taskCleanCh <- taskCleanOutcome{deleted: false, warning: fmt.Sprintf("清理 115 离线任务记录失败: %v", err)}
			} else {
				taskCleanCh <- taskCleanOutcome{deleted: true}
			}
		}()
	} else {
		taskCleanCh <- taskCleanOutcome{}
	}

	// Discover landed files (fast single-scan ListAllFiles when dir was originally empty;
	// for VR / multi-file torrents, confirms full landing via task.Size or stability window!).
	var taskSize int64
	if task != nil {
		taskSize = task.Size
	}
	isVRCode := media.DetectIsVR(code, "")
	newTopDirs, dirsResolved, allNewFiles, err := discoverLandedFiles(ctx, client, targetCID, preExistingIDs, minSize, taskSize, isVRCode, logFn)
	if err != nil {
		return nil, err
	}

	parentHints := resolveParentFolderHints(ctx, client, allNewFiles, targetCID, targetDir, minSize)
	plan, err := SelectFilesWithHints(allNewFiles, code, minSize, parentHints)
	if err != nil {
		return nil, err
	}
	for _, w := range plan.Warnings {
		logFn("提示: " + w)
	}
	if plan.MultiPart {
		logFn(fmt.Sprintf("检测到多 P：%d 个分集", plan.PartCount))
	}
	extraPart := ""
	if len(plan.Extras) > 0 {
		extraPart = fmt.Sprintf(" + %d 个大文件", len(plan.Extras))
	}
	dedupPart := ""
	if len(plan.DedupDropped) > 0 {
		dedupPart = fmt.Sprintf("（含 %d 个低清/2D 重复副本）", len(plan.DedupDropped))
	}
	dirNote := ""
	if len(newTopDirs) > 0 {
		dirNote = fmt.Sprintf("（含 %d 个子目录整体清理）", len(newTopDirs))
	} else if !dirsResolved {
		dirNote = "（含子目录整体清理）"
	}
	logFn(fmt.Sprintf("筛选完成：保留 %d 个视频%s，清理 %d 个冗余/小文件%s%s", len(plan.Videos), extraPart, len(plan.Junk), dedupPart, dirNote))

	// Compute non-conflicting final names against pre-existing items AND sibling files in the same directory
	// (preventing rename failures when a junk file or another video occupies the desired filename!).
	occupied := make(map[string]struct{}, len(preExisting)+len(plan.Videos))
	for _, ex := range preExisting {
		occupied[strings.ToLower(ex.Name)] = struct{}{}
	}
	siblingsByParent := make(map[string]map[string]string)
	registerSibling := func(parentID, fileID, name string) {
		if siblingsByParent[parentID] == nil {
			siblingsByParent[parentID] = make(map[string]string)
		}
		siblingsByParent[parentID][strings.ToLower(name)] = fileID
	}
	for _, ex := range preExisting {
		registerSibling(targetCID, ex.ID, ex.Name)
	}
	for _, f := range allNewFiles {
		registerSibling(f.ParentID, f.ID, f.Name)
	}

	finalNames := make(map[string]string, len(plan.Videos))
	tempRenames := make(map[string]string)
	directRenames := make(map[string]string)
	deferredRenames := make(map[string]string)
	var nestedKept []drive.FileItem
	keptIDs := make(map[string]struct{}, len(plan.Videos)+len(plan.Extras))
	for _, v := range plan.Videos {
		keptIDs[v.File.ID] = struct{}{}
		desired, collided := AllocateNonConflictingName(v.TargetName, occupied)
		if collided {
			logFn(fmt.Sprintf("目标目录已存在同名文件，自动编号为 %s", desired))
		}
		finalNames[v.File.ID] = desired
		if v.File.Name != desired {
			sibs := siblingsByParent[v.File.ParentID]
			occID, srcCollision := sibs[strings.ToLower(desired)]
			dstCollision := false
			if v.File.ParentID != targetCID {
				if dstOccID, ok := siblingsByParent[targetCID][strings.ToLower(desired)]; ok && dstOccID != v.File.ID {
					dstCollision = true
				}
			}
			if (srcCollision && occID != v.File.ID) || dstCollision {
				tmpName := fmt.Sprintf("__dbemby_tmp_%s_%s", v.File.ID, desired)
				tempRenames[v.File.ID] = tmpName
				deferredRenames[v.File.ID] = desired
			} else {
				directRenames[v.File.ID] = desired
				delete(sibs, strings.ToLower(v.File.Name))
				sibs[strings.ToLower(desired)] = v.File.ID
				if v.File.ParentID != targetCID {
					registerSibling(targetCID, v.File.ID, desired)
				}
			}
		} else if v.File.ParentID != targetCID {
			// File already has the desired name inside a nested dir, but a junk file in targetCID shares that exact name!
			if dstOccID, ok := siblingsByParent[targetCID][strings.ToLower(desired)]; ok && dstOccID != v.File.ID {
				tmpName := fmt.Sprintf("__dbemby_tmp_%s_%s", v.File.ID, desired)
				tempRenames[v.File.ID] = tmpName
				deferredRenames[v.File.ID] = desired
			}
		}
		if v.File.ParentID != targetCID {
			nestedKept = append(nestedKept, v.File)
		}
	}
	for _, ex := range plan.Extras {
		keptIDs[ex.ID] = struct{}{}
		if ex.ParentID != targetCID {
			nestedKept = append(nestedKept, ex)
		}
	}

	// Build final PlayItems helper.
	buildPlayItems := func() []media.Item {
		out := make([]media.Item, 0, len(plan.Videos))
		for _, v := range plan.Videos {
			if v.File.PickCode == "" {
				continue
			}
			fn := finalNames[v.File.ID]
			out = append(out, media.Item{
				PickCode:   v.File.PickCode,
				Code:       code,
				FileID:     v.File.ID,
				FileName:   fn,
				WebDAVPath: targetDir + "/" + fn,
				FileSize:   v.File.Size,
				PartIndex:  v.PartIndex,
				IsVR:       v.IsVR,
			})
		}
		return out
	}

	filesReadyOnce := sync.Once{}
	emitReady := func() {
		filesReadyOnce.Do(func() {
			if req.OnFilesReady != nil {
				items := buildPlayItems()
				if len(items) > 0 {
					req.OnFilesReady(items)
				}
			}
		})
	}

	// 1. Pre-move / in-place renames (temp renames first to avoid same-dir junk or swap collisions!)
	if len(tempRenames) > 0 {
		if err := client.BatchRename(ctx, tempRenames); err != nil {
			return nil, fmt.Errorf("临时重命名视频失败: %w", err)
		}
	}
	if len(directRenames) > 0 {
		if err := client.BatchRename(ctx, directRenames); err != nil {
			return nil, fmt.Errorf("重命名视频失败: %w", err)
		}
	}

	// 2. Lift any nested kept files directly into targetCID
	var dirsToDelete []drive.FileItem
	dirsToDelete = append(dirsToDelete, newTopDirs...)
	if len(nestedKept) > 0 {
		ids := make([]string, len(nestedKept))
		for i, it := range nestedKept {
			ids[i] = it.ID
		}
		if err := client.MoveFiles(ctx, ids, targetCID); err != nil {
			return nil, fmt.Errorf("上提深层视频失败: %w", err)
		}
		// Immediately notify playback ready BEFORE post-move verify & dir cleanup (when no deferred rename pending)!
		if len(deferredRenames) == 0 {
			emitReady()
		}

		topNow, err := waitForTopLevelIDs(ctx, client, targetCID, ids, 15*time.Second)
		if err != nil {
			return nil, fmt.Errorf("上提深层视频后校验失败，未删除源子目录: %w", err)
		}
		if !dirsResolved {
			for _, it := range topNow {
				if it.IsDirectory {
					if _, old := preExistingIDs[it.ID]; !old {
						dirsToDelete = append(dirsToDelete, it)
					}
				}
			}
		}
	} else {
		if len(deferredRenames) == 0 {
			emitReady()
		}
		if !dirsResolved {
			if topNow, err := client.ListFiles(ctx, targetCID); err == nil {
				for _, it := range topNow {
					if it.IsDirectory {
						if _, old := preExistingIDs[it.ID]; !old {
							dirsToDelete = append(dirsToDelete, it)
						}
					}
				}
			}
		}
	}

	// 3. Concurrently delete top-level junk (including top-level low-res/2D duplicates) and safely one-shot delete new subdirectories.
	var topJunkIDs []string
	junkIDs := make(map[string]struct{}, len(plan.Junk))
	for _, j := range plan.Junk {
		junkIDs[j.ID] = struct{}{}
		if j.ParentID == targetCID {
			topJunkIDs = append(topJunkIDs, j.ID)
		}
	}

	var cleanupWarnings []string
	var warnMu sync.Mutex
	addWarn := func(msg string) {
		warnMu.Lock()
		cleanupWarnings = append(cleanupWarnings, msg)
		warnMu.Unlock()
		logFn("警告: " + msg)
	}

	var wg sync.WaitGroup
	if len(topJunkIDs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := client.DeleteFiles(ctx, topJunkIDs, targetCID); err != nil {
				addWarn(fmt.Sprintf("清理冗余/小文件失败: %v", err))
			}
		}()
	}
	for _, dir := range dirsToDelete {
		dir := dir
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := deleteFolderSafely(ctx, client, dir, targetCID, keptIDs, junkIDs, minSize, logFn); err != nil {
				addWarn(fmt.Sprintf("子目录 %s 删除失败: %v", dir.Name, err))
			} else {
				logFn(fmt.Sprintf("子目录 %s 已整体清理", dir.Name))
			}
		}()
	}
	wg.Wait()

	// 4. Finalize any deferred renames now that colliding junk files have been cleared!
	if len(deferredRenames) > 0 {
		if err := client.BatchRename(ctx, deferredRenames); err != nil {
			return nil, fmt.Errorf("完成冲突后重命名失败: %w", err)
		}
		emitReady()
	}

	taskClean := <-taskCleanCh
	if taskClean.deleted {
		logFn("已并行清理 115 离线任务记录（不删网盘文件）")
	} else if taskClean.warning != "" {
		cleanupWarnings = append(cleanupWarnings, taskClean.warning)
		logFn("警告: " + taskClean.warning)
	}

	targetVideos := make([]string, 0, len(plan.Videos))
	for _, v := range plan.Videos {
		targetVideos = append(targetVideos, targetDir+"/"+finalNames[v.File.ID])
	}
	logFn(fmt.Sprintf("完成（耗时 %.1fs）：%s", time.Since(startedAt).Seconds(), strings.Join(targetVideos, "、")))

	return &PushResult{
		Suspended:          false,
		Code:               code,
		TargetDir:          targetDir,
		FinalFolderID:      targetCID,
		TargetHash:         taskHash,
		MultiPart:          plan.MultiPart,
		PartCount:          plan.PartCount,
		TargetVideos:       targetVideos,
		PlayItems:          buildPlayItems(),
		CleanupWarnings:    cleanupWarnings,
		CleanupOK:          len(cleanupWarnings) == 0,
		OfflineTaskDeleted: taskClean.deleted,
	}, nil
}

// FindOfflineTask matches an offline task by info_hash, magnet name, or saveDirId.
func FindOfflineTask(tasks []drive.OfflineTask, targetHash, targetCID, magnet string) *drive.OfflineTask {
	lowHash := strings.ToLower(strings.TrimSpace(targetHash))
	if lowHash != "" {
		for i := range tasks {
			if strings.ToLower(tasks[i].InfoHash) == lowHash {
				t := tasks[i]
				return &t
			}
		}
	}
	if targetCID != "" {
		var matches []drive.OfflineTask
		for _, t := range tasks {
			if t.WPPathID == targetCID {
				matches = append(matches, t)
			}
		}
		if len(matches) == 1 {
			t := matches[0]
			return &t
		}
	}
	return nil
}

func waitForOfflineTask(
	ctx context.Context,
	client drive.DriveClient,
	targetHash, targetCID, magnet string,
	preExistingIDs map[string]struct{},
	isResume bool,
	initialDelay time.Duration,
	pollDelays []time.Duration,
	notFoundTimeout time.Duration,
	suspendAfter time.Duration,
	priorElapsed time.Duration,
	logFn func(string),
) (*drive.OfflineTask, bool, error) {
	started := time.Now()
	notFoundDeadline := started.Add(notFoundTimeout)
	var suspendAt time.Time
	if suspendAfter > 0 {
		rem := suspendAfter - priorElapsed
		if rem < 0 {
			rem = 0
		}
		suspendAt = started.Add(rem)
	}
	if initialDelay > 0 {
		if err := sleepCtx(ctx, initialDelay); err != nil {
			return nil, false, err
		}
	}

	seenTask := false
	missingAfterSeen := 0
	resumeCheckDone := false
	lastSummary := ""
	currentHash := targetHash

	for attempt := 0; ; attempt++ {
		res, err := client.ListOfflineTasks(ctx, 1)
		if err != nil {
			return nil, false, err
		}
		task := FindOfflineTask(res.Tasks, currentHash, targetCID, magnet)
		if task == nil && currentHash != "" && len(res.Tasks) >= 20 {
			if res2, err2 := client.ListOfflineTasks(ctx, 2); err2 == nil {
				task = FindOfflineTask(res2.Tasks, currentHash, targetCID, magnet)
			}
		}

		if task != nil {
			seenTask = true
			missingAfterSeen = 0
			if task.InfoHash != "" {
				currentHash = task.InfoHash
			}
			summary := fmt.Sprintf("%s | %s | %.1f%%", task.Name, task.DisplayStatus, task.Percent)
			if summary != lastSummary {
				logFn("离线任务：" + summary)
				lastSummary = summary
			}
			if task.IsFinished() {
				return task, false, nil
			}
			if task.IsFailed() {
				if failHash := strings.TrimSpace(task.InfoHash); failHash != "" {
					go func(h string) {
						delCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_ = client.DeleteOfflineTask(delCtx, h, false)
					}(failHash)
				}
				return nil, false, fmt.Errorf("离线任务失败：%s（%s）", task.Name, task.StatusText)
			}
			if !suspendAt.IsZero() && !time.Now().Before(suspendAt) {
				return task, true, nil
			}
		} else {
			if isResume && !resumeCheckDone {
				resumeCheckDone = true
				if liveItems, err := client.ListFiles(ctx, targetCID); err == nil {
					for _, it := range liveItems {
						if _, old := preExistingIDs[it.ID]; !old {
							logFn("检测到目标目录已落地新文件，跳过离线等待直接整理…")
							return &drive.OfflineTask{
								InfoHash:      currentHash,
								Status:        2,
								DisplayStatus: "finished",
								Percent:       100,
								WPPathID:      targetCID,
							}, false, nil
						}
					}
				}
			}
			if lastSummary == "" {
				logFn("等待离线任务出现在任务列表中…")
				lastSummary = "waiting"
			}
			if !seenTask && !time.Now().Before(notFoundDeadline) {
				return nil, false, fmt.Errorf("离线任务提交后 %d 秒内未出现在 115 任务列表中，请重试", int(notFoundTimeout.Seconds()))
			}
			if seenTask && suspendAt.IsZero() {
				missingAfterSeen++
				if missingAfterSeen >= 4 {
					if liveItems, err := client.ListFiles(ctx, targetCID); err == nil {
						for _, it := range liveItems {
							if _, old := preExistingIDs[it.ID]; !old {
								logFn("检测到目标目录已落地新文件，跳过离线等待直接整理…")
								return &drive.OfflineTask{
									InfoHash:      currentHash,
									Status:        2,
									DisplayStatus: "finished",
									Percent:       100,
									WPPathID:      targetCID,
								}, false, nil
							}
						}
					}
					return nil, false, fmt.Errorf("离线任务已从 115 任务列表消失（可能已在网页端被删除），请重试")
				}
			}
		}

		delay := pollDelays[len(pollDelays)-1]
		if attempt < len(pollDelays) {
			delay = pollDelays[attempt]
		}
		now := time.Now()
		if seenTask && !suspendAt.IsZero() {
			rem := suspendAt.Sub(now)
			if rem <= 0 {
				return task, true, nil
			}
			if delay > rem {
				delay = rem
			}
		} else if !seenTask {
			rem := notFoundDeadline.Sub(now)
			if rem <= 0 {
				return nil, false, fmt.Errorf("离线任务提交后 %d 秒内未出现在 115 任务列表中，请重试", int(notFoundTimeout.Seconds()))
			}
			if delay > rem {
				delay = rem
			}
		}
		if err := sleepCtx(ctx, delay); err != nil {
			return nil, false, err
		}
	}
}

func resolveParentFolderHints(ctx context.Context, client drive.DriveClient, files []drive.FileItem, targetCID, targetDir string, minSizeBytes int64) map[string]string {
	var largeVideos []drive.FileItem
	uniqueParents := make(map[string]struct{})
	for _, f := range files {
		if f.IsDirectory || f.Size < minSizeBytes || !media.IsVideoName(f.Name) {
			continue
		}
		largeVideos = append(largeVideos, f)
		if f.ParentID != "" && f.ParentID != targetCID {
			uniqueParents[f.ParentID] = struct{}{}
		}
	}
	if len(largeVideos) < 2 || len(uniqueParents) == 0 {
		return nil
	}
	targetSegs := strings.Split(strings.Trim(targetDir, "/"), "/")
	hints := make(map[string]string, len(uniqueParents))
	count := 0
	for pid := range uniqueParents {
		if count >= 16 {
			break
		}
		count++
		detail, err := client.GetFileDetail(ctx, pid)
		if err != nil || detail == nil {
			continue
		}
		segs := make([]string, 0, len(detail.Paths)+1)
		for _, p := range detail.Paths {
			if p != "" {
				segs = append(segs, p)
			}
		}
		if detail.FileName != "" {
			if len(segs) == 0 || !strings.EqualFold(segs[len(segs)-1], detail.FileName) {
				segs = append(segs, detail.FileName)
			}
		}
		matched := 0
		for matched < len(targetSegs) && matched < len(segs) && strings.EqualFold(targetSegs[matched], segs[matched]) {
			matched++
		}
		rel := strings.Join(segs[matched:], "/")
		if rel == "" {
			rel = detail.FileName
		}
		if rel != "" {
			hints[pid] = rel
		}
	}
	return hints
}

func discoverLandedFiles(
	ctx context.Context,
	client drive.DriveClient,
	targetCID string,
	preExistingIDs map[string]struct{},
	minSizeBytes int64,
	taskSize int64,
	isVRCode bool,
	logFn func(string),
) ([]drive.FileItem, bool, []drive.FileItem, error) {
	deadline := time.Now().Add(90 * time.Second)
	var lastSig string
	var stableSince time.Time

	for time.Now().Before(deadline) {
		var newTopDirs []drive.FileItem
		var dirsResolved bool
		var files []drive.FileItem

		if len(preExistingIDs) == 0 {
			// Fastest path: single ListAllFiles scan!
			all, err := client.ListAllFiles(ctx, targetCID)
			if err != nil {
				return nil, false, nil, err
			}
			files = all
			dirsResolved = false
		} else {
			top, err := client.ListFiles(ctx, targetCID)
			if err != nil {
				return nil, false, nil, err
			}
			dirsResolved = true
			for _, it := range top {
				if _, old := preExistingIDs[it.ID]; old {
					continue
				}
				if it.IsDirectory {
					newTopDirs = append(newTopDirs, it)
				} else {
					files = append(files, it)
				}
			}
			for _, dir := range newTopDirs {
				sub, err := client.ListAllFiles(ctx, dir.ID)
				if err != nil {
					return nil, false, nil, err
				}
				files = append(files, sub...)
			}
		}

		if len(files) > 0 {
			var totalSize int64
			var largeVideos []drive.FileItem
			var sigParts []string
			for _, f := range files {
				totalSize += f.Size
				if f.Size >= minSizeBytes && media.IsVideoName(f.Name) {
					largeVideos = append(largeVideos, f)
				}
				sigParts = append(sigParts, fmt.Sprintf("%s:%d", f.ID, f.Size))
			}
			sort.Strings(sigParts)
			sig := strings.Join(sigParts, ",")
			hasBigVideo := len(largeVideos) > 0
			sizeMatchesTask := taskSize > 0 && totalSize >= int64(float64(taskSize)*0.95)
			isSingleSimple2D := !isVRCode && len(largeVideos) == 1 &&
				!reExplicitPart.MatchString(largeVideos[0].Name) &&
				!reKQuality.MatchString(largeVideos[0].Name)

			if hasBigVideo && (sizeMatchesTask || (taskSize == 0 && isSingleSimple2D)) {
				if lastSig == "" {
					logFn(fmt.Sprintf("发现 %d 个新文件，正在整理…", len(files)))
				}
				return newTopDirs, dirsResolved, files, nil
			}
			requiredStable := 600 * time.Millisecond
			if isVRCode || len(largeVideos) >= 2 {
				requiredStable = 1200 * time.Millisecond
			}
			if sig == lastSig && !stableSince.IsZero() && time.Since(stableSince) >= requiredStable {
				logFn(fmt.Sprintf("发现 %d 个新文件（已稳定确认），正在整理…", len(files)))
				return newTopDirs, dirsResolved, files, nil
			}
			if sig != lastSig {
				if lastSig == "" {
					logFn(fmt.Sprintf("发现 %d 个新文件，等待落盘稳定确认…", len(files)))
				}
				lastSig = sig
				stableSince = time.Now()
			}
		}
		if err := sleepCtx(ctx, 600*time.Millisecond); err != nil {
			return nil, false, nil, err
		}
	}
	return nil, false, nil, fmt.Errorf("等待离线落地文件超时（目标目录 %s 仍为空）", targetCID)
}

func waitForTopLevelIDs(ctx context.Context, client drive.DriveClient, targetCID string, wantIDs []string, timeout time.Duration) ([]drive.FileItem, error) {
	deadline := time.Now().Add(timeout)
	for {
		items, err := client.ListFiles(ctx, targetCID)
		if err != nil {
			return nil, err
		}
		present := make(map[string]struct{}, len(items))
		for _, it := range items {
			present[it.ID] = struct{}{}
		}
		allFound := true
		for _, id := range wantIDs {
			if _, ok := present[id]; !ok {
				allFound = false
				break
			}
		}
		if allFound {
			return items, nil
		}
		if !time.Now().Before(deadline) {
			return items, fmt.Errorf("移动后的文件未出现在目标目录")
		}
		if err := sleepCtx(ctx, 400*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

// deleteFolderSafely verifies NO kept or unexpected >= minSizeBytes file remains inside dir before deleting.
// Files explicitly marked in junkIDs (e.g., deduplicated 4K/2D duplicates) are allowed to be cleaned with dir.
// Strictly fail-closed: if the pre-delete scan fails for a non-404 reason (network/WAF), refuse to delete!
func deleteFolderSafely(ctx context.Context, client drive.DriveClient, dir drive.FileItem, parentCID string, keptIDs, junkIDs map[string]struct{}, minSizeBytes int64, logFn func(string)) error {
	remaining, err := client.ListAllFiles(ctx, dir.ID)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "70005") || strings.Contains(msg, "不存在") || strings.Contains(msg, "已删除") {
			return nil
		}
		return fmt.Errorf("安全中止：删除前扫描子目录 %s 失败（%w）", dir.Name, err)
	}
	for _, f := range remaining {
		if _, kept := keptIDs[f.ID]; kept {
			return fmt.Errorf("安全中止：子目录 %s 内仍存在待保留文件 (%s)", dir.Name, f.Name)
		}
		if _, plannedJunk := junkIDs[f.ID]; !plannedJunk && f.Size >= minSizeBytes {
			return fmt.Errorf("安全中止：子目录 %s 内存在未计划的大文件 (%s)", dir.Name, f.Name)
		}
	}
	delays := []time.Duration{0, 600 * time.Millisecond, 1500 * time.Millisecond}
	var lastErr error
	for attempt, d := range delays {
		if d > 0 {
			logFn(fmt.Sprintf("子目录 %s 删除重试（第 %d 次）…", dir.Name, attempt+1))
			if err := sleepCtx(ctx, d); err != nil {
				return err
			}
		}
		if err := client.DeleteFiles(ctx, []string{dir.ID}, parentCID); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func isTransientErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "timeout") || strings.Contains(low, "deadline") || strings.Contains(low, "eof") || strings.Contains(low, "connection reset")
}
