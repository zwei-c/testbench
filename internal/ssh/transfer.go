package ssh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"testbench/internal/store"
)

const (
	maxConcurrentRemoteTransfers = 3
	maxQueuedRemoteTransfers     = 32
	maxRetainedRemoteTransfers   = 50
	transferProgressInterval     = 150 * time.Millisecond
	sftpStreamWorkers            = 4
	sftpStreamBufferSize         = 128 * 1024
	maxTransferWalkDepth         = 64
	transferProbeTimeout         = 15 * time.Second
	transferCleanupWaitTimeout   = 30 * time.Second
)

var (
	ErrTransferManagerClosed  = errors.New("remote transfer manager is shutting down")
	ErrTransferNotFound       = errors.New("remote transfer task not found")
	ErrTransferQueueFull      = errors.New("遠端傳輸佇列已滿，請等待現有任務完成後再試")
	ErrTransferHostDeleting   = errors.New("主機正在刪除，無法建立遠端傳輸")
	ErrTransferPaused         = errors.New("遠端傳輸暫時停止，系統維護中，請稍後再試")
	ErrTransferCleanupTimeout = errors.New("等待遠端傳輸清理逾時")
)

// TransferTaskStatus represents the lifecycle state of a remote-to-remote transfer task.
type TransferTaskStatus string

const (
	TransferStatusQueued   TransferTaskStatus = "queued"
	TransferStatusProbing  TransferTaskStatus = "probing"
	TransferStatusRunning  TransferTaskStatus = "running"
	TransferStatusDone     TransferTaskStatus = "done"
	TransferStatusCanceled TransferTaskStatus = "canceled"
	TransferStatusError    TransferTaskStatus = "error"
)

// TransferTaskInfo is the immutable JSON snapshot of a remote transfer task.
type TransferTaskInfo struct {
	ID               string             `json:"id"`
	SourceHostID     string             `json:"source_host_id"`
	SourceHostName   string             `json:"source_host_name"`
	DestHostID       string             `json:"dest_host_id"`
	DestHostName     string             `json:"dest_host_name"`
	RelayHostID      string             `json:"relay_host_id,omitempty"`
	RelayHostName    string             `json:"relay_host_name,omitempty"`
	DestDir          string             `json:"dest_dir"`
	Items            []TransferItem     `json:"items"`
	ItemCount        int                `json:"item_count"`
	Label            string             `json:"label"`
	Mode             TransferMode       `json:"mode"`
	Conflict         TransferConflict   `json:"conflict"`
	Compress         bool               `json:"compress"`
	RouteKind        TransferRouteKind  `json:"route_kind"`
	RouteLabel       string             `json:"route_label"`
	Engine           TransferEngine     `json:"engine,omitempty"`
	Status           TransferTaskStatus `json:"status"`
	Stage            string             `json:"stage,omitempty"`
	TotalBytes       int64              `json:"total_bytes"`
	TransferredBytes int64              `json:"transferred_bytes"`
	Percent          int                `json:"percent"`
	SpeedBPS         float64            `json:"speed_bps"`
	FilesTotal       int                `json:"files_total"`
	FilesDone        int                `json:"files_done"`
	CurrentFile      string             `json:"current_file,omitempty"`
	FallbackReason   string             `json:"fallback_reason,omitempty"`
	Error            string             `json:"error,omitempty"`
	CreatedAt        string             `json:"created_at"`
	CompletedAt      string             `json:"completed_at,omitempty"`
}

// TransferEvent is emitted over the event hub whenever a transfer task changes state.
type TransferEvent struct {
	Type string           `json:"type"` // "added" | "progress" | "updated" | "removed"
	Task TransferTaskInfo `json:"task"`
}

type remoteTransferTask struct {
	mu               sync.Mutex
	id               string
	req              TransferRequest
	sourceHostName   string
	destHostName     string
	relayHostID      string
	relayHostName    string
	label            string
	routeKind        TransferRouteKind
	routeLabel       string
	engine           TransferEngine
	status           TransferTaskStatus
	stage            string
	totalBytes       int64
	transferredBytes int64
	percent          int
	speedBPS         float64
	filesTotal       int
	filesDone        int
	currentFile      string
	fallbackReason   string
	errMsg           string
	createdAt        time.Time
	completedAt      time.Time
	canceled         atomic.Bool
	cancel           context.CancelFunc
	runDone          chan struct{}
	// involvedHostIDs contains every host that any candidate route may touch
	// (source, destination, relay, pivots, and jump hops). It is populated at
	// admission time and refreshed after each re-plan.
	involvedHostIDs map[string]struct{}
}

func (t *remoteTransferTask) snapshot() TransferTaskInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	itemsCopy := append([]TransferItem(nil), t.req.Items...)
	info := TransferTaskInfo{
		ID:               t.id,
		SourceHostID:     t.req.SourceHostID,
		SourceHostName:   t.sourceHostName,
		DestHostID:       t.req.DestHostID,
		DestHostName:     t.destHostName,
		RelayHostID:      t.relayHostID,
		RelayHostName:    t.relayHostName,
		DestDir:          t.req.DestDir,
		Items:            itemsCopy,
		ItemCount:        len(itemsCopy),
		Label:            t.label,
		Mode:             t.req.Mode,
		Conflict:         t.req.Conflict,
		Compress:         t.req.Compress,
		RouteKind:        t.routeKind,
		RouteLabel:       t.routeLabel,
		Engine:           t.engine,
		Status:           t.status,
		Stage:            t.stage,
		TotalBytes:       t.totalBytes,
		TransferredBytes: t.transferredBytes,
		Percent:          t.percent,
		SpeedBPS:         t.speedBPS,
		FilesTotal:       t.filesTotal,
		FilesDone:        t.filesDone,
		CurrentFile:      t.currentFile,
		FallbackReason:   t.fallbackReason,
		Error:            t.errMsg,
		CreatedAt:        t.createdAt.UTC().Format(time.RFC3339),
	}
	if !t.completedAt.IsZero() {
		info.CompletedAt = t.completedAt.UTC().Format(time.RFC3339)
	}
	return info
}

func (t *remoteTransferTask) isActive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.isActiveLocked()
}

func (t *remoteTransferTask) isActiveLocked() bool {
	return t.status == TransferStatusQueued || t.status == TransferStatusProbing || t.status == TransferStatusRunning
}

// involvesHostLocked reports whether any candidate route of the task touches
// hostID. Callers must hold t.mu. Tasks created before involvedHostIDs was
// populated fall back to the request endpoints.
func (t *remoteTransferTask) involvesHostLocked(hostID string) bool {
	if hostID == "" {
		return false
	}
	if len(t.involvedHostIDs) > 0 {
		_, ok := t.involvedHostIDs[hostID]
		return ok
	}
	return t.req.SourceHostID == hostID || t.req.DestHostID == hostID || t.relayHostID == hostID
}

// cancelIfActiveLocked marks the task canceled and returns its cancel function.
// Callers must hold t.mu.
func (t *remoteTransferTask) cancelIfActiveLocked() context.CancelFunc {
	if !t.isActiveLocked() {
		return nil
	}
	t.canceled.Store(true)
	return t.cancel
}

func (t *remoteTransferTask) cancelIfActive() context.CancelFunc {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancelIfActiveLocked()
}

// cancelAndRunDoneForHost atomically checks route membership, marks the task
// canceled, and snapshots its runDone channel.
func (t *remoteTransferTask) cancelAndRunDoneForHost(hostID string) (context.CancelFunc, <-chan struct{}, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.involvesHostLocked(hostID) {
		return nil, nil, false
	}
	return t.cancelIfActiveLocked(), t.runDone, true
}

