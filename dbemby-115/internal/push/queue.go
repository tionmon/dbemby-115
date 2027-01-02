package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
)

const (
	maxRetainedDoneJobs = 30
	preparedFolderTTL   = 60 * time.Second
)

type preparedFolder struct {
	targetCID   string
	preExisting []drive.FileItem
	createdAt   time.Time
}

// Job represents a server-side persistent 115 push task.
type Job struct {
	ID            string             `json:"id"`
	Code          string             `json:"code"`
	Magnet        string             `json:"magnet"`
	Root          string             `json:"root"`
	MinSizeBytes  int64              `json:"minSizeBytes"`
	AutoPlay      bool               `json:"autoPlay"`
	FromSuspended bool               `json:"fromSuspended"`
	Status        string             `json:"status"` // queued | running | suspended | done | error
	Progress      int                `json:"progress"`
	Logs          []string           `json:"logs"`
	LatestLine    string             `json:"latestLine"`
	CreatedAt     int64              `json:"createdAt"`
	StartedAt     int64              `json:"startedAt,omitempty"`
	FinishedAt    int64              `json:"finishedAt,omitempty"`
	SuspendedAt   int64              `json:"suspendedAt,omitempty"`
	ElapsedSec    string             `json:"elapsedSec,omitempty"`
	FinalFolderID string             `json:"finalFolderId,omitempty"`
	TargetVideos  []string           `json:"targetVideos,omitempty"`
	PlayItems     []media.Item       `json:"playItems,omitempty"`
	ErrorMessage  string             `json:"errorMessage,omitempty"`
	Checkpoint    *Checkpoint        `json:"checkpoint,omitempty"`
	SuspendedTask *drive.OfflineTask `json:"suspendedTask,omitempty"`
	MissingPolls  int                `json:"missingPolls,omitempty"`
	EmbySync      bool               `json:"embySync,omitempty"`
	EmbyOnly      bool               `json:"embyOnly,omitempty"`
	EmbyStatus    string             `json:"embyStatus,omitempty"` // scraping | scraped | writing_strm | scanning | ready | error
	EmbyItemID    string             `json:"embyItemId,omitempty"`
	EmbyURL       string             `json:"embyUrl,omitempty"`
	PlayBaseURL   string             `json:"playBaseUrl,omitempty"`

	preResolved *drive.OfflineTask `json:"-"`
}

// Event is pushed over SSE to all connected clients.
type Event struct {
	Type string `json:"type"` // snapshot | job_update | job_deleted | play_ready
	Job  *Job   `json:"job,omitempty"`
	Jobs []*Job `json:"jobs,omitempty"`
	ID   string `json:"id,omitempty"`
}

// Queue manages persistent serial FIFO push execution, 15s slow-task suspension,
// 20s background polling, and live SSE streaming.
type Queue struct {
	client   drive.DriveClient
	store    *media.Store
	resolver *media.Resolver

	defaultRoot  string
	defaultMinMB int64
	suspendAfter time.Duration
	suspendPoll  time.Duration

	mu               sync.RWMutex
	jobs             []*Job
	rev              uint64
	notifyCh         chan struct{}
	prepared         map[string]preparedFolder
	prepSF           singleflight.Group
	wakeupCh         chan struct{}
	subMu            sync.RWMutex
	subscribers      map[chan Event]struct{}
	onPlayReady      func(job *Job, items []media.Item)
	persistMu        sync.Mutex
	persistedRev     map[string]uint64
	deletedPersisted map[string]struct{}
	pollMu           sync.Mutex

	stopOnce sync.Once
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewQueue constructs the persistent push queue and restores unfinished jobs from SQLite.
func NewQueue(client drive.DriveClient, store *media.Store, resolver *media.Resolver, defaultRoot string, defaultMinMB int64, suspendAfter, suspendPoll time.Duration) *Queue {
	if suspendAfter <= 0 {
		suspendAfter = 15 * time.Second
	}
	if suspendPoll <= 0 {
		suspendPoll = 20 * time.Second
	}
	q := &Queue{
		client:           client,
		store:            store,
		resolver:         resolver,
		defaultRoot:      strings.Trim(defaultRoot, "/"),
		defaultMinMB:     defaultMinMB,
		suspendAfter:     suspendAfter,
		suspendPoll:      suspendPoll,
		rev:              1,
		notifyCh:         make(chan struct{}),
		prepared:         make(map[string]preparedFolder),
		wakeupCh:         make(chan struct{}, 1),
		subscribers:      make(map[chan Event]struct{}),
		persistedRev:     make(map[string]uint64),
		deletedPersisted: make(map[string]struct{}),
	}
	q.restoreFromDB()
	return q
}

func (q *Queue) bumpRevLocked() {
	q.rev++
	if q.notifyCh != nil {
		close(q.notifyCh)
	}
	q.notifyCh = make(chan struct{})
}

// Rev returns the current monotonic state revision of the push queue.
func (q *Queue) Rev() uint64 {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.rev
}

// WaitJobs blocks until the queue revision advances beyond since, ctx is canceled, or timeout elapses,
// returning the latest revision and a thread-safe snapshot of all jobs.
func (q *Queue) WaitJobs(ctx context.Context, since uint64, timeout time.Duration) (uint64, []*Job) {
	q.mu.RLock()
	if since == 0 || q.rev != since {
		rev := q.rev
		out := q.snapshotJobsLocked()
		q.mu.RUnlock()
		return rev, out
	}
	ch := q.notifyCh
	q.mu.RUnlock()

	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-ctx.Done():
	case <-timer.C:
	}

	q.mu.RLock()
	rev := q.rev
	out := q.snapshotJobsLocked()
	q.mu.RUnlock()
	return rev, out
}

func (q *Queue) snapshotJobsLocked() []*Job {
	out := make([]*Job, 0, len(q.jobs))
	for _, j := range q.jobs {
		out = append(out, cloneJob(j))
	}
	return out
}

func (q *Queue) hasActiveJobLocked(canon string) bool {
	for _, j := range q.jobs {
		if (j.Status == "queued" || j.Status == "running" || j.Status == "suspended") && media.CanonicalCodeKey(j.Code) == canon {
			return true
		}
	}
	return false
}

func (q *Queue) invalidatePreparedLocked(root, code string) {
	cleanRoot := strings.Trim(strings.TrimSpace(root), "/")
	if cleanRoot == "" {
		cleanRoot = q.defaultRoot
	}
	delete(q.prepared, cleanRoot+"|"+media.CanonicalCodeKey(code))
}