func (t *remoteTransferTask) cancelAndRunDone() (context.CancelFunc, <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancelIfActiveLocked(), t.runDone
}

// RemoteTransferManager orchestrates host-to-host SFTP transfers with jump-host awareness.
type RemoteTransferManager struct {
	store        *store.Store
	sshMgr       *ConnectionManager
	sftpMgr      *SFTPManager
	logger       *slog.Logger
	agentHub     *ephemeralAgentHub
	authKeyLocks *hostAuthKeyLocker

	sem chan struct{}

	mu                 sync.Mutex
	closed             bool
	pauseCount         int
	cleanupWaitTimeout time.Duration
	deletingHosts      map[string]int
	tasks              map[string]*remoteTransferTask
	subscribers        map[int]chan TransferEvent
	nextSubID          int
	wg                 sync.WaitGroup
}

// NewRemoteTransferManager creates a remote transfer manager backed by Testbench's
// pooled SSH and SFTP managers.
func NewRemoteTransferManager(st *store.Store, sshMgr *ConnectionManager, sftpMgr *SFTPManager, logger *slog.Logger) *RemoteTransferManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &RemoteTransferManager{
		store:         st,
		sshMgr:        sshMgr,
		sftpMgr:       sftpMgr,
		logger:        logger,
		agentHub:      newEphemeralAgentHub(),
		authKeyLocks:  newHostAuthKeyLocker(),
		sem:           make(chan struct{}, maxConcurrentRemoteTransfers),
		deletingHosts: make(map[string]int),
		tasks:         make(map[string]*remoteTransferTask),
		subscribers:   make(map[int]chan TransferEvent),
	}
}

// requestHostIDs returns the explicitly referenced endpoint hosts of req.
func requestHostIDs(req TransferRequest) map[string]struct{} {
	ids := make(map[string]struct{}, 3)
	for _, hostID := range []string{req.SourceHostID, req.DestHostID, req.RelayHostID} {
		if hostID != "" {
			ids[hostID] = struct{}{}
		}
	}
	return ids
}

// collectInvolvedHostIDs returns every host that any candidate route may touch.
// Deletion waits and admission checks must use this set, not just req endpoints,
// because a jump host can be used as pivot or appear in SourceHops/DestHops.
func collectInvolvedHostIDs(req TransferRequest, plan TransferPlan) map[string]struct{} {
	ids := requestHostIDs(req)
	add := func(hostID string) {
		if hostID != "" {
			ids[hostID] = struct{}{}
		}
	}
	add(plan.SourceHostID)
	add(plan.DestHostID)
	add(plan.RelayHostID)
	add(plan.CommonJumpID)
	addStep := func(step TransferRouteStep) {
		add(step.PivotHostID)
		for _, hop := range step.SourceHops {
			add(hop.ID)
		}
		for _, hop := range step.DestHops {
			add(hop.ID)
		}
	}
	addStep(plan.Recommended)
	for _, step := range plan.Candidates {
		addStep(step)
	}
	return ids
}

// taskHostIDsLocked returns the route-aware host set for admission checks.
// Callers must hold task.mu.
func taskHostIDsLocked(t *remoteTransferTask) map[string]struct{} {
	if len(t.involvedHostIDs) > 0 {
		return t.involvedHostIDs
	}
	ids := requestHostIDs(t.req)
	if t.relayHostID != "" {
		ids[t.relayHostID] = struct{}{}
	}
	return ids
}

// deletionErrForHostIDsLocked rejects routes that touch a host with an active
// deletion block. It deliberately ignores pauseCount: callers use it for work
// that has already been admitted. m.mu must be held.
func (m *RemoteTransferManager) deletionErrForHostIDsLocked(hostIDs map[string]struct{}) error {
	for hostID := range hostIDs {
		if m.deletingHosts[hostID] > 0 {
			return ErrTransferHostDeleting
		}
	}
	return nil
}

// admissionErrLocked rejects new transfer work while maintenance is in progress
// or when the request references a host that is being deleted. m.mu must be held.
func (m *RemoteTransferManager) admissionErrLocked(req TransferRequest) error {
	if m.pauseCount > 0 {
		return ErrTransferPaused
	}
	return m.deletionErrForHostIDsLocked(requestHostIDs(req))
}

// admissionErrForHostIDsLocked is the route-aware admission check. m.mu must be held.
func (m *RemoteTransferManager) admissionErrForHostIDsLocked(hostIDs map[string]struct{}) error {
	if m.pauseCount > 0 {
		return ErrTransferPaused
	}
	return m.deletionErrForHostIDsLocked(hostIDs)
}

func (m *RemoteTransferManager) checkAdmission(req TransferRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.admissionErrLocked(req)
}

func (m *RemoteTransferManager) checkPlanAdmission(req TransferRequest, plan TransferPlan) error {
	hostIDs := collectInvolvedHostIDs(req, plan)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.admissionErrForHostIDsLocked(hostIDs)
}

// Pause stops admission of new remote transfers until a matching Resume call.
// Pauses are counted so nested maintenance scopes cannot clear each other.
// Active transfers are not affected.
func (m *RemoteTransferManager) Pause() {
	m.mu.Lock()
	m.pauseCount++
	m.mu.Unlock()
}

// Resume releases one maintenance pause. It never drives the counter negative.
func (m *RemoteTransferManager) Resume() {
	m.mu.Lock()
	if m.pauseCount > 0 {
		m.pauseCount--
	}
	m.mu.Unlock()
}

// SetCleanupWaitTimeout overrides how long maintenance operations wait for
// transfer goroutines to finish. Non-positive values restore the default.
// Primarily useful for tests.
func (m *RemoteTransferManager) SetCleanupWaitTimeout(d time.Duration) {
	m.mu.Lock()
	m.cleanupWaitTimeout = d
	m.mu.Unlock()
}

// Subscribe registers a listener for remote transfer lifecycle and progress events.
func (m *RemoteTransferManager) Subscribe() (<-chan TransferEvent, func()) {
	ch := make(chan TransferEvent, 64)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	id := m.nextSubID
	m.nextSubID++
	m.subscribers[id] = ch
	m.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			m.mu.Lock()
			if sub, ok := m.subscribers[id]; ok {
				delete(m.subscribers, id)
				close(sub)
			}
			m.mu.Unlock()
		})
	}
}

func (m *RemoteTransferManager) emitLocked(evType string, snap TransferTaskInfo) {
	ev := TransferEvent{Type: evType, Task: snap}
	for _, ch := range m.subscribers {
		select {
		case ch <- ev:
		default:
			if evType == "progress" {
				continue
			}
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

func (m *RemoteTransferManager) emitEvent(evType string, task *remoteTransferTask) {
	snap := task.snapshot()
	m.mu.Lock()
	m.emitLocked(evType, snap)
	m.mu.Unlock()
}

// PlanTransfer analyzes jump chains for source, destination, and optional relay
// host. New planning is rejected while a maintenance pause or host deletion is
// in progress.
func (m *RemoteTransferManager) PlanTransfer(ctx context.Context, req TransferRequest) (TransferPlan, error) {
	return m.planTransfer(ctx, req, true)
}

// planTransfer is the internal planning path. checkAdmission is false when an
// already-admitted task re-plans: its lifecycle is owned by CancelHostAndWait /
// PauseAndCancelAll, which cancel and wait for it, so a maintenance pause must
// not turn its re-plan into an error.
func (m *RemoteTransferManager) planTransfer(ctx context.Context, req TransferRequest, checkAdmission bool) (TransferPlan, error) {
	if checkAdmission {
		if err := m.checkAdmission(req); err != nil {
			return TransferPlan{}, err
		}
	}
	if m.store == nil {
		return TransferPlan{}, errors.New("store unavailable")
	}
	if strings.TrimSpace(req.SourceHostID) == "" || strings.TrimSpace(req.DestHostID) == "" {
		return TransferPlan{}, fmt.Errorf("%w: 必須指定來源與目標主機", store.ErrInvalid)
	}
	chainA, err := m.store.GetHostChain(ctx, req.SourceHostID)
	if err != nil {
		return TransferPlan{}, fmt.Errorf("load source host chain: %w", err)
	}
	chainB, err := m.store.GetHostChain(ctx, req.DestHostID)
	if err != nil {
		return TransferPlan{}, fmt.Errorf("load destination host chain: %w", err)
	}
	src := chainA[len(chainA)-1]
	dst := chainB[len(chainB)-1]
	if !src.SupportsSFTP() {
		return TransferPlan{}, fmt.Errorf("%w: 來源主機 %s 未啟用 SFTP", ErrSFTPUnsupported, hostDisplayName(src))
	}
	if !dst.SupportsSFTP() {
		return TransferPlan{}, fmt.Errorf("%w: 目標主機 %s 未啟用 SFTP", ErrSFTPUnsupported, hostDisplayName(dst))
	}

	var relayHost *store.SSHHost
	if strings.TrimSpace(req.RelayHostID) != "" {
		h, rErr := m.store.GetHost(ctx, req.RelayHostID)
		if rErr != nil {
			return TransferPlan{}, fmt.Errorf("load relay host: %w", rErr)
		}
		if !supportsRelayPivot(h) {
			return TransferPlan{}, fmt.Errorf("%w: 中繼主機 %s 不支援作為 SSH 中繼", store.ErrInvalid, hostDisplayName(h))
		}
		relayHost = &h
	}

	plan, err := BuildTransferPlan(chainA, chainB, relayHost, req.Mode)
	if err != nil {
		return TransferPlan{}, err
	}
	// Route-aware admission: a jump host may be blocked for deletion even
	// though it is not one of the request endpoints.
	if checkAdmission {
		if err := m.checkPlanAdmission(req, plan); err != nil {
			return TransferPlan{}, err
		}
	}
	return plan, nil
}

// List returns snapshots of all tracked remote transfers, newest first.
func (m *RemoteTransferManager) List() []TransferTaskInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]*remoteTransferTask, 0, len(m.tasks))
	for _, t := range m.tasks {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].createdAt.Equal(list[j].createdAt) {
			return list[i].id > list[j].id
		}
		return list[i].createdAt.After(list[j].createdAt)
	})
	out := make([]TransferTaskInfo, len(list))
	for i, t := range list {
		out[i] = t.snapshot()
	}
	return out
}

func makeTransferLabel(items []TransferItem) string {
	if len(items) == 0 {
		return "遠端傳輸"
	}
	first := strings.TrimSpace(items[0].Name)
	if first == "" {
		first = path.Base(items[0].Path)
	}
	if len(items) == 1 {
		return first
	}
	return fmt.Sprintf("%s 等 %d 個項目", first, len(items))
}

func randomTransferID(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// StartTransfer validates the request, computes the initial plan, and enqueues the task.
func (m *RemoteTransferManager) StartTransfer(ctx context.Context, req TransferRequest) (TransferTaskInfo, error) {
	if err := m.checkAdmission(req); err != nil {
		return TransferTaskInfo{}, err
	}
	if m.sshMgr == nil || m.sftpMgr == nil {
		return TransferTaskInfo{}, errors.New("transfer subsystem unavailable")
	}
	if len(req.Items) == 0 {
		return TransferTaskInfo{}, fmt.Errorf("%w: 請至少選擇一個檔案或資料夾", store.ErrInvalid)
	}
	cleanDest, err := CleanRemotePath(req.DestDir)
	if err != nil {
		return TransferTaskInfo{}, fmt.Errorf("%w: 目標路徑無效: %v", store.ErrInvalid, err)
	}
	req.DestDir = cleanDest
	req.Mode = NormalizeTransferMode(req.Mode)
	req.Conflict = NormalizeTransferConflict(req.Conflict)

	if _, _, err := groupTransferItemsByParent(req.Items); err != nil {
		return TransferTaskInfo{}, err
	}

	plan, err := m.PlanTransfer(ctx, req)
	if err != nil {
		return TransferTaskInfo{}, err
	}

	var estTotal int64
	for i := range req.Items {
		if req.Items[i].Name == "" {
			req.Items[i].Name = path.Base(req.Items[i].Path)
		}
		if !req.Items[i].IsDir && req.Items[i].Size > 0 {
			estTotal += req.Items[i].Size
		} else if req.Items[i].IsDir {
			estTotal = -1
		}
	}

	taskCtx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	task := &remoteTransferTask{
		id:              "xfer-" + randomTransferID(6),
		req:             req,
		sourceHostName:  plan.SourceHostName,
		destHostName:    plan.DestHostName,
		relayHostID:     plan.RelayHostID,
		relayHostName:   plan.RelayHostName,
		label:           makeTransferLabel(req.Items),
		routeKind:       plan.Recommended.Kind,
		routeLabel:      plan.Recommended.Label,
		status:          TransferStatusQueued,
		stage:           "排隊等待中…",
		totalBytes:      estTotal,
		percent:         0,
		createdAt:       time.Now().UTC(),
		cancel:          cancel,
		runDone:         runDone,
		involvedHostIDs: collectInvolvedHostIDs(req, plan),
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		return TransferTaskInfo{}, ErrTransferManagerClosed
	}
	// Re-check admission after planning: a concurrent CancelHostAndWait or
	// maintenance pause may have started while PlanTransfer was running. Use
	// the full route set so a blocked jump host cannot slip through.
	if err := m.admissionErrForHostIDsLocked(task.involvedHostIDs); err != nil {
		m.mu.Unlock()
		cancel()
		return TransferTaskInfo{}, err
	}
	if m.activeTaskCountLocked() >= maxConcurrentRemoteTransfers+maxQueuedRemoteTransfers {
		m.mu.Unlock()
		cancel()
		return TransferTaskInfo{}, ErrTransferQueueFull
	}
	m.tasks[task.id] = task
	m.pruneFinishedTasksLocked()
	snap := task.snapshot()
	m.wg.Add(1)
	m.emitLocked("added", snap)
	m.mu.Unlock()

	go m.runTask(taskCtx, cancel, task, runDone)
	return snap, nil
}

// Cancel terminates a queued or active remote transfer task.
func (m *RemoteTransferManager) Cancel(taskID string) (TransferTaskInfo, error) {
	m.mu.Lock()
	task, ok := m.tasks[taskID]
	if !ok {
		m.mu.Unlock()
		return TransferTaskInfo{}, ErrTransferNotFound
	}
	cancel := task.cancelIfActive()
	snap := task.snapshot()
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return snap, nil
}

// Retry re-runs a failed or canceled remote transfer task.
func (m *RemoteTransferManager) Retry(taskID string) (TransferTaskInfo, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return TransferTaskInfo{}, ErrTransferManagerClosed
	}
	task, ok := m.tasks[taskID]
	if !ok {
		m.mu.Unlock()
		return TransferTaskInfo{}, ErrTransferNotFound
	}
	task.mu.Lock()
	if task.status != TransferStatusError && task.status != TransferStatusCanceled {
		task.mu.Unlock()
		snap := task.snapshot()
		m.mu.Unlock()
		return snap, nil
	}
	if err := m.admissionErrForHostIDsLocked(taskHostIDsLocked(task)); err != nil {
		task.mu.Unlock()
		m.mu.Unlock()
		return TransferTaskInfo{}, err
	}
	if m.activeTaskCountLocked() >= maxConcurrentRemoteTransfers+maxQueuedRemoteTransfers {
		task.mu.Unlock()
		m.mu.Unlock()
		return TransferTaskInfo{}, ErrTransferQueueFull
	}
	taskCtx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	task.canceled.Store(false)
	task.cancel = cancel
	task.runDone = runDone
	task.status = TransferStatusQueued
	task.stage = "排隊重試中…"
	task.transferredBytes = 0
	task.percent = 0
	task.speedBPS = 0
	task.filesDone = 0
	task.currentFile = ""
	task.fallbackReason = ""
	task.errMsg = ""
	task.completedAt = time.Time{}
	task.mu.Unlock()

	snap := task.snapshot()
	m.wg.Add(1)
	m.emitLocked("updated", snap)
	m.mu.Unlock()

	go m.runTask(taskCtx, cancel, task, runDone)
	return snap, nil
}