// PrepareFolder pre-creates the target archive folder on 115 in parallel with the browser fetching magnet HTML,
// caching the result for 60s so the immediate Enqueue + RunPush skips CreateFolderPath & ListFiles in 0ms.
func (q *Queue) PrepareFolder(ctx context.Context, rawCode, root string) (string, int, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return "", 0, fmt.Errorf("无效番号: %q", rawCode)
	}
	cleanRoot := strings.Trim(strings.TrimSpace(root), "/")
	canon := media.CanonicalCodeKey(code)
	q.mu.RLock()
	if cleanRoot == "" {
		cleanRoot = q.defaultRoot
	}
	key := cleanRoot + "|" + canon
	hasActive := q.hasActiveJobLocked(canon)
	if !hasActive {
		if cached, ok := q.prepared[key]; ok && time.Since(cached.createdAt) <= preparedFolderTTL {
			q.mu.RUnlock()
			return cached.targetCID, len(cached.preExisting), nil
		}
	}
	q.mu.RUnlock()

	first := media.FirstLetterForCode(code)
	// Singleflight deduplicates concurrent /api/emby/prewarm + /api/push/prepare for the same code.
	sfCh := q.prepSF.DoChan(key, func() (any, error) {
		rpcCtx, rpcCancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer rpcCancel()
		cid, err := q.client.CreateFolderPath(rpcCtx, "0", cleanRoot+"/"+first+"/"+code)
		if err != nil {
			return nil, err
		}
		var preExisting []drive.FileItem
		if fc, ok := q.client.(freshEmptyChecker); ok && fc.IsFreshEmptyDir(cid) {
			preExisting = nil
		} else {
			preExisting, err = q.client.ListFiles(rpcCtx, cid)
			if err != nil {
				return nil, err
			}
		}
		pf := preparedFolder{
			targetCID:   cid,
			preExisting: preExisting,
			createdAt:   time.Now(),
		}
		now := pf.createdAt
		q.mu.Lock()
		for k, v := range q.prepared {
			if now.Sub(v.createdAt) > preparedFolderTTL {
				delete(q.prepared, k)
			}
		}
		// Never cache preExisting while the same work has an active job in flight,
		// otherwise newly landing files could poison preExisting on a retry.
		if !q.hasActiveJobLocked(canon) {
			if len(q.prepared) >= 128 {
				evict := len(q.prepared) - 100
				for k := range q.prepared {
					delete(q.prepared, k)
					evict--
					if evict <= 0 {
						break
					}
				}
			}
			q.prepared[key] = pf
		}
		q.mu.Unlock()
		return pf, nil
	})
	select {
	case <-ctx.Done():
		return "", 0, ctx.Err()
	case res := <-sfCh:
		if res.Err != nil {
			return "", 0, res.Err
		}
		pf := res.Val.(preparedFolder)
		return pf.targetCID, len(pf.preExisting), nil
	}
}

func (q *Queue) consumePreparedFolder(root, code string) (string, []drive.FileItem) {
	cleanRoot := strings.Trim(strings.TrimSpace(root), "/")
	q.mu.Lock()
	defer q.mu.Unlock()
	if cleanRoot == "" {
		cleanRoot = q.defaultRoot
	}
	key := cleanRoot + "|" + media.CanonicalCodeKey(code)
	entry, ok := q.prepared[key]
	if !ok {
		return "", nil
	}
	delete(q.prepared, key)
	if time.Since(entry.createdAt) > preparedFolderTTL {
		return "", nil
	}
	return entry.targetCID, entry.preExisting
}

func (q *Queue) restoreFromDB() {
	if q.store == nil {
		return
	}
	payloads, err := q.store.LoadPushJobs()
	if err != nil {
		log.Printf("WARN load push_jobs: %v", err)
		return
	}
	for _, raw := range payloads {
		var job Job
		if err := json.Unmarshal([]byte(raw), &job); err != nil || job.ID == "" {
			continue
		}
		// Any job that was running when the server stopped resumes cleanly from its checkpoint!
		if job.Status == "running" {
			if job.EmbyOnly {
				job.Status = "error"
				job.EmbyStatus = "error"
				job.ErrorMessage = "服务重启，Emby 同步任务已中断，请重新触发"
				job.Logs = append(job.Logs, "服务重启，Emby 同步任务已中断")
				job.LatestLine = "服务重启，Emby 同步任务已中断"
				q.persistJobLocked(&job)
			} else {
				job.Status = "queued"
				job.Logs = append(job.Logs, "服务重启，已自动从断点恢复排队…")
				job.LatestLine = "服务重启，已自动从断点恢复排队…"
				q.persistJobLocked(&job)
			}
		}
		q.jobs = append(q.jobs, &job)
	}
}

// UpdateDefaults dynamically updates default push parameters at runtime (called from /admin settings).
func (q *Queue) UpdateDefaults(root string, minSizeMB int64, suspendAfter, suspendPoll time.Duration) {
	q.mu.Lock()
	if clean := strings.Trim(strings.TrimSpace(root), "/"); clean != "" {
		q.defaultRoot = clean
	}
	if minSizeMB >= 0 {
		q.defaultMinMB = minSizeMB
	}
	if suspendAfter >= 5*time.Second {
		q.suspendAfter = suspendAfter
	}
	if suspendPoll >= 5*time.Second {
		q.suspendPoll = suspendPoll
	}
	q.mu.Unlock()
}

// Start spawns the background serial worker and suspended-task poller.
func (q *Queue) Start(parentCtx context.Context) {
	ctx, cancel := context.WithCancel(parentCtx)
	q.cancel = cancel
	q.wg.Add(2)
	go func() {
		defer q.wg.Done()
		q.workerLoop(ctx)
	}()
	go func() {
		defer q.wg.Done()
		q.suspendedPollLoop(ctx)
	}()
	q.signalWakeup()
}

// Stop stops background goroutines gracefully and waits for them to exit before SQLite closes.
func (q *Queue) Stop() {
	q.stopOnce.Do(func() {
		if q.cancel != nil {
			q.cancel()
		}
	})
	q.wg.Wait()
}

func (q *Queue) signalWakeup() {
	select {
	case q.wakeupCh <- struct{}{}:
	default:
	}
}

func cloneJob(j *Job) *Job {
	if j == nil {
		return nil
	}
	cp := *j
	if j.Logs != nil {
		cp.Logs = append([]string(nil), j.Logs...)
	}
	if j.TargetVideos != nil {
		cp.TargetVideos = append([]string(nil), j.TargetVideos...)
	}
	if j.PlayItems != nil {
		cp.PlayItems = append([]media.Item(nil), j.PlayItems...)
	}
	if j.Checkpoint != nil {
		cpVal := *j.Checkpoint
		if j.Checkpoint.PreExisting != nil {
			cpVal.PreExisting = append([]drive.FileItem(nil), j.Checkpoint.PreExisting...)
		}
		cp.Checkpoint = &cpVal
	}
	if j.SuspendedTask != nil {
		stVal := *j.SuspendedTask
		cp.SuspendedTask = &stVal
	}
	return &cp
}