// ClearCompleted removes all finished, canceled, or failed transfer records.
func (m *RemoteTransferManager) ClearCompleted() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tasks {
		if !t.isActive() {
			snap := t.snapshot()
			delete(m.tasks, id)
			m.emitLocked("removed", snap)
		}
	}
}

func (m *RemoteTransferManager) activeTaskCountLocked() int {
	count := 0
	for _, t := range m.tasks {
		if t.isActive() {
			count++
		}
	}
	return count
}

func (m *RemoteTransferManager) pruneFinishedTasksLocked() {
	if len(m.tasks) <= maxRetainedRemoteTransfers {
		return
	}
	finished := make([]*remoteTransferTask, 0)
	for _, t := range m.tasks {
		if !t.isActive() {
			finished = append(finished, t)
		}
	}
	sort.Slice(finished, func(i, j int) bool {
		return finished[i].createdAt.Before(finished[j].createdAt)
	})
	for len(m.tasks) > maxRetainedRemoteTransfers && len(finished) > 0 {
		victim := finished[0]
		finished = finished[1:]
		snap := victim.snapshot()
		delete(m.tasks, victim.id)
		m.emitLocked("removed", snap)
	}
}

// CancelHost cancels all active transfers whose candidate route touches hostID
// (as source, destination, relay, pivot, or jump hop).
func (m *RemoteTransferManager) CancelHost(hostID string) {
	if hostID == "" {
		return
	}
	m.mu.Lock()
	var cancels []context.CancelFunc
	for _, t := range m.tasks {
		if cancel, _, matched := t.cancelAndRunDoneForHost(hostID); matched && cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// CancelHostAndWait cancels all active transfers whose candidate route touches
// hostID and waits for their goroutines (including ephemeral authorized_keys
// cleanup) to finish. Host deletion must call this before removing the host
// configuration. It returns ErrTransferCleanupTimeout when cleanup did not
// finish in time; the deletion block remains installed in that case.
func (m *RemoteTransferManager) CancelHostAndWait(hostID string) error {
	if hostID == "" {
		return nil
	}
	m.mu.Lock()
	// Block new transfers that reference this host before collecting tasks so a
	// concurrent StartTransfer cannot slip a fresh task in after the snapshot
	// below. Blocks are reference counted so concurrent deletions of the same
	// host cannot clear each other; each caller must pair this with UnblockHost.
	if m.deletingHosts == nil {
		m.deletingHosts = make(map[string]int)
	}
	m.deletingHosts[hostID]++
	var cancels []context.CancelFunc
	var runs []<-chan struct{}
	for _, t := range m.tasks {
		cancel, run, matched := t.cancelAndRunDoneForHost(hostID)
		if !matched {
			continue
		}
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
		if run != nil {
			runs = append(runs, run)
		}
	}
	timeout := m.cleanupWaitTimeout
	if timeout <= 0 {
		timeout = transferCleanupWaitTimeout
	}
	m.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	if !waitForTransferRuns(runs, timeout) {
		if m.logger != nil {
			m.logger.Warn("timed out waiting for host transfer cleanup", "host_id", hostID)
		}
		return fmt.Errorf("%w: host=%s", ErrTransferCleanupTimeout, hostID)
	}
	return nil
}

// UnblockHost releases one deletion block when the host was not actually
// deleted (for example, the store rejected deletion because a jump chain
// references it). The host becomes admissible again only after the last
// concurrent deletion releases its block.
func (m *RemoteTransferManager) UnblockHost(hostID string) {
	if hostID == "" {
		return
	}
	m.mu.Lock()
	if m.deletingHosts[hostID] > 0 {
		m.deletingHosts[hostID]--
		if m.deletingHosts[hostID] == 0 {
			delete(m.deletingHosts, hostID)
		}
	}
	m.mu.Unlock()
}

// waitForTransferRuns waits for per-run completion channels, returning false on timeout.
// It uses one shared deadline and does not leak a waiter goroutine on timeout.
func waitForTransferRuns(runs []<-chan struct{}, timeout time.Duration) bool {
	if len(runs) == 0 {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, ch := range runs {
		if ch == nil {
			continue
		}
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
	}
	return true
}

// Reset cancels all active transfers and clears history (used during backup
// replace). It deliberately does not modify pauseCount: maintenance pauses are
// owned by PauseAndCancelAll/Pause and must be released by their matching
// resume function.
func (m *RemoteTransferManager) Reset() {
	m.mu.Lock()
	var cancels []context.CancelFunc
	for id, t := range m.tasks {
		cancel, _ := t.cancelAndRunDone()
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
		snap := t.snapshot()
		delete(m.tasks, id)
		m.emitLocked("removed", snap)
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// PauseAndCancelAll atomically enters a maintenance scope and cancels all
// active transfers, then waits for their cleanup. The returned resume function
// is idempotent and releases exactly one pause count. On timeout it returns
// ErrTransferCleanupTimeout; the caller must abort its maintenance work and
// invoke resume.
func (m *RemoteTransferManager) PauseAndCancelAll() (func(), error) {
	m.mu.Lock()
	m.pauseCount++
	var cancels []context.CancelFunc
	var runs []<-chan struct{}
	for _, t := range m.tasks {
		cancel, run := t.cancelAndRunDone()
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
		if run != nil {
			runs = append(runs, run)
		}
	}
	timeout := m.cleanupWaitTimeout
	if timeout <= 0 {
		timeout = transferCleanupWaitTimeout
	}
	m.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	ok := waitForTransferRuns(runs, timeout)
	var once sync.Once
	resume := func() {
		once.Do(func() {
			m.mu.Lock()
			if m.pauseCount > 0 {
				m.pauseCount--
			}
			m.mu.Unlock()
		})
	}
	if !ok {
		if m.logger != nil {
			m.logger.Warn("timed out waiting for transfer cleanup")
		}
		return resume, ErrTransferCleanupTimeout
	}
	return resume, nil
}

// CancelAllAndWait enters a maintenance pause, cancels all active transfers,
// and waits for their cleanup without removing task history. The caller must
// call Resume when its maintenance work finishes. On timeout it returns
// ErrTransferCleanupTimeout and the pause remains in effect.
func (m *RemoteTransferManager) CancelAllAndWait() error {
	_, err := m.PauseAndCancelAll()
	return err
}

// ResetAndWait cancels all active transfers, clears history, and waits for
// per-task cleanup (such as ephemeral authorized_keys removal) to finish. It
// deliberately does not modify pauseCount.
func (m *RemoteTransferManager) ResetAndWait() error {
	m.mu.Lock()
	var cancels []context.CancelFunc
	var runs []<-chan struct{}
	for id, t := range m.tasks {
		cancel, run := t.cancelAndRunDone()
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
		if run != nil {
			runs = append(runs, run)
		}
		snap := t.snapshot()
		delete(m.tasks, id)
		m.emitLocked("removed", snap)
	}
	timeout := m.cleanupWaitTimeout
	if timeout <= 0 {
		timeout = transferCleanupWaitTimeout
	}
	m.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	if !waitForTransferRuns(runs, timeout) {
		if m.logger != nil {
			m.logger.Warn("timed out waiting for transfer cleanup")
		}
		return ErrTransferCleanupTimeout
	}
	return nil
}

// CancelAndMarkClosed stops accepting new transfers and cancels all active transfers.
func (m *RemoteTransferManager) CancelAndMarkClosed() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	var cancels []context.CancelFunc
	for _, t := range m.tasks {
		if cancel := t.cancelIfActive(); cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	for id, ch := range m.subscribers {
		delete(m.subscribers, id)
		close(ch)
	}
	m.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// Wait blocks until all active transfer goroutines have exited and cleaned up keys.
func (m *RemoteTransferManager) Wait() {
	m.wg.Wait()
}

// CloseAll shuts down the manager and waits for active transfers to terminate.
func (m *RemoteTransferManager) CloseAll() {
	m.CancelAndMarkClosed()
	m.Wait()
}

func (m *RemoteTransferManager) finishTask(task *remoteTransferTask, status TransferTaskStatus, errMsg string) {
	task.mu.Lock()
	task.status = status
	task.speedBPS = 0
	task.completedAt = time.Now().UTC()
	task.cancel = nil
	switch status {
	case TransferStatusDone:
		task.stage = "傳輸完成"
		task.percent = 100
		if task.totalBytes > 0 && task.transferredBytes < task.totalBytes {
			task.transferredBytes = task.totalBytes
		}
		if task.filesTotal > 0 {
			task.filesDone = task.filesTotal
		}
	case TransferStatusCanceled:
		task.stage = "已取消"
		task.errMsg = ""
	case TransferStatusError:
		task.stage = "傳輸失敗"
		task.errMsg = errMsg
	}
	task.mu.Unlock()
	m.emitEvent("updated", task)
}

func (m *RemoteTransferManager) setTaskStage(task *remoteTransferTask, status TransferTaskStatus, stage string) {
	task.mu.Lock()
	task.status = status
	task.stage = stage
	task.mu.Unlock()
	m.emitEvent("updated", task)
}

func (m *RemoteTransferManager) runTask(ctx context.Context, cancel context.CancelFunc, task *remoteTransferTask, runDone chan struct{}) {
	defer m.wg.Done()
	defer cancel()
	defer func() {
		if runDone != nil {
			close(runDone)
		}
	}()

	// Acquire a worker slot.
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-ctx.Done():
		m.finishTask(task, TransferStatusCanceled, "")
		return
	}

	m.setTaskStage(task, TransferStatusProbing, "分析跳板鏈與最佳路徑…")

	// This task already passed admission when it was enqueued; its lifecycle is
	// owned by CancelHostAndWait / PauseAndCancelAll, so a maintenance pause must
	// not make the re-plan fail.
	plan, err := m.planTransfer(ctx, task.req, false)
	if err != nil {
		if task.canceled.Load() || errors.Is(ctx.Err(), context.Canceled) {
			m.finishTask(task, TransferStatusCanceled, "")
			return
		}
		m.finishTask(task, TransferStatusError, err.Error())
		return
	}

	// Publish the refreshed route set atomically with respect to deletion
	// admission. CancelHostAndWait holds m.mu while installing the deletion
	// block and snapshotting tasks, so either it sees the new set or the
	// deletion check below observes the block. Pause is intentionally ignored:
	// this task was already admitted, and PauseAndCancelAll cancels and waits
	// for it, while a plain Pause must not interrupt it.
	involved := collectInvolvedHostIDs(task.req, plan)
	m.mu.Lock()
	if err := m.deletionErrForHostIDsLocked(involved); err != nil {
		m.mu.Unlock()
		if task.canceled.Load() || errors.Is(ctx.Err(), context.Canceled) {
			m.finishTask(task, TransferStatusCanceled, "")
			return
		}
		m.finishTask(task, TransferStatusError, err.Error())
		return
	}
	task.mu.Lock()
	task.involvedHostIDs = involved
	task.mu.Unlock()
	m.mu.Unlock()

	var fallbackReasons []string
	for idx, step := range plan.Candidates {
		if ctx.Err() != nil {
			m.finishTask(task, TransferStatusCanceled, "")
			return
		}

		task.mu.Lock()
		task.routeKind = step.Kind
		task.routeLabel = step.Label
		if len(fallbackReasons) > 0 {
			task.fallbackReason = strings.Join(fallbackReasons, "；")
		}
		task.mu.Unlock()
		m.emitEvent("updated", task)

		var runErr error
		switch step.Kind {
		case TransferRouteStream:
			runErr = m.runSFTPStreamTransfer(ctx, task)
		case TransferRouteSameHost:
			runErr = m.runSameHostTransfer(ctx, task, step)
		default:
			runErr = m.runRemoteSSHTransfer(ctx, task, step)
		}

		if runErr == nil {
			m.finishTask(task, TransferStatusDone, "")
			return
		}
		if task.canceled.Load() || errors.Is(ctx.Err(), context.Canceled) {
			m.finishTask(task, TransferStatusCanceled, "")
			return
		}

		// Only fall back to the next candidate if this was a routing/capability probe error
		// OR we are still trying non-stream candidates in auto mode before bytes started failing mid-way.
		hasMore := idx < len(plan.Candidates)-1
		if hasMore && isFallbackEligibleError(runErr) {
			reason := fmt.Sprintf("%s 不可用（%s）", step.Label, summarizeFallbackReason(runErr))
			fallbackReasons = append(fallbackReasons, reason)
			if m.logger != nil {
				m.logger.Info("remote transfer falling back to next candidate",
					"task_id", task.id,
					"failed_route", step.Label,
					"reason", runErr.Error(),
				)
			}
			continue
		}

		m.finishTask(task, TransferStatusError, runErr.Error())
		return
	}

	m.finishTask(task, TransferStatusError, "所有傳輸路徑均不可用")
}

// probeFallbackError marks pre-flight/environment errors that should automatically
// fall back to the next candidate route (e.g. LCA relay or SFTP stream).
type probeFallbackError struct {
	err error
}

func (e *probeFallbackError) Error() string { return e.err.Error() }
func (e *probeFallbackError) Unwrap() error { return e.err }

func isFallbackEligibleError(err error) bool {
	var pe *probeFallbackError
	return errors.As(err, &pe)
}

func summarizeFallbackReason(err error) string {
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 120 {
		msg = msg[:117] + "..."
	}
	return msg
}

// supportsRelayPivot reports whether host h can act as a transfer pivot/relay,
// staying strictly aligned with acquirePivotHandle:
// - Standard SSH hosts only need SSH shell (even when SFTP is disabled).
// - Non-SSH hosts (e.g. VNC / xRDP) require SupportsSFTP() since acquirePivotHandle uses AcquireSFTPTarget.
func supportsRelayPivot(h store.SSHHost) bool {
	if h.Protocol == "" || h.Protocol == store.ProtocolSSH {
		return h.SupportsSSH()
	}
	return h.SupportsSFTP()
}

// acquirePivotHandle acquires an SSH connection for a transfer pivot/coordinator host.
// Standard SSH hosts (including jump hosts with SFTP disabled) use AcquireTarget directly
// because pivot orchestration only requires SSH exec + agent forwarding.
func (m *RemoteTransferManager) acquirePivotHandle(ctx context.Context, hostID string) (*TargetHandle, error) {
	if m.store != nil {
		if h, err := m.store.GetHost(ctx, hostID); err == nil {
			if h.Protocol == "" || h.Protocol == store.ProtocolSSH {
				return m.sshMgr.AcquireTarget(ctx, hostID, nil)
			}
		}
	}
	return m.sshMgr.AcquireSFTPTarget(ctx, hostID, nil)
}

func (m *RemoteTransferManager) runSameHostTransfer(ctx context.Context, task *remoteTransferTask, step TransferRouteStep) error {
	baseDir, relNames, err := groupTransferItemsByParent(task.req.Items)
	if err != nil {
		return err
	}

	handle, err := m.acquirePivotHandle(ctx, step.PivotHostID)
	if err != nil {
		return &probeFallbackError{err: fmt.Errorf("SSH 連線失敗: %w", err)}
	}
	defer handle.Release()

	// Ensure destination directory exists.
	_, _ = m.sftpMgr.Mkdir(ctx, task.req.DestHostID, task.req.DestDir, true)

	probeCtx, probeCancel := context.WithTimeout(ctx, transferProbeTimeout)
	out, _, probeErr := runRemoteExec(probeCtx, handle.Client, execOptions{
		Command: "command -v rsync >/dev/null 2>&1 && echo HAS_RSYNC || echo NO_RSYNC",
	})
	probeCancel()
	if probeErr != nil {
		return &probeFallbackError{err: fmt.Errorf("遠端不支援 Shell 執行: %w", probeErr)}
	}

	if strings.Contains(out, "HAS_RSYNC") {
		return m.execRsyncOnPivot(ctx, task, handle.Client, "same", nil, baseDir, relNames, false)
	}
	return m.execTarOnPivot(ctx, task, handle.Client, step, baseDir, relNames, false)
}

func (m *RemoteTransferManager) runRemoteSSHTransfer(ctx context.Context, task *remoteTransferTask, step TransferRouteStep) error {
	baseDir, relNames, err := groupTransferItemsByParent(task.req.Items)
	if err != nil {
		return err
	}

	m.setTaskStage(task, TransferStatusProbing, fmt.Sprintf("連線至協調主機 %s…", step.PivotHostName))

	pivotHandle, err := m.acquirePivotHandle(ctx, step.PivotHostID)
	if err != nil {
		return &probeFallbackError{err: fmt.Errorf("無法連線至 %s: %w", step.PivotHostName, err)}
	}
	defer pivotHandle.Release()

	// Verify pivot supports shell execution and check whether rsync is installed on pivot.
	probeCtx, probeCancel := context.WithTimeout(ctx, transferProbeTimeout)
	pivotOut, _, pivotProbeErr := runRemoteExec(probeCtx, pivotHandle.Client, execOptions{
		Command: "command -v ssh >/dev/null 2>&1 && (command -v rsync >/dev/null 2>&1 && echo PIVOT_RSYNC || echo PIVOT_NO_RSYNC) || echo PIVOT_NO_SSH",
	})
	probeCancel()
	if pivotProbeErr != nil || strings.Contains(pivotOut, "PIVOT_NO_SSH") {
		return &probeFallbackError{err: fmt.Errorf("%s 不支援 Shell 或未安裝 ssh 用戶端", step.PivotHostName)}
	}
	pivotHasRsync := strings.Contains(pivotOut, "PIVOT_RSYNC")

	// Collect all unique remote hops that need to trust our ephemeral key.
	// Intermediate hops (before the last hop in a leg) need port-forwarding for ProxyJump (-J).
	type hopKeyRole struct {
		hostID    string
		allowJump bool
	}
	hopRoles := make(map[string]hopKeyRole)
	registerLeg := func(hops []store.SSHHost) {
		for i, h := range hops {
			if h.ID == "" || h.ID == step.PivotHostID {
				continue
			}
			isJump := i < len(hops)-1
			cur := hopRoles[h.ID]
			cur.hostID = h.ID
			if isJump {
				cur.allowJump = true
			}
			hopRoles[h.ID] = cur
		}
	}
	registerLeg(step.SourceHops)
	registerLeg(step.DestHops)

	// Generate ephemeral keys (one for leaf targets, one with port-forwarding if any -J jump exists).
	hasJumpHop := false
	for _, r := range hopRoles {
		if r.allowJump {
			hasJumpHop = true
			break
		}
	}

	m.setTaskStage(task, TransferStatusProbing, "建立一次性記憶體憑證…")

	leafKey, err := generateEphemeralKey(task.id, false)
	if err != nil {
		return &probeFallbackError{err: err}
	}
	var jumpKey *ephemeralKeyPair
	if hasJumpHop {
		jumpKey, err = generateEphemeralKey(task.id+"-j", true)
		if err != nil {
			return &probeFallbackError{err: err}
		}
	}

	// Install temporary public keys on each remote hop, always cleaning up on exit.
	type installedKey struct {
		hostID string
		tag    string
	}
	var installed []installedKey
	defer func() {
		for _, item := range installed {
			m.removeEphemeralAuthorizedKey(item.hostID, item.tag)
		}
	}()

	for _, role := range hopRoles {
		kp := leafKey
		if role.allowJump {
			kp = jumpKey
		}
		if installErr := m.installEphemeralAuthorizedKey(ctx, role.hostID, kp); installErr != nil {
			return &probeFallbackError{err: fmt.Errorf("無法寫入臨時公鑰至主機: %w", installErr)}
		}
		installed = append(installed, installedKey{hostID: role.hostID, tag: kp.Tag})
	}

	// Register ephemeral private key(s) on pivot's in-memory SSH agent mux.
	detachLeaf, err := m.agentHub.Attach(pivotHandle.Client, leafKey)
	if err != nil {
		return &probeFallbackError{err: err}
	}
	defer detachLeaf()

	if jumpKey != nil {
		detachJump, jErr := m.agentHub.Attach(pivotHandle.Client, jumpKey)
		if jErr != nil {
			return &probeFallbackError{err: jErr}
		}
		defer detachJump()
	}

	// Pre-flight probe each remote leg via SSH + agent forwarding from pivot.
	probeLeg := func(hops []store.SSHHost, label string) (hasRsync bool, err error) {
		if len(hops) == 0 {
			return pivotHasRsync, nil
		}
		cmd := buildSSHExecCommand(hops, "command -v rsync >/dev/null 2>&1 && echo REMOTE_RSYNC || echo REMOTE_NO_RSYNC")
		pCtx, pCancel := context.WithTimeout(ctx, transferProbeTimeout)
		defer pCancel()
		out, errOut, pErr := runRemoteExec(pCtx, pivotHandle.Client, execOptions{
			Command:      cmd,
			ForwardAgent: true,
		})
		if pErr != nil {
			detail := strings.TrimSpace(errOut)
			if detail == "" {
				detail = pErr.Error()
			}
			return false, &probeFallbackError{err: fmt.Errorf("%s 探測失敗: %s", label, detail)}
		}
		return strings.Contains(out, "REMOTE_RSYNC"), nil
	}

	m.setTaskStage(task, TransferStatusProbing, fmt.Sprintf("探測連通性 (%s)…", step.Label))

	srcHasRsync := pivotHasRsync
	if len(step.SourceHops) > 0 {
		srcHasRsync, err = probeLeg(step.SourceHops, "來源端連線")
		if err != nil {
			return err
		}
	}
	dstHasRsync := pivotHasRsync
	if len(step.DestHops) > 0 {
		dstHasRsync, err = probeLeg(step.DestHops, "目標端連線")
		if err != nil {
			return err
		}
	}

	// Ensure destination directory exists before transfer starts.
	_, _ = m.sftpMgr.Mkdir(ctx, task.req.DestHostID, task.req.DestDir, true)

	// Prefer rsync for 1-remote-leg direct push or jump-pull when both sides support rsync.
	if len(step.SourceHops) == 0 && len(step.DestHops) > 0 && pivotHasRsync && dstHasRsync {
		return m.execRsyncOnPivot(ctx, task, pivotHandle.Client, "push", step.DestHops, baseDir, relNames, true)
	}
	if len(step.DestHops) == 0 && len(step.SourceHops) > 0 && pivotHasRsync && srcHasRsync {
		return m.execRsyncOnPivot(ctx, task, pivotHandle.Client, "pull", step.SourceHops, baseDir, relNames, true)
	}

	// Otherwise use tar pipeline (supports 2-leg jump relay A -> J -> B and hosts without rsync).
	return m.execTarOnPivot(ctx, task, pivotHandle.Client, step, baseDir, relNames, true)
}

func (m *RemoteTransferManager) execRsyncOnPivot(
	ctx context.Context,
	task *remoteTransferTask,
	pivotClient *ssh.Client,
	direction string,
	remoteHops []store.SSHHost,
	baseDir string,
	relNames []string,
	forwardAgent bool,
) error {
	task.mu.Lock()
	task.engine = TransferEngineRsync
	task.status = TransferStatusRunning
	task.stage = "傳輸中 (rsync)…"
	task.mu.Unlock()
	m.emitEvent("updated", task)

	cmd := buildRsyncCommand(direction, remoteHops, baseDir, task.req.DestDir, task.req.Conflict, task.req.Compress)
	stdinPayload := []byte(strings.Join(relNames, "\x00") + "\x00")

	var lastEmit time.Time
	_, errOut, err := runRemoteExec(ctx, pivotClient, execOptions{
		Command:      cmd,
		Stdin:        stdinPayload,
		ForwardAgent: forwardAgent,
		OnLine: func(line string) {
			prog, ok := parseRsyncProgress2Line(line)
			if !ok {
				return
			}
			now := time.Now()
			task.mu.Lock()
			task.transferredBytes = prog.TransferredBytes
			task.percent = prog.Percent
			task.speedBPS = prog.SpeedBPS
			if prog.HasFileCounts {
				task.filesDone = prog.FilesDone
				task.filesTotal = prog.FilesTotal
			}
			if prog.Percent > 0 && prog.Percent <= 100 && prog.TransferredBytes > 0 && task.totalBytes <= 0 {
				task.totalBytes = int64(float64(prog.TransferredBytes) * 100.0 / float64(prog.Percent))
			}
			shouldEmit := now.Sub(lastEmit) >= transferProgressInterval || prog.Percent == 100
			if shouldEmit {
				lastEmit = now
			}
			task.mu.Unlock()
			if shouldEmit {
				m.emitEvent("progress", task)
			}
		},
	})
	if err != nil {
		detail := strings.TrimSpace(errOut)
		if detail != "" {
			return fmt.Errorf("rsync 傳輸失敗: %s", detail)
		}
		return fmt.Errorf("rsync 傳輸失敗: %w", err)
	}
	return nil
}

func (m *RemoteTransferManager) execTarOnPivot(
	ctx context.Context,
	task *remoteTransferTask,
	pivotClient *ssh.Client,
	step TransferRouteStep,
	baseDir string,
	relNames []string,
	forwardAgent bool,
) error {
	task.mu.Lock()
	task.engine = TransferEngineTar
	task.status = TransferStatusRunning
	task.stage = "串流傳輸中 (tar)…"
	task.percent = -1
	task.mu.Unlock()
	m.emitEvent("updated", task)

	cmd := buildTarPipeCommand(step, baseDir, relNames, task.req.DestDir, task.req.Conflict, task.req.Compress)

	var lastEmit time.Time
	_, errOut, err := runRemoteExec(ctx, pivotClient, execOptions{
		Command:      cmd,
		ForwardAgent: forwardAgent,
		OnLine: func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "tar:") {
				return
			}
			now := time.Now()
			task.mu.Lock()
			task.filesDone++
			task.currentFile = trimmed
			shouldEmit := now.Sub(lastEmit) >= transferProgressInterval
			if shouldEmit {
				lastEmit = now
			}
			task.mu.Unlock()
			if shouldEmit {
				m.emitEvent("progress", task)
			}
		},
	})
	if err != nil {
		detail := strings.TrimSpace(errOut)
		if detail != "" {
			return fmt.Errorf("tar 串流傳輸失敗: %s", detail)
		}
		return fmt.Errorf("tar 串流傳輸失敗: %w", err)
	}
	return nil
}

type streamCopyJob struct {
	srcPath string
	dstPath string
	size    int64
	modTime time.Time
	mode    os.FileMode
}

// runSFTPStreamTransfer streams files and directories directly between two pooled SFTP
// clients in Go memory using a concurrent worker pool (zero local disk I/O).
func (m *RemoteTransferManager) runSFTPStreamTransfer(ctx context.Context, task *remoteTransferTask) error {
	task.mu.Lock()
	task.engine = TransferEngineSFTPStream
	task.status = TransferStatusRunning
	task.stage = "掃描來源檔案結構…"
	task.mu.Unlock()
	m.emitEvent("updated", task)

	srcEntry, err := m.sftpMgr.acquireClient(ctx, task.req.SourceHostID)
	if err != nil {
		return fmt.Errorf("開啟來源 SFTP 失敗: %w", err)
	}
	var srcOpErr error
	defer func() { m.sftpMgr.releaseClient(srcEntry, srcOpErr) }()

	dstEntry, err := m.sftpMgr.acquireClient(ctx, task.req.DestHostID)
	if err != nil {
		return fmt.Errorf("開啟目標 SFTP 失敗: %w", err)
	}
	var dstOpErr error
	defer func() { m.sftpMgr.releaseClient(dstEntry, dstOpErr) }()

	if err := dstEntry.client.MkdirAll(task.req.DestDir); err != nil {
		dstOpErr = err
		return fmt.Errorf("建立目標目錄失敗: %w", err)
	}

	var jobs []streamCopyJob
	var dirsToCreate []string
	var totalBytes int64

	var walkSource func(srcPath, dstPath string, depth int) error
	walkSource = func(srcPath, dstPath string, depth int) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if depth > maxTransferWalkDepth {
			return fmt.Errorf("目錄層級過深（超過 %d 層）", maxTransferWalkDepth)
		}
		info, statErr := srcEntry.client.Lstat(srcPath)
		if statErr != nil {
			srcOpErr = statErr
			return fmt.Errorf("讀取來源項目 %s 失敗: %w", srcPath, statErr)
		}
		// Never follow symlinks: a link may point outside the selected tree or
		// form a directory loop. Match OpenZipDirectory's skip behavior.
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		if !info.IsDir() {
			jobs = append(jobs, streamCopyJob{
				srcPath: srcPath,
				dstPath: dstPath,
				size:    info.Size(),
				modTime: info.ModTime(),
				mode:    info.Mode().Perm(),
			})
			totalBytes += info.Size()
			return nil
		}
		dirsToCreate = append(dirsToCreate, dstPath)
		entries, readErr := srcEntry.client.ReadDir(srcPath)
		if readErr != nil {
			srcOpErr = readErr
			return fmt.Errorf("讀取來源目錄 %s 失敗: %w", srcPath, readErr)
		}
		for _, e := range entries {
			if e.Name() == "." || e.Name() == ".." {
				continue
			}
			if err := walkSource(path.Join(srcPath, e.Name()), path.Join(dstPath, e.Name()), depth+1); err != nil {
				return err
			}
		}
		return nil
	}

	baseDir, relNames, groupErr := groupTransferItemsByParent(task.req.Items)
	if groupErr != nil {
		return groupErr
	}
	dirSeen := make(map[string]struct{})
	addDir := func(d string) {
		if d == "" || d == "/" || d == task.req.DestDir {
			return
		}
		if _, ok := dirSeen[d]; ok {
			return
		}
		dirSeen[d] = struct{}{}
		dirsToCreate = append(dirsToCreate, d)
	}
	for _, rel := range relNames {
		cleanSrc := path.Join(baseDir, rel)
		dstPath := path.Join(task.req.DestDir, rel)
		addDir(path.Dir(dstPath))
		if err := walkSource(cleanSrc, dstPath, 0); err != nil {
			return err
		}
	}

	for _, d := range dirsToCreate {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := dstEntry.client.MkdirAll(d); err != nil {
			dstOpErr = err
			return fmt.Errorf("建立目標子目錄 %s 失敗: %w", d, err)
		}
	}

	task.mu.Lock()
	task.totalBytes = totalBytes
	task.filesTotal = len(jobs)
	task.stage = "記憶體並發串流傳輸中 (SFTP)…"
	task.mu.Unlock()
	m.emitEvent("updated", task)

	if len(jobs) == 0 {
		return nil
	}

	workerCount := sftpStreamWorkers
	if len(jobs) < workerCount {
		workerCount = len(jobs)
	}

	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	var transferred atomic.Int64
	var filesDone atomic.Int64
	var lastErrMu sync.Mutex
	var firstErr error
	setFirstErr := func(e error) {
		lastErrMu.Lock()
		if firstErr == nil {
			firstErr = e
			cancelStream()
		}
		lastErrMu.Unlock()
	}

	// Periodic progress reporter.
	stopTicker := make(chan struct{})
	go func() {
		ticker := time.NewTicker(transferProgressInterval)
		defer ticker.Stop()
		lastBytes := int64(0)
		lastTime := time.Now()
		for {
			select {
			case <-stopTicker:
				return
			case now := <-ticker.C:
				curBytes := transferred.Load()
				curDone := int(filesDone.Load())
				dt := now.Sub(lastTime).Seconds()
				speed := 0.0
				if dt > 0 {
					speed = float64(curBytes-lastBytes) / dt
				}
				lastBytes = curBytes
				lastTime = now
				pct := 0
				if totalBytes > 0 {
					pct = int(min(100, curBytes*100/totalBytes))
				} else if len(jobs) > 0 {
					pct = int(min(100, int64(curDone)*100/int64(len(jobs))))
				}
				task.mu.Lock()
				task.transferredBytes = curBytes
				task.filesDone = curDone
				task.speedBPS = speed
				task.percent = pct
				task.mu.Unlock()
				m.emitEvent("progress", task)
			}
		}
	}()

	jobCh := make(chan streamCopyJob, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, sftpStreamBufferSize)
			for job := range jobCh {
				if streamCtx.Err() != nil {
					return
				}
				task.mu.Lock()
				task.currentFile = path.Base(job.srcPath)
				task.mu.Unlock()

				if err := streamSingleSFTPFile(
					streamCtx,
					srcEntry.client,
					dstEntry.client,
					job,
					task.req.Conflict,
					buf,
					func(n int64) { transferred.Add(n) },
				); err != nil {
					setFirstErr(err)
					return
				}
				filesDone.Add(1)
			}
		}()
	}
	wg.Wait()
	close(stopTicker)

	if firstErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return firstErr
	}
	return nil
}

func streamSingleSFTPFile(
	ctx context.Context,
	srcClient *sftp.Client,
	dstClient *sftp.Client,
	job streamCopyJob,
	conflict TransferConflict,
	buf []byte,
	onBytes func(int64),
) error {
	// Evaluate conflict policy against existing destination file.
	if dstInfo, statErr := dstClient.Lstat(job.dstPath); statErr == nil && !dstInfo.IsDir() {
		switch NormalizeTransferConflict(conflict) {
		case TransferConflictSkip:
			onBytes(job.size)
			return nil
		case TransferConflictSync:
			if dstInfo.Size() == job.size && !dstInfo.ModTime().Before(job.modTime) {
				onBytes(job.size)
				return nil
			}
		}
	}

	srcFile, err := srcClient.Open(job.srcPath)
	if err != nil {
		return fmt.Errorf("開啟來源檔 %s 失敗: %w", path.Base(job.srcPath), err)
	}
	defer func() { _ = srcFile.Close() }()

	tmpPath := path.Join(path.Dir(job.dstPath), ".testbench-xfer-"+randomTransferID(6))
	dstFile, err := dstClient.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	useAtomic := err == nil
	if !useAtomic {
		dstFile, err = dstClient.OpenFile(job.dstPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			return fmt.Errorf("開啟目標檔 %s 失敗: %w", path.Base(job.dstPath), err)
		}
	}

	reader := &countingCtxReader{
		ctx:     ctx,
		r:       srcFile,
		onBytes: onBytes,
	}
	_, copyErr := io.CopyBuffer(dstFile, reader, buf)
	closeErr := dstFile.Close()
	if copyErr != nil || closeErr != nil {
		if useAtomic {
			_ = dstClient.Remove(tmpPath)
		}
		if copyErr != nil {
			return fmt.Errorf("傳輸 %s 失敗: %w", path.Base(job.srcPath), copyErr)
		}
		return fmt.Errorf("關閉目標檔 %s 失敗: %w", path.Base(job.dstPath), closeErr)
	}

	if useAtomic {
		if renErr := dstClient.PosixRename(tmpPath, job.dstPath); renErr != nil {
			_ = dstClient.Remove(job.dstPath)
			if fallbackErr := dstClient.Rename(tmpPath, job.dstPath); fallbackErr != nil {
				_ = dstClient.Remove(tmpPath)
				return fmt.Errorf("覆寫目標檔 %s 失敗: %w", path.Base(job.dstPath), fallbackErr)
			}
		}
	}
	if job.mode != 0 {
		_ = dstClient.Chmod(job.dstPath, job.mode)
	}
	if !job.modTime.IsZero() {
		_ = dstClient.Chtimes(job.dstPath, job.modTime, job.modTime)
	}
	return nil
}

type countingCtxReader struct {
	ctx     context.Context
	r       io.Reader
	onBytes func(int64)
}

func (r *countingCtxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if n > 0 && r.onBytes != nil {
		r.onBytes(int64(n))
	}
	return n, err
}