// pruneOldDoneLocked bounds RAM & SQLite growth by keeping only the most recent maxRetainedDoneJobs completed jobs
// (never touching queued, running, suspended, or error jobs).
func (q *Queue) pruneOldDoneLocked() []string {
	var doneIndices []int
	for i, j := range q.jobs {
		if j.Status == "done" {
			doneIndices = append(doneIndices, i)
		}
	}
	excess := len(doneIndices) - maxRetainedDoneJobs
	if excess <= 0 {
		return nil
	}
	dropIdx := make(map[int]bool, excess)
	removedIDs := make([]string, 0, excess)
	for i := 0; i < excess; i++ {
		idx := doneIndices[i]
		dropIdx[idx] = true
		removedIDs = append(removedIDs, q.jobs[idx].ID)
	}
	kept := make([]*Job, 0, len(q.jobs)-excess)
	for i, j := range q.jobs {
		if !dropIdx[i] {
			kept = append(kept, j)
		}
	}
	q.jobs = kept
	return removedIDs
}

// persistJobOrdered writes a job snapshot to SQLite completely outside q.mu while enforcing
// monotonic per-job revision ordering so concurrent off-lock saves can never regress newer state
// or resurrect a deleted/pruned job.
func (q *Queue) persistJobOrdered(snap *Job, seq uint64) {
	if q.store == nil || snap == nil || snap.ID == "" {
		return
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return
	}
	q.persistMu.Lock()
	if _, deleted := q.deletedPersisted[snap.ID]; deleted {
		q.persistMu.Unlock()
		return
	}
	if seq > 0 && seq <= q.persistedRev[snap.ID] {
		q.persistMu.Unlock()
		return
	}
	if err := q.store.SavePushJob(snap.ID, snap.Code, snap.Status, string(b), snap.CreatedAt, time.Now().UnixMilli()); err == nil && seq > 0 {
		q.persistedRev[snap.ID] = seq
	}
	q.persistMu.Unlock()
}

func (q *Queue) deletePersistedJob(id string) {
	if id == "" {
		return
	}
	q.persistMu.Lock()
	if len(q.deletedPersisted) >= 512 {
		q.deletedPersisted = make(map[string]struct{}, 64)
	}
	q.deletedPersisted[id] = struct{}{}
	delete(q.persistedRev, id)
	if q.store != nil {
		_ = q.store.DeletePushJob(id)
	}
	q.persistMu.Unlock()
}

func (q *Queue) persistJobLocked(j *Job) {
	if q.store == nil || j == nil {
		return
	}
	q.persistJobOrdered(cloneJob(j), q.rev)
}

const maxQueueSSESubscribers = 64

// Subscribe registers an SSE subscriber channel and returns an unsubscribe closure.
// Returns (nil, noop) when the active subscriber cap is reached.
func (q *Queue) Subscribe() (<-chan Event, func()) {
	q.subMu.Lock()
	if len(q.subscribers) >= maxQueueSSESubscribers {
		q.subMu.Unlock()
		return nil, func() {}
	}
	ch := make(chan Event, 32)
	// Push immediate snapshot BEFORE registering in q.subscribers so it can never deadlock or arrive out-of-order.
	q.subMu.Unlock()

	ch <- Event{Type: "snapshot", Jobs: q.ListJobs()}

	q.subMu.Lock()
	if len(q.subscribers) >= maxQueueSSESubscribers {
		q.subMu.Unlock()
		return nil, func() {}
	}
	q.subscribers[ch] = struct{}{}
	q.subMu.Unlock()

	return ch, func() {
		q.subMu.Lock()
		delete(q.subscribers, ch)
		q.subMu.Unlock()
	}
}

func (q *Queue) broadcast(ev Event) {
	q.subMu.RLock()
	defer q.subMu.RUnlock()
	for ch := range q.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
}

// ListJobs returns a thread-safe snapshot of all tracked jobs.
func (q *Queue) ListJobs() []*Job {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.snapshotJobsLocked()
}

// SetOnPlayReady registers a hook called once 115 files are renamed & indexed in SQLite.
func (q *Queue) SetOnPlayReady(fn func(job *Job, items []media.Item)) {
	q.mu.Lock()
	q.onPlayReady = fn
	q.mu.Unlock()
}

// Enqueue adds a new push job (deduplicating active codes and enforcing single-active autoPlay).
func (q *Queue) Enqueue(rawCode, magnet, root string, minSizeMB int64, autoPlay bool) (*Job, bool, error) {
	job, deduped, _, err := q.enqueueInternal(rawCode, magnet, root, minSizeMB, autoPlay, false, "")
	return job, deduped, err
}

// EnqueueEmby adds a push job with parallel Emby STRM sync enabled (upgrading an existing active job if present).
// needsPreStage is true when a new job was created or an existing non-Emby job was freshly upgraded to EmbySync.
func (q *Queue) EnqueueEmby(rawCode, magnet, root string, minSizeMB int64, autoPlay bool, playBaseURL string) (*Job, bool, bool, error) {
	return q.enqueueInternal(rawCode, magnet, root, minSizeMB, autoPlay, true, playBaseURL)
}

func (q *Queue) enqueueInternal(rawCode, magnet, root string, minSizeMB int64, autoPlay bool, embySync bool, playBaseURL string) (*Job, bool, bool, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return nil, false, false, fmt.Errorf("无效番号: %q", rawCode)
	}
	magnet = strings.TrimSpace(magnet)
	if magnet == "" {
		return nil, false, false, fmt.Errorf("磁力或下载链接不能为空")
	}
	q.mu.Lock()
	if strings.TrimSpace(root) == "" {
		root = q.defaultRoot
	}
	if minSizeMB < 0 {
		minSizeMB = q.defaultMinMB
	}
	// Deduplicate against queued / running / suspended jobs
	canon := media.CanonicalCodeKey(code)
	for _, existing := range q.jobs {
		if (existing.Status == "queued" || existing.Status == "running" || existing.Status == "suspended") && media.CanonicalCodeKey(existing.Code) == canon {
			changed := false
			newlyUpgraded := false
			if embySync && !existing.EmbySync {
				existing.EmbySync = true
				newlyUpgraded = true
				if strings.TrimSpace(playBaseURL) != "" && existing.PlayBaseURL == "" {
					existing.PlayBaseURL = strings.TrimRight(strings.TrimSpace(playBaseURL), "/")
				}
				if existing.EmbyStatus == "" {
					existing.EmbyStatus = "scraping"
				}
				existing.Logs = append(existing.Logs, "已关联并发 Emby 预刮削与 STRM 自动入库…")
				existing.LatestLine = "已关联并发 Emby 预刮削与 STRM 自动入库…"
				changed = true
			}
			if autoPlay && !existing.AutoPlay && (existing.Status == "queued" || existing.Status == "running") {
				otherAuto := false
				for _, o := range q.jobs {
					if o.ID != existing.ID && (o.Status == "queued" || o.Status == "running") && o.AutoPlay {
						otherAuto = true
						break
					}
				}
				if !otherAuto {
					existing.AutoPlay = true
					changed = true
				}
			}
			if changed {
				q.bumpRevLocked()
			}
			snap := cloneJob(existing)
			rev := q.rev
			q.mu.Unlock()
			if changed {
				q.persistJobOrdered(snap, rev)
				q.broadcast(Event{Type: "job_update", Job: snap})
			}
			return snap, true, newlyUpgraded, nil
		}
	}
	// Single-active-autoPlay guard
	otherAuto := false
	for _, existing := range q.jobs {
		if (existing.Status == "queued" || existing.Status == "running") && existing.AutoPlay {
			otherAuto = true
			break
		}
	}
	effAuto := autoPlay && !otherAuto

	now := time.Now().UnixMilli()
	initLine := "已进入 LE 服务端推送队列…"
	embyStatus := ""
	if embySync {
		initLine = "已开启多线程并发：115 离线 + Emby 预刮削同步启动…"
		embyStatus = "scraping"
	}
	job := &Job{
		ID:           "job_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		Code:         code,
		Magnet:       magnet,
		Root:         strings.Trim(root, "/"),
		MinSizeBytes: minSizeMB * 1024 * 1024,
		AutoPlay:     effAuto,
		EmbySync:     embySync,
		EmbyStatus:   embyStatus,
		PlayBaseURL:  strings.TrimRight(strings.TrimSpace(playBaseURL), "/"),
		Status:       "queued",
		Progress:     8,
		Logs:         []string{initLine},
		LatestLine:   initLine,
		CreatedAt:    now,
	}
	q.jobs = append(q.jobs, job)
	q.bumpRevLocked()
	snap := cloneJob(job)
	rev := q.rev
	q.mu.Unlock()

	q.persistJobOrdered(snap, rev)
	q.broadcast(Event{Type: "job_update", Job: snap})
	q.signalWakeup()
	return snap, false, true, nil
}

// CreateEmbyOnlyJob tracks a fast Emby STRM + MTT scrape task for works already indexed in 115
// so live progress appears in both the JavDB floating tray and /admin queue without touching 115.
// Returns deduped=true when an identical EmbyOnly job is already running (caller must not spawn a 2nd ingest).
func (q *Queue) CreateEmbyOnlyJob(rawCode string, items []media.Item) (*Job, bool, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return nil, false, fmt.Errorf("无效番号: %q", rawCode)
	}
	now := time.Now().UnixMilli()
	q.mu.Lock()
	canon := media.CanonicalCodeKey(code)
	for _, existing := range q.jobs {
		if existing.EmbyOnly && existing.Status == "running" && media.CanonicalCodeKey(existing.Code) == canon {
			snap := cloneJob(existing)
			q.mu.Unlock()
			return snap, true, nil
		}
	}
	job := &Job{
		ID:         "emby_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
		Code:       code,
		Root:       q.defaultRoot,
		EmbySync:   true,
		EmbyOnly:   true,
		EmbyStatus: "scraping",
		Status:     "running",
		Progress:   20,
		Logs:       []string{"已在 115 库，并发生成 Emby STRM 与 MTT 预刮削…"},
		LatestLine: "已在 115 库，并发生成 Emby STRM 与 MTT 预刮削…",
		PlayItems:  append([]media.Item(nil), items...),
		CreatedAt:  now,
		StartedAt:  now,
	}
	q.jobs = append(q.jobs, job)
	q.bumpRevLocked()
	snap := cloneJob(job)
	rev := q.rev
	q.mu.Unlock()
	q.persistJobOrdered(snap, rev)
	q.broadcast(Event{Type: "job_update", Job: snap})
	return snap, false, nil
}

// UpdateJobEmby updates Emby sync progress, ItemId, Web URL, and appends a log line onto a tracked job.
func (q *Queue) UpdateJobEmby(jobID, embyStatus, embyItemID, embyURL, logLine string) {
	if strings.TrimSpace(jobID) == "" {
		return
	}
	q.mu.Lock()
	var target *Job
	for _, j := range q.jobs {
		if j.ID == jobID {
			target = j
			break
		}
	}
	if target == nil {
		q.mu.Unlock()
		return
	}
	if embyStatus != "" {
		target.EmbyStatus = embyStatus
	}
	if embyItemID != "" {
		target.EmbyItemID = embyItemID
	}
	if embyURL != "" {
		target.EmbyURL = embyURL
	}
	if clean := strings.TrimSpace(logLine); clean != "" {
		target.Logs = append(target.Logs, clean)
		if len(target.Logs) > 80 {
			target.Logs = target.Logs[len(target.Logs)-80:]
		}
		target.LatestLine = clean
	}
	if target.EmbyOnly {
		switch embyStatus {
		case "scraping":
			target.Progress = maxInt(target.Progress, 35)
		case "scraped", "writing_strm":
			target.Progress = maxInt(target.Progress, 65)
		case "scanning":
			target.Progress = maxInt(target.Progress, 85)
		case "ready":
			target.Progress = 100
		}
	}
	q.bumpRevLocked()
	snap := cloneJob(target)
	rev := q.rev
	q.mu.Unlock()
	q.persistJobOrdered(snap, rev)
	q.broadcast(Event{Type: "job_update", Job: snap})
}

// FinishEmbyOnlyJob finalizes an Emby-only job cleanly into done or error state.
func (q *Queue) FinishEmbyOnlyJob(jobID string, ok bool, errMsg string) {
	if strings.TrimSpace(jobID) == "" {
		return
	}
	q.mu.Lock()
	var target *Job
	for _, j := range q.jobs {
		if j.ID == jobID && j.EmbyOnly {
			target = j
			break
		}
	}
	if target == nil {
		q.mu.Unlock()
		return
	}
	now := time.Now().UnixMilli()
	target.FinishedAt = now
	if target.StartedAt > 0 {
		target.ElapsedSec = fmt.Sprintf("%.1f", float64(now-target.StartedAt)/1000.0)
	}
	if ok {
		target.Status = "done"
		target.Progress = 100
		target.ErrorMessage = ""
	} else {
		target.Status = "error"
		target.EmbyStatus = "error"
		target.ErrorMessage = strings.TrimSpace(errMsg)
		if target.ErrorMessage != "" {
			line := "错误：" + target.ErrorMessage
			target.Logs = append(target.Logs, line)
			target.LatestLine = line
		}
	}
	prunedIDs := q.pruneOldDoneLocked()
	q.bumpRevLocked()
	snap := cloneJob(target)
	rev := q.rev
	q.mu.Unlock()
	q.persistJobOrdered(snap, rev)
	for _, pid := range prunedIDs {
		q.deletePersistedJob(pid)
		q.broadcast(Event{Type: "job_deleted", ID: pid})
	}
	q.broadcast(Event{Type: "job_update", Job: snap})
}

// DeleteJob removes a non-running job from memory and SQLite (and cancels lingering cloud offline task if suspended).
func (q *Queue) DeleteJob(id string) error {
	q.mu.Lock()
	idx := -1
	var cancelHash string
	for i, j := range q.jobs {
		if j.ID == id {
			if j.Status == "running" {
				q.mu.Unlock()
				return fmt.Errorf("任务正在推送中，完成后可删除")
			}
			if j.Status == "suspended" {
				if j.Checkpoint != nil && strings.TrimSpace(j.Checkpoint.TargetHash) != "" {
					cancelHash = strings.ToLower(strings.TrimSpace(j.Checkpoint.TargetHash))
				} else if j.SuspendedTask != nil && strings.TrimSpace(j.SuspendedTask.InfoHash) != "" {
					cancelHash = strings.ToLower(strings.TrimSpace(j.SuspendedTask.InfoHash))
				}
			}
			idx = i
			break
		}
	}
	if idx < 0 {
		q.mu.Unlock()
		return fmt.Errorf("未找到任务 %s", id)
	}
	q.jobs = append(q.jobs[:idx], q.jobs[idx+1:]...)
	q.bumpRevLocked()
	q.mu.Unlock()

	q.deletePersistedJob(id)
	if cancelHash != "" && q.client != nil && q.client.IsLoggedIn() {
		go func(h string) {
			delCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := q.client.DeleteOfflineTask(delCtx, h, false); err != nil {
				log.Printf("DELETE CANCEL SUSPENDED OFFLINE %s | WARN: %v", h, err)
			}
		}(cancelHash)
	}
	q.broadcast(Event{Type: "job_deleted", ID: id})
	return nil
}

// RetryJob resets a failed or suspended job (optionally replacing its magnet/ED2K link) and enqueues it again.
func (q *Queue) RetryJob(id string, overrideMagnet string) (*Job, error) {
	newMag := strings.TrimSpace(overrideMagnet)
	q.mu.Lock()
	var target *Job
	for _, j := range q.jobs {
		if j.ID == id {
			target = j
			break
		}
	}
	if target == nil {
		q.mu.Unlock()
		return nil, fmt.Errorf("未找到任务 %s", id)
	}
	if target.Status == "running" {
		q.mu.Unlock()
		return cloneJob(target), nil
	}
	// Prevent duplicate active jobs for the same canonical code.
	targetCanon := media.CanonicalCodeKey(target.Code)
	for _, j := range q.jobs {
		if j.ID != target.ID && media.CanonicalCodeKey(j.Code) == targetCanon && (j.Status == "queued" || j.Status == "running" || j.Status == "suspended") {
			q.mu.Unlock()
			return nil, fmt.Errorf("番号 %s 已有进行中或挂起的任务（%s），请勿重复重试", target.Code, j.ID)
		}
	}
	if strings.TrimSpace(target.Magnet) == "" && newMag == "" {
		q.mu.Unlock()
		return nil, fmt.Errorf("该任务缺少磁力或 ED2K 链接，请先填写链接再重试")
	}
	// If replacing magnet on a suspended slow-offline job, cancel the old 115 cloud offline task record
	// so it never finishes days later and dumps duplicate/junk files into the already-archived folder!
	var oldHashToCancel string
	if newMag != "" && target.Status == "suspended" {
		if target.Checkpoint != nil && strings.TrimSpace(target.Checkpoint.TargetHash) != "" {
			oldHashToCancel = strings.ToLower(strings.TrimSpace(target.Checkpoint.TargetHash))
		} else if target.SuspendedTask != nil && strings.TrimSpace(target.SuspendedTask.InfoHash) != "" {
			oldHashToCancel = strings.ToLower(strings.TrimSpace(target.SuspendedTask.InfoHash))
		}
		if newHash := MagnetInfoHash(newMag); newHash != "" && strings.EqualFold(newHash, oldHashToCancel) {
			oldHashToCancel = ""
		}
	}
	if newMag != "" {
		target.Magnet = newMag
	}
	target.Status = "queued"
	target.Progress = 8
	target.ErrorMessage = ""
	target.Checkpoint = nil
	target.SuspendedTask = nil
	target.MissingPolls = 0
	if newMag != "" {
		if oldHashToCancel != "" {
			target.Logs = append(target.Logs, fmt.Sprintf("已在 WebUI 替换链接并异步取消旧离线任务（%s），重新加入队列…", oldHashToCancel[:min(8, len(oldHashToCancel))]))
			target.LatestLine = "已在 WebUI 替换链接并取消旧离线任务，重新加入队列…"
		} else {
			target.Logs = append(target.Logs, "已在 WebUI 替换链接并重新加入队列…")
			target.LatestLine = "已在 WebUI 替换链接并重新加入队列…"
		}
	} else {
		target.Logs = append(target.Logs, "已重新加入队列等待重试…")
		target.LatestLine = "已重新加入队列等待重试…"
	}
	q.bumpRevLocked()
	snap := cloneJob(target)
	rev := q.rev
	q.mu.Unlock()

	q.persistJobOrdered(snap, rev)
	if oldHashToCancel != "" && q.client != nil && q.client.IsLoggedIn() {
		go func(h string) {
			delCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := q.client.DeleteOfflineTask(delCtx, h, false); err != nil {
				log.Printf("RETRY CANCEL OLD OFFLINE %s | WARN: %v", h, err)
			} else {
				log.Printf("RETRY CANCEL OLD OFFLINE %s | OK", h)
			}
		}(oldHashToCancel)
	}

	q.broadcast(Event{Type: "job_update", Job: snap})
	q.signalWakeup()
	return snap, nil
}

// RecordExternalError persists a client-side (userscript) error as an actionable error job so it can be fixed in /admin WebUI.
func (q *Queue) RecordExternalError(rawCode, magnet, errMsg, note string) (*Job, error) {
	code := media.NormalizeCode(rawCode)
	if code == "" {
		return nil, fmt.Errorf("无效番号: %q", rawCode)
	}
	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		msg = "前端提交推送失败"
	}
	cleanMag := strings.TrimSpace(magnet)
	now := time.Now().UnixMilli()

	q.mu.Lock()
	canon := media.CanonicalCodeKey(code)
	// Never create a parallel ghost error job if this code is already queued, running, or suspended on the server!
	for _, existing := range q.jobs {
		if (existing.Status == "queued" || existing.Status == "running" || existing.Status == "suspended") && media.CanonicalCodeKey(existing.Code) == canon {
			snap := cloneJob(existing)
			q.mu.Unlock()
			return snap, nil
		}
	}
	// Update an existing error job for the same code instead of flooding duplicates.
	var target *Job
	for i := len(q.jobs) - 1; i >= 0; i-- {
		if q.jobs[i].Status == "error" && media.CanonicalCodeKey(q.jobs[i].Code) == canon {
			target = q.jobs[i]
			break
		}
	}
	if target == nil {
		target = &Job{
			ID:           "job_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
			Code:         code,
			Magnet:       cleanMag,
			Root:         q.defaultRoot,
			MinSizeBytes: q.defaultMinMB * 1024 * 1024,
			Status:       "error",
			Progress:     20,
			CreatedAt:    now,
		}
		q.jobs = append(q.jobs, target)
	} else if cleanMag != "" {
		target.Magnet = cleanMag
	}
	target.Status = "error"
	target.ErrorMessage = msg
	line := "油猴端报错：" + msg
	if cleanNote := strings.TrimSpace(note); cleanNote != "" {
		line += "（" + cleanNote + "）"
	}
	target.Logs = append(target.Logs, line)
	if len(target.Logs) > 80 {
		target.Logs = target.Logs[len(target.Logs)-80:]
	}
	target.LatestLine = line
	q.bumpRevLocked()
	snap := cloneJob(target)
	rev := q.rev
	q.mu.Unlock()

	q.persistJobOrdered(snap, rev)
	q.broadcast(Event{Type: "job_update", Job: snap})
	return snap, nil
}

func (q *Queue) workerLoop(ctx context.Context) {
	for {
		job := q.pickNextQueued()
		if job == nil {
			select {
			case <-ctx.Done():
				return
			case <-q.wakeupCh:
				continue
			}
		}
		q.executeJobSafe(ctx, job)
	}
}

func (q *Queue) executeJobSafe(ctx context.Context, job *Job) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("PUSH %s | PANIC RECOVERED: %v", job.Code, r)
			q.mu.Lock()
			q.invalidatePreparedLocked(job.Root, job.Code)
			if job.Status == "running" {
				job.Status = "error"
				job.ErrorMessage = fmt.Sprintf("内部异常：%v", r)
				job.Logs = append(job.Logs, "错误："+job.ErrorMessage)
				job.LatestLine = "错误：" + job.ErrorMessage
				q.bumpRevLocked()
				snap := cloneJob(job)
				rev := q.rev
				q.mu.Unlock()
				q.persistJobOrdered(snap, rev)
				q.broadcast(Event{Type: "job_update", Job: snap})
				return
			}
			q.mu.Unlock()
		}
	}()
	q.executeJob(ctx, job)
}

func (q *Queue) pickNextQueued() *Job {
	q.mu.Lock()
	var chosen *Job
	var snap *Job
	var rev uint64
	for _, j := range q.jobs {
		if j.Status == "queued" && !j.EmbyOnly {
			j.Status = "running"
			if j.StartedAt == 0 {
				j.StartedAt = time.Now().UnixMilli()
			}
			q.bumpRevLocked()
			chosen = j
			snap = cloneJob(j)
			rev = q.rev
			break
		}
	}
	q.mu.Unlock()
	if snap != nil {
		q.persistJobOrdered(snap, rev)
		q.broadcast(Event{Type: "job_update", Job: snap})
	}
	return chosen
}

func (q *Queue) appendLog(job *Job, line string) {
	clean := strings.TrimSpace(line)
	if clean == "" {
		return
	}
	q.mu.Lock()
	job.Logs = append(job.Logs, clean)
	if len(job.Logs) > 80 {
		job.Logs = job.Logs[len(job.Logs)-80:]
	}
	job.LatestLine = clean
	prevProg := job.Progress
	job.Progress = inferProgress(clean, job.Progress)
	prunedIDs := q.pruneOldDoneLocked()
	q.bumpRevLocked()
	snap := cloneJob(job)
	rev := q.rev
	shouldPersist := job.Progress != prevProg || len(job.Logs) <= 2 || strings.Contains(clean, "完成") || strings.Contains(clean, "错误") || strings.Contains(clean, "挂起")
	q.mu.Unlock()
	if shouldPersist {
		q.persistJobOrdered(snap, rev)
	}
	for _, pid := range prunedIDs {
		q.deletePersistedJob(pid)
		q.broadcast(Event{Type: "job_deleted", ID: pid})
	}
	q.broadcast(Event{Type: "job_update", Job: snap})
}

func inferProgress(line string, cur int) int {
	switch {
	case strings.Contains(line, "直落目标目录") || strings.Contains(line, "续接已提交"):
		return maxInt(cur, 24)
	case strings.Contains(line, "已直接提交离线"):
		return maxInt(cur, 38)
	case strings.Contains(line, "downloading") || strings.Contains(line, "等待离线任务"):
		return maxInt(cur, 52)
	case strings.Contains(line, "finished") || strings.Contains(line, "离线阶段已完成"):
		return maxInt(cur, 68)
	case strings.Contains(line, "发现 ") || strings.Contains(line, "筛选完成"):
		return maxInt(cur, 80)
	case strings.Contains(line, "已写入播放索引"):
		return maxInt(cur, 94)
	case strings.HasPrefix(line, "完成"):
		return 100
	default:
		return cur
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (q *Queue) executeJob(ctx context.Context, job *Job) {
	execStart := time.Now()
	q.mu.RLock()
	jobRoot := job.Root
	jobCode := job.Code
	hasCP := job.Checkpoint != nil
	q.mu.RUnlock()

	preparedCID, preparedPre := "", []drive.FileItem(nil)
	if !hasCP {
		preparedCID, preparedPre = q.consumePreparedFolder(jobRoot, jobCode)
	}

	var embyHookFired sync.Once
	firePlayReadyHook := func(snap *Job, items []media.Item) {
		if snap == nil || len(items) == 0 {
			return
		}
		q.mu.RLock()
		hook := q.onPlayReady
		q.mu.RUnlock()
		if hook != nil {
			embyHookFired.Do(func() {
				// Track onPlayReady goroutine under q.wg (safe: executeJob runs inside workerLoop which holds q.wg > 0)
				// so queue.Stop() waits for Emby FinalizeAfterPush before srv.Close() tears down Emby/MTT/SQLite!
				q.wg.Add(1)
				go func(s *Job, its []media.Item) {
					defer q.wg.Done()
					hook(s, its)
				}(snap, append([]media.Item(nil), items...))
			})
		}
	}

	q.mu.RLock()
	req := PushRequest{
		Code:                job.Code,
		Magnet:              job.Magnet,
		Root:                job.Root,
		MinSizeBytes:        job.MinSizeBytes,
		AllowZeroMinSize:    true,
		PreparedCID:         preparedCID,
		PreparedPreExisting: preparedPre,
		ResumeCheckpoint:    job.Checkpoint,
		PreResolvedTask:     job.preResolved,
		SuspendAfter:        q.suspendAfter,
		OnLog: func(line string) {
			q.appendLog(job, line)
		},
		OnCheckpoint: func(cp Checkpoint) {
			q.mu.Lock()
			cpCopy := cp
			job.Checkpoint = &cpCopy
			q.bumpRevLocked()
			snap := cloneJob(job)
			rev := q.rev
			q.mu.Unlock()
			q.persistJobOrdered(snap, rev)
		},
		OnFilesReady: func(items []media.Item) {
			if q.store != nil && len(items) > 0 {
				if saved, err := q.store.UpsertItems(items); err == nil && len(saved) > 0 {
					q.mu.Lock()
					job.PlayItems = saved
					q.bumpRevLocked()
					snap := cloneJob(job)
					rev := q.rev
					q.mu.Unlock()
					q.persistJobOrdered(snap, rev)
					if q.resolver != nil {
						q.resolver.PrewarmAsync(saved, "")
					}
					log.Printf("PUSH %s | PLAY_READY (%dms, prewarm=true, prepared=%v)", job.Code, time.Since(execStart).Milliseconds(), preparedCID != "")
					q.appendLog(job, fmt.Sprintf("已写入播放索引并预热 302（%s）", saved[0].PickCode))
					q.broadcast(Event{Type: "play_ready", Job: snap})
					firePlayReadyHook(snap, saved)
				}
			}
		},
	}
	q.mu.RUnlock()

	res, err := RunPush(ctx, q.client, req)
	if err != nil {
		// On graceful service shutdown, keep the job queued with its checkpoint instead of marking it failed!
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			q.mu.Lock()
			job.Status = "queued"
			job.Logs = append(job.Logs, "服务正在重启，已保留断点待下次启动自动续跑…")
			job.LatestLine = "服务正在重启，已保留断点待下次启动自动续跑…"
			q.bumpRevLocked()
			snap := cloneJob(job)
			rev := q.rev
			q.mu.Unlock()
			q.persistJobOrdered(snap, rev)
			return
		}
		log.Printf("PUSH %s | ERR (%dms): %v", job.Code, time.Since(execStart).Milliseconds(), err)
		q.mu.Lock()
		q.invalidatePreparedLocked(job.Root, job.Code)
		job.Status = "error"
		job.ErrorMessage = err.Error()
		job.Logs = append(job.Logs, "错误："+err.Error())
		job.LatestLine = "错误：" + err.Error()
		q.bumpRevLocked()
		snap := cloneJob(job)
		rev := q.rev
		q.mu.Unlock()
		q.persistJobOrdered(snap, rev)
		q.broadcast(Event{Type: "job_update", Job: snap})
		return
	}

	if res.Suspended {
		log.Printf("PUSH %s | SUSPENDED (%dms)", job.Code, time.Since(execStart).Milliseconds())
		q.mu.Lock()
		q.invalidatePreparedLocked(job.Root, job.Code)
		job.Status = "suspended"
		job.AutoPlay = false // Slow downloads never hijack PotPlayer later!
		job.SuspendedAt = time.Now().UnixMilli()
		job.Checkpoint = res.Checkpoint
		job.SuspendedTask = res.Task
		job.preResolved = nil
		pct := 0.0
		if res.Task != nil {
			pct = res.Task.Percent
		}
		note := fmt.Sprintf("离线超 %ds 未秒离，已挂起并每 %ds 后台续查（当前 %.1f%%），不阻塞队列", int(q.suspendAfter.Seconds()), int(q.suspendPoll.Seconds()), pct)
		job.Logs = append(job.Logs, note)
		job.LatestLine = note
		q.bumpRevLocked()
		snap := cloneJob(job)
		rev := q.rev
		q.mu.Unlock()
		q.persistJobOrdered(snap, rev)
		q.broadcast(Event{Type: "job_update", Job: snap})
		return
	}

	// Ensure final items are persisted
	if q.store != nil && len(res.PlayItems) > 0 {
		if saved, err := q.store.UpsertItems(res.PlayItems); err == nil && len(saved) > 0 {
			res.PlayItems = saved
			if q.resolver != nil {
				q.resolver.PrewarmAsync(saved, "")
			}
		}
	}

	log.Printf("PUSH %s | DONE (%dms, prepared=%v)", job.Code, time.Since(execStart).Milliseconds(), preparedCID != "")
	q.mu.Lock()
	q.invalidatePreparedLocked(job.Root, job.Code)
	job.Status = "done"
	job.Progress = 100
	job.FinishedAt = time.Now().UnixMilli()
	job.ElapsedSec = fmt.Sprintf("%.1f", float64(job.FinishedAt-job.StartedAt)/1000.0)
	job.FinalFolderID = res.FinalFolderID
	job.TargetVideos = res.TargetVideos
	job.PlayItems = res.PlayItems
	job.Checkpoint = nil
	job.SuspendedTask = nil
	job.preResolved = nil
	prunedIDs := q.pruneOldDoneLocked()
	q.bumpRevLocked()
	snap := cloneJob(job)
	rev := q.rev
	q.mu.Unlock()
	q.persistJobOrdered(snap, rev)
	for _, pid := range prunedIDs {
		q.deletePersistedJob(pid)
		q.broadcast(Event{Type: "job_deleted", ID: pid})
	}
	q.broadcast(Event{Type: "job_update", Job: snap})
	if len(res.PlayItems) > 0 {
		firePlayReadyHook(snap, res.PlayItems)
	}
}

func (q *Queue) suspendedPollLoop(ctx context.Context) {
	for {
		q.mu.RLock()
		interval := q.suspendPoll
		q.mu.RUnlock()
		if interval < 5*time.Second {
			interval = 20 * time.Second
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			_, _ = q.PollSuspendedOnce(ctx)
		}
	}
}

func (q *Queue) jobStillSuspendedLocked(target *Job, expectCP *Checkpoint) bool {
	if target == nil || target.Status != "suspended" || target.Checkpoint != expectCP {
		return false
	}
	for _, j := range q.jobs {
		if j == target {
			return true
		}
	}
	return false
}

// PollSuspendedOnce checks all suspended jobs using paginated ListOfflineTasks calls (up to 5 pages).
func (q *Queue) PollSuspendedOnce(ctx context.Context) (int, error) {
	q.pollMu.Lock()
	defer q.pollMu.Unlock()

	q.mu.RLock()
	var suspended []*Job
	for _, j := range q.jobs {
		if j.Status == "suspended" {
			suspended = append(suspended, j)
		}
	}
	q.mu.RUnlock()
	if len(suspended) == 0 || !q.client.IsLoggedIn() {
		return 0, nil
	}

	res, err := q.client.ListOfflineTasks(ctx, 1)
	if err != nil {
		return 0, err
	}
	allTasks := append([]drive.OfflineTask(nil), res.Tasks...)
	loadedPages := 1
	maxPages := int(res.PageCount)
	if maxPages > 5 {
		maxPages = 5
	}
	if maxPages < 2 && len(res.Tasks) >= 20 {
		maxPages = 2
	}
	resumedCount := 0

	for _, job := range suspended {
		q.mu.RLock()
		if !q.jobStillSuspendedLocked(job, job.Checkpoint) {
			q.mu.RUnlock()
			continue
		}
		cp := job.Checkpoint
		magnet := job.Magnet
		var targetHash, targetCID string
		preMap := make(map[string]struct{})
		if cp != nil {
			targetHash = cp.TargetHash
			targetCID = cp.TargetCID
			for _, ex := range cp.PreExisting {
				preMap[ex.ID] = struct{}{}
			}
		}
		q.mu.RUnlock()

		task := FindOfflineTask(allTasks, targetHash, targetCID, magnet)
		for task == nil && loadedPages < maxPages {
			nextPage := loadedPages + 1
			resNext, errNext := q.client.ListOfflineTasks(ctx, nextPage)
			loadedPages = nextPage
			if errNext != nil || len(resNext.Tasks) == 0 {
				break
			}
			allTasks = append(allTasks, resNext.Tasks...)
			task = FindOfflineTask(allTasks, targetHash, targetCID, magnet)
		}

		if task != nil {
			if task.IsFinished() {
				q.mu.Lock()
				if !q.jobStillSuspendedLocked(job, cp) {
					q.mu.Unlock()
					continue
				}
				if job.Checkpoint != nil {
					job.Checkpoint.OfflineFinished = true
					job.Checkpoint.TaskFileID = task.FileID
					if task.InfoHash != "" {
						job.Checkpoint.TargetHash = task.InfoHash
					}
				}
				job.preResolved = task
				job.Status = "queued"
				job.AutoPlay = false
				job.FromSuspended = true
				job.Progress = 68
				job.MissingPolls = 0
				job.Logs = append(job.Logs, "后台检测到 115 离线完成，自动入队整理入库…")
				job.LatestLine = "后台检测到 115 离线完成，自动入队整理入库…"
				q.bumpRevLocked()
				snap := cloneJob(job)
				rev := q.rev
				q.mu.Unlock()
				q.persistJobOrdered(snap, rev)
				q.broadcast(Event{Type: "job_update", Job: snap})
				resumedCount++
				continue
			}
			if task.IsFailed() {
				q.mu.Lock()
				if !q.jobStillSuspendedLocked(job, cp) {
					q.mu.Unlock()
					continue
				}
				job.Status = "error"
				job.ErrorMessage = fmt.Sprintf("115 离线任务失败（%s）", task.StatusText)
				job.Logs = append(job.Logs, "错误："+job.ErrorMessage)
				job.LatestLine = "错误：" + job.ErrorMessage
				q.bumpRevLocked()
				snap := cloneJob(job)
				rev := q.rev
				q.mu.Unlock()
				q.persistJobOrdered(snap, rev)
				if task.InfoHash != "" {
					go func(h string) {
						delCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_ = q.client.DeleteOfflineTask(delCtx, h, false)
					}(task.InfoHash)
				}
				q.broadcast(Event{Type: "job_update", Job: snap})
				continue
			}
			q.mu.Lock()
			if !q.jobStillSuspendedLocked(job, cp) {
				q.mu.Unlock()
				continue
			}
			nextLine := fmt.Sprintf("115 云端离线中 %.1f%%，后台每 %ds 续查，不阻塞队列", task.Percent, int(q.suspendPoll.Seconds()))
			prevTask := job.SuspendedTask
			changed := job.MissingPolls != 0 || job.LatestLine != nextLine || prevTask == nil ||
				prevTask.Status != task.Status || prevTask.StatusText != task.StatusText ||
				fmt.Sprintf("%.1f", prevTask.Percent) != fmt.Sprintf("%.1f", task.Percent)
			job.MissingPolls = 0
			job.SuspendedTask = task
			job.LatestLine = nextLine
			var snap *Job
			var rev uint64
			if changed {
				q.bumpRevLocked()
				snap = cloneJob(job)
				rev = q.rev
			}
			q.mu.Unlock()
			if snap != nil {
				q.persistJobOrdered(snap, rev)
				q.broadcast(Event{Type: "job_update", Job: snap})
			}
		} else {
			// Check if files already landed directly in targetCID
			landed := false
			if targetCID != "" {
				if liveItems, err := q.client.ListFiles(ctx, targetCID); err == nil {
					for _, it := range liveItems {
						if _, old := preMap[it.ID]; !old {
							landed = true
							break
						}
					}
				}
			}
			if landed {
				q.mu.Lock()
				if !q.jobStillSuspendedLocked(job, cp) {
					q.mu.Unlock()
					continue
				}
				if job.Checkpoint != nil {
					job.Checkpoint.OfflineFinished = true
				}
				job.Status = "queued"
				job.AutoPlay = false
				job.FromSuspended = true
				job.Progress = 68
				job.MissingPolls = 0
				job.Logs = append(job.Logs, "检测到目标目录已落地新文件，自动入队整理入库…")
				job.LatestLine = "检测到目标目录已落地新文件，自动入队整理入库…"
				q.bumpRevLocked()
				snap := cloneJob(job)
				rev := q.rev
				q.mu.Unlock()
				q.persistJobOrdered(snap, rev)
				q.broadcast(Event{Type: "job_update", Job: snap})
				resumedCount++
			} else {
				q.mu.Lock()
				if !q.jobStillSuspendedLocked(job, cp) {
					q.mu.Unlock()
					continue
				}
				job.MissingPolls++
				if job.MissingPolls >= 3 {
					job.Status = "error"
					job.ErrorMessage = "115 离线任务已消失或被取消，请重试"
					job.Logs = append(job.Logs, "错误："+job.ErrorMessage)
					job.LatestLine = "错误：" + job.ErrorMessage
				}
				q.bumpRevLocked()
				snap := cloneJob(job)
				rev := q.rev
				q.mu.Unlock()
				q.persistJobOrdered(snap, rev)
				q.broadcast(Event{Type: "job_update", Job: snap})
			}
		}
	}

	if resumedCount > 0 {
		q.signalWakeup()
	}
	return resumedCount, nil
}
