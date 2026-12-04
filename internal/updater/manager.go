package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultOwner        = "zwei-c"
	defaultRepo         = "testbench"
	defaultAPIBaseURL   = "https://api.github.com"
	defaultAssetName    = "testbench.exe"
	defaultChecksumName = "SHA256SUMS.txt"
	maxAPIResponseBytes = 2 * 1024 * 1024
	maxChecksumBytes    = 256 * 1024
	maxAssetBytes       = 256 * 1024 * 1024
	checkTimeout        = 20 * time.Second
	downloadTimeout     = 10 * time.Minute
)

var (
	ErrBusy              = errors.New("更新作業進行中，請稍候")
	ErrNoUpdateAvailable = errors.New("目前沒有可用的更新版本")
	ErrUpdateNotReady    = errors.New("尚未下載完成更新檔案")
	ErrSelfUpdateBlocked = errors.New("目前執行檔所在目錄無法寫入，無法原地自我更新")
)

type State string

const (
	StateIdle        State = "idle"
	StateChecking    State = "checking"
	StateUpToDate    State = "up_to_date"
	StateAvailable   State = "available"
	StateDownloading State = "downloading"
	StateReady       State = "ready"
	StateApplying    State = "applying"
	StateError       State = "error"
)

// ReleaseInfo describes the latest discovered GitHub release and its Windows asset.
type ReleaseInfo struct {
	Version     string `json:"version"`
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	Notes       string `json:"notes"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	AssetName   string `json:"asset_name"`
	AssetSize   int64  `json:"asset_size"`
	DownloadURL string `json:"download_url"`
	ChecksumURL string `json:"checksum_url"`
	ExpectedSHA string `json:"expected_sha256"`
}

// Status is the JSON-serializable snapshot of the auto-updater state.
type Status struct {
	CurrentVersion       string       `json:"current_version"`
	State                State        `json:"state"`
	CanSelfUpdate        bool         `json:"can_self_update"`
	CantSelfUpdateReason string       `json:"cant_self_update_reason,omitempty"`
	Latest               *ReleaseInfo `json:"latest,omitempty"`
	DownloadedBytes      int64        `json:"downloaded_bytes"`
	TotalBytes           int64        `json:"total_bytes"`
	Percent              int          `json:"percent"`
	StagedPath           string       `json:"staged_path,omitempty"`
	Error                string       `json:"error,omitempty"`
	LastCheckedAt        string       `json:"last_checked_at,omitempty"`
}

// Event is streamed over SSE whenever updater state or download progress changes.
type Event struct {
	Type   string `json:"type"`
	Status Status `json:"status"`
}

// Config configures the GitHub Releases auto-updater Manager.
type Config struct {
	CurrentVersion         string
	Owner                  string
	Repo                   string
	APIBaseURL             string
	AssetName              string
	ChecksumAssetName      string
	ExePath                string
	HTTPClient             *http.Client
	DownloadClient         *http.Client
	AllowInsecureLocalhost bool
	CanSelfUpdateOverride  *bool
	ApplyHook              func(ctx context.Context, stagedPath, targetExePath string) error
}

// Manager coordinates release checks, SHA-256 verified downloads, and self-replacement.
type Manager struct {
	cfg     Config
	logger  *slog.Logger
	baseCtx context.Context
	cancel  context.CancelFunc

	mu          sync.Mutex
	status      Status
	subscribers map[chan Event]struct{}
}

// NewManager creates an updater Manager ready for release checks and staged downloads.
func NewManager(cfg Config, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	if strings.TrimSpace(cfg.Owner) == "" {
		cfg.Owner = defaultOwner
	}
	if strings.TrimSpace(cfg.Repo) == "" {
		cfg.Repo = defaultRepo
	}
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = defaultAPIBaseURL
	}
	if strings.TrimSpace(cfg.AssetName) == "" {
		cfg.AssetName = defaultAssetName
	}
	if strings.TrimSpace(cfg.ChecksumAssetName) == "" {
		cfg.ChecksumAssetName = defaultChecksumName
	}
	if strings.TrimSpace(cfg.ExePath) == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.ExePath = exe
		}
	}

	m := &Manager{
		cfg:         cfg,
		logger:      logger,
		subscribers: make(map[chan Event]struct{}),
	}
	m.baseCtx, m.cancel = context.WithCancel(context.Background())

	if cfg.HTTPClient == nil {
		m.cfg.HTTPClient = m.newClient(checkTimeout)
	}
	if cfg.DownloadClient == nil {
		m.cfg.DownloadClient = m.newClient(downloadTimeout)
	}

	canUpdate, reason := m.evaluateSelfUpdateCapability()
	m.status = Status{
		CurrentVersion:       strings.TrimPrefix(strings.TrimSpace(cfg.CurrentVersion), "v"),
		State:                StateIdle,
		CanSelfUpdate:        canUpdate,
		CantSelfUpdateReason: reason,
	}
	return m
}

func (m *Manager) newClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("too many redirects")
			}
			return m.validateDownloadURL(req.URL.String())
		},
	}
}

func (m *Manager) evaluateSelfUpdateCapability() (bool, string) {
	if m.cfg.CanSelfUpdateOverride != nil {
		if !*m.cfg.CanSelfUpdateOverride {
			return false, "目前環境不支援自我更新"
		}
		if m.cfg.ExePath == "" {
			return false, "無法判斷執行檔路徑"
		}
		if err := CheckDirWritable(filepath.Dir(m.cfg.ExePath)); err != nil {
			return false, "執行檔所在目錄沒有寫入權限（例如 Program Files），請手動下載或移至可寫目錄"
		}
		return true, ""
	}
	if !canSelfUpdatePlatform {
		return false, "僅支援 Windows 桌面端自我更新"
	}
	if m.cfg.ExePath == "" {
		return false, "無法取得目前執行檔路徑"
	}
	if err := CheckDirWritable(filepath.Dir(m.cfg.ExePath)); err != nil {
		return false, "執行檔所在目錄沒有寫入權限（例如 Program Files），請改用管理員或移至個人目錄"
	}
	return true, ""
}

// CheckDirWritable verifies that files can be created and removed in dir.
func CheckDirWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".testbench-write-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// CleanupStaleUpdateFiles removes leftover updater temporary files next to exePath.
func CleanupStaleUpdateFiles(exePath string) {
	if strings.TrimSpace(exePath) == "" {
		return
	}
	for _, suffix := range []string{".new", ".new.part", ".old"} {
		_ = os.Remove(exePath + suffix)
	}
}

// Close cancels active background operations and closes SSE subscriber channels.
func (m *Manager) Close() {
	m.cancel()
	m.mu.Lock()
	for ch := range m.subscribers {
		close(ch)
		delete(m.subscribers, ch)
	}
	m.mu.Unlock()
}

// Subscribe registers an SSE subscriber channel.
func (m *Manager) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 32)
	m.mu.Lock()
	m.subscribers[ch] = struct{}{}
	m.mu.Unlock()

	cancel := func() {
		m.mu.Lock()
		if _, ok := m.subscribers[ch]; ok {
			delete(m.subscribers, ch)
			close(ch)
		}
		m.mu.Unlock()
	}
	return ch, cancel
}

func (m *Manager) broadcastLocked(eventType string) {
	snap := m.cloneStatusLocked()
	ev := Event{Type: eventType, Status: snap}
	for ch := range m.subscribers {
		select {
		case ch <- ev:
		default:
			// Drop slow progress frames when buffer is full.
		}
	}
}

func (m *Manager) cloneStatusLocked() Status {
	cp := m.status
	if m.status.Latest != nil {
		relCopy := *m.status.Latest
		cp.Latest = &relCopy
	}
	return cp
}

// Status returns a snapshot of the current updater state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cloneStatusLocked()
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubReleaseResponse struct {
	TagName     string               `json:"tag_name"`
	Name        string               `json:"name"`
	Body        string               `json:"body"`
	HTMLURL     string               `json:"html_url"`
	PublishedAt string               `json:"published_at"`
	Draft       bool                 `json:"draft"`
	Prerelease  bool                 `json:"prerelease"`
	Assets      []githubReleaseAsset `json:"assets"`
}

// Check queries GitHub Releases for a newer version and verifies its SHA256SUMS.txt manifest.
func (m *Manager) Check(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.status.State == StateChecking || m.status.State == StateDownloading || m.status.State == StateApplying {
		snap := m.cloneStatusLocked()
		m.mu.Unlock()
		return snap, ErrBusy
	}
	prevReadyStaged := ""
	prevReadyVer := ""
	if m.status.State == StateReady && m.status.Latest != nil && m.status.StagedPath != "" {
		prevReadyStaged = m.status.StagedPath
		prevReadyVer = m.status.Latest.Version
	}
	canUpdate, reason := m.evaluateSelfUpdateCapability()
	m.status.CanSelfUpdate = canUpdate
	m.status.CantSelfUpdateReason = reason
	m.status.State = StateChecking
	m.status.Error = ""
	m.broadcastLocked("checking")
	m.mu.Unlock()

	rel, err := m.fetchLatestRelease(ctx)
	nowStr := time.Now().UTC().Format(time.RFC3339)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.LastCheckedAt = nowStr

	if err != nil {
		m.status.State = StateError
		m.status.Error = err.Error()
		m.broadcastLocked("error")
		return m.cloneStatusLocked(), err
	}

	newer, verErr := IsNewerVersion(m.status.CurrentVersion, rel.Version)
	if verErr != nil {
		m.status.State = StateError
		m.status.Error = fmt.Sprintf("無法解析版本號：%v", verErr)
		m.broadcastLocked("error")
		return m.cloneStatusLocked(), verErr
	}

	m.status.Latest = rel
	m.status.Error = ""
	if !newer {
		m.status.State = StateUpToDate
		m.status.DownloadedBytes = 0
		m.status.TotalBytes = 0
		m.status.Percent = 0
		m.status.StagedPath = ""
		m.broadcastLocked("up_to_date")
		return m.cloneStatusLocked(), nil
	}

	if prevReadyStaged != "" && prevReadyVer == rel.Version {
		if ok, _ := verifyFileSHA256(prevReadyStaged, rel.ExpectedSHA); ok {
			m.status.State = StateReady
			m.status.StagedPath = prevReadyStaged
			m.status.Percent = 100
			m.broadcastLocked("ready")
			return m.cloneStatusLocked(), nil
		}
	}

	m.status.State = StateAvailable
	m.status.DownloadedBytes = 0
	m.status.TotalBytes = rel.AssetSize
	m.status.Percent = 0
	m.status.StagedPath = ""
	m.broadcastLocked("available")
	return m.cloneStatusLocked(), nil
}

// StartDownload begins streaming the latest release asset to a staging file and verifying SHA-256.
func (m *Manager) StartDownload() (Status, error) {
	m.mu.Lock()
	if m.status.State == StateChecking || m.status.State == StateDownloading || m.status.State == StateApplying {
		snap := m.cloneStatusLocked()
		m.mu.Unlock()
		return snap, ErrBusy
	}
	if m.status.Latest == nil {
		m.mu.Unlock()
		return m.Status(), ErrNoUpdateAvailable
	}
	newer, err := IsNewerVersion(m.status.CurrentVersion, m.status.Latest.Version)
	if err != nil || !newer {
		m.mu.Unlock()
		return m.Status(), ErrNoUpdateAvailable
	}

	canUpdate, reason := m.evaluateSelfUpdateCapability()
	m.status.CanSelfUpdate = canUpdate
	m.status.CantSelfUpdateReason = reason
	if !canUpdate {
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("%w：%s", ErrSelfUpdateBlocked, reason)
	}

	if m.status.State == StateReady && m.status.StagedPath != "" {
		if ok, _ := verifyFileSHA256(m.status.StagedPath, m.status.Latest.ExpectedSHA); ok {
			snap := m.cloneStatusLocked()
			m.mu.Unlock()
			return snap, nil
		}
	}

	rel := *m.status.Latest
	m.status.State = StateDownloading
	m.status.DownloadedBytes = 0
	m.status.TotalBytes = rel.AssetSize
	m.status.Percent = 0
	m.status.Error = ""
	m.status.StagedPath = ""
	m.broadcastLocked("downloading")
	snap := m.cloneStatusLocked()
	m.mu.Unlock()

	go m.runDownload(rel)
	return snap, nil
}

func (m *Manager) runDownload(rel ReleaseInfo) {
	ctx, cancel := context.WithTimeout(m.baseCtx, downloadTimeout)
	defer cancel()

	stagedPath, size, err := m.downloadAndVerify(ctx, rel)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.status.State = StateError
		m.status.Error = err.Error()
		m.status.StagedPath = ""
		m.broadcastLocked("error")
		return
	}
	m.status.State = StateReady
	m.status.DownloadedBytes = size
	if m.status.TotalBytes <= 0 {
		m.status.TotalBytes = size
	}
	m.status.Percent = 100
	m.status.StagedPath = stagedPath
	m.status.Error = ""
	m.broadcastLocked("ready")
}

// Apply verifies the staged binary and triggers the platform self-replacement flow.
func (m *Manager) Apply(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.status.State == StateApplying {
		snap := m.cloneStatusLocked()
		m.mu.Unlock()
		return snap, ErrBusy
	}
	if m.status.State != StateReady || m.status.Latest == nil || m.status.StagedPath == "" {
		m.mu.Unlock()
		return m.Status(), ErrUpdateNotReady
	}
	canUpdate, reason := m.evaluateSelfUpdateCapability()
	if !canUpdate {
		m.mu.Unlock()
		return m.Status(), fmt.Errorf("%w：%s", ErrSelfUpdateBlocked, reason)
	}

	stagedPath := m.status.StagedPath
	expectedSHA := m.status.Latest.ExpectedSHA
	targetPath := m.cfg.ExePath
	if ok, verifyErr := verifyFileSHA256(stagedPath, expectedSHA); !ok {
		m.status.State = StateError
		m.status.StagedPath = ""
		if verifyErr != nil {
			m.status.Error = fmt.Sprintf("待套用的更新檔驗證失敗：%v", verifyErr)
		} else {
			m.status.Error = "待套用的更新檔 SHA-256 校驗不符，請重新下載"
		}
		m.broadcastLocked("error")
		snap := m.cloneStatusLocked()
		m.mu.Unlock()
		return snap, errors.New(m.status.Error)
	}

	m.status.State = StateApplying
	m.status.Error = ""
	m.broadcastLocked("applying")
	m.mu.Unlock()

	var applyErr error
	if m.cfg.ApplyHook != nil {
		applyErr = m.cfg.ApplyHook(ctx, stagedPath, targetPath)
	} else {
		applyErr = LaunchSelfReplace(stagedPath, targetPath, os.Getpid())
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if applyErr != nil {
		m.status.State = StateError
		m.status.Error = applyErr.Error()
		m.broadcastLocked("error")
		return m.cloneStatusLocked(), applyErr
	}
	return m.cloneStatusLocked(), nil
}

func (m *Manager) fetchLatestRelease(ctx context.Context) (*ReleaseInfo, error) {
	checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	endpoint := strings.TrimRight(m.cfg.APIBaseURL, "/") +
		fmt.Sprintf("/repos/%s/%s/releases/latest", url.PathEscape(m.cfg.Owner), url.PathEscape(m.cfg.Repo))
	if err := m.validateAPIURL(endpoint); err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("建立更新檢查請求失敗：%w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Testbench/"+strings.TrimPrefix(m.cfg.CurrentVersion, "v"))

	resp, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("無法連線至 GitHub Releases：%w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("找不到正式發布版本（GitHub Releases 尚未建立）")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API 回應狀態異常 (%d)", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("讀取 GitHub Release 資訊失敗：%w", err)
	}
	if len(body) > maxAPIResponseBytes {
		return nil, errors.New("GitHub Release 回應內容過大")
	}

	var gh githubReleaseResponse
	if err := json.Unmarshal(body, &gh); err != nil {
		return nil, fmt.Errorf("解析 GitHub Release JSON 失敗：%w", err)
	}
	if gh.Draft || gh.Prerelease {
		return nil, errors.New("最新 Release 並非正式版本")
	}
	sv, err := ParseSemver(gh.TagName)
	if err != nil {
		return nil, fmt.Errorf("Release tag 格式不正確 (%q)：%w", gh.TagName, err)
	}
	normalizedVer := fmt.Sprintf("%d.%d.%d", sv.Major, sv.Minor, sv.Patch)
	if sv.Prerelease != "" {
		normalizedVer += "-" + sv.Prerelease
	}

	var exeAsset, sumAsset *githubReleaseAsset
	for i := range gh.Assets {
		a := &gh.Assets[i]
		if strings.EqualFold(a.Name, m.cfg.AssetName) {
			exeAsset = a
		} else if strings.EqualFold(a.Name, m.cfg.ChecksumAssetName) {
			sumAsset = a
		}
	}
	if exeAsset == nil {
		return nil, fmt.Errorf("Release %s 未包含 %s 檔案", gh.TagName, m.cfg.AssetName)
	}
	if sumAsset == nil {
		return nil, fmt.Errorf("Release %s 未包含 %s 校驗檔", gh.TagName, m.cfg.ChecksumAssetName)
	}
	if err := m.validateDownloadURL(exeAsset.BrowserDownloadURL); err != nil {
		return nil, fmt.Errorf("下載來源不合法：%w", err)
	}
	if err := m.validateDownloadURL(sumAsset.BrowserDownloadURL); err != nil {
		return nil, fmt.Errorf("校驗檔來源不合法：%w", err)
	}

	expectedSHA, err := m.fetchExpectedSHA256(checkCtx, sumAsset.BrowserDownloadURL, exeAsset.Name)
	if err != nil {
		return nil, err
	}

	htmlURL := gh.HTMLURL
	if htmlURL != "" {
		if err := m.validateDownloadURL(htmlURL); err != nil {
			htmlURL = ""
		}
	}

	return &ReleaseInfo{
		Version:     normalizedVer,
		TagName:     gh.TagName,
		Name:        gh.Name,
		Notes:       strings.TrimSpace(gh.Body),
		HTMLURL:     htmlURL,
		PublishedAt: gh.PublishedAt,
		AssetName:   exeAsset.Name,
		AssetSize:   exeAsset.Size,
		DownloadURL: exeAsset.BrowserDownloadURL,
		ChecksumURL: sumAsset.BrowserDownloadURL,
		ExpectedSHA: expectedSHA,
	}, nil
}

func (m *Manager) fetchExpectedSHA256(ctx context.Context, checksumURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return "", fmt.Errorf("建立 SHA256 請求失敗：%w", err)
	}
	req.Header.Set("User-Agent", "Testbench/"+strings.TrimPrefix(m.cfg.CurrentVersion, "v"))

	resp, err := m.cfg.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("下載 %s 失敗：%w", m.cfg.ChecksumAssetName, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下載 %s 回應狀態異常 (%d)", m.cfg.ChecksumAssetName, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes+1))
	if err != nil {
		return "", fmt.Errorf("讀取 %s 失敗：%w", m.cfg.ChecksumAssetName, err)
	}
	if len(raw) > maxChecksumBytes {
		return "", fmt.Errorf("%s 檔案過大", m.cfg.ChecksumAssetName)
	}

	digest, ok := ParseSHA256Sums(string(raw), assetName, m.cfg.AssetName)
	if !ok {
		return "", fmt.Errorf("%s 中找不到 %s 的 SHA-256 雜湊值", m.cfg.ChecksumAssetName, assetName)
	}
	return digest, nil
}

func (m *Manager) downloadAndVerify(ctx context.Context, rel ReleaseInfo) (string, int64, error) {
	if err := m.validateDownloadURL(rel.DownloadURL); err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.DownloadURL, nil)
	if err != nil {
		return "", 0, fmt.Errorf("建立下載請求失敗：%w", err)
	}
	req.Header.Set("User-Agent", "Testbench/"+strings.TrimPrefix(m.cfg.CurrentVersion, "v"))

	resp, err := m.cfg.DownloadClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("下載更新檔案失敗：%w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("下載更新檔案失敗，伺服器回應 (%d)", resp.StatusCode)
	}

	totalBytes := resp.ContentLength
	if totalBytes <= 0 {
		totalBytes = rel.AssetSize
	}
	if totalBytes > maxAssetBytes {
		return "", 0, fmt.Errorf("更新檔案超過大小上限 (%d bytes)", totalBytes)
	}

	stagedPath := m.cfg.ExePath + ".new"
	partPath := stagedPath + ".part"
	_ = os.Remove(partPath)

	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", 0, fmt.Errorf("建立暫存更新檔失敗：%w", err)
	}

	cleanupPart := true
	defer func() {
		if cleanupPart {
			_ = out.Close()
			_ = os.Remove(partPath)
		}
	}()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var downloaded int64
	var head [2]byte
	headRead := 0
	lastBroadcast := time.Now()
	lastPercent := -1

	limited := io.LimitReader(resp.Body, maxAssetBytes+1)
	for {
		n, readErr := limited.Read(buf)
		if n > 0 {
			if downloaded+int64(n) > maxAssetBytes {
				return "", 0, errors.New("更新檔案超過 256 MiB 安全上限")
			}
			chunk := buf[:n]
			if headRead < len(head) {
				need := len(head) - headRead
				if need > len(chunk) {
					need = len(chunk)
				}
				copy(head[headRead:], chunk[:need])
				headRead += need
			}
			if _, wErr := out.Write(chunk); wErr != nil {
				return "", 0, fmt.Errorf("寫入更新檔案失敗：%w", wErr)
			}
			_, _ = hasher.Write(chunk)
			downloaded += int64(n)

			percent := 0
			if totalBytes > 0 {
				percent = int((downloaded * 100) / totalBytes)
				if percent > 99 {
					percent = 99
				}
			}
			if percent != lastPercent || time.Since(lastBroadcast) >= 150*time.Millisecond {
				lastPercent = percent
				lastBroadcast = time.Now()
				m.mu.Lock()
				if m.status.State == StateDownloading {
					m.status.DownloadedBytes = downloaded
					if totalBytes > 0 {
						m.status.TotalBytes = totalBytes
					}
					m.status.Percent = percent
					m.broadcastLocked("downloading")
				}
				m.mu.Unlock()
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", 0, fmt.Errorf("下載更新串流中斷：%w", readErr)
		}
	}

	if strings.HasSuffix(strings.ToLower(rel.AssetName), ".exe") {
		if headRead < 2 || !bytes.Equal(head[:], []byte("MZ")) {
			return "", 0, errors.New("下載的檔案不是有效的 Windows 執行檔（PE 標頭檢查失敗）")
		}
	}

	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualSHA, rel.ExpectedSHA) {
		return "", 0, fmt.Errorf("SHA-256 校驗失敗（預期 %s，實際 %s）", rel.ExpectedSHA, actualSHA)
	}

	if err := out.Sync(); err != nil {
		return "", 0, fmt.Errorf("寫入磁碟同步失敗：%w", err)
	}
	if err := out.Close(); err != nil {
		return "", 0, fmt.Errorf("關閉暫存更新檔失敗：%w", err)
	}

	_ = os.Remove(stagedPath)
	if err := os.Rename(partPath, stagedPath); err != nil {
		return "", 0, fmt.Errorf("準備更新檔失敗：%w", err)
	}
	cleanupPart = false
	return stagedPath, downloaded, nil
}

func verifyFileSHA256(path, expectedHex string) (bool, error) {
	if expectedHex == "" {
		return false, errors.New("missing expected sha256")
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedHex), nil
}

func (m *Manager) validateAPIURL(raw string) error {
	return m.validateURL(raw, []string{"api.github.com"})
}

func (m *Manager) validateDownloadURL(raw string) error {
	return m.validateURL(raw, []string{
		"github.com",
		"api.github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
	})
}

func (m *Manager) validateURL(raw string, allowedHosts []string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("無效的更新 URL：%w", err)
	}
	host := strings.ToLower(u.Hostname())
	if m.cfg.AllowInsecureLocalhost && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
		if u.Scheme == "http" || u.Scheme == "https" {
			return nil
		}
	}
	if u.Scheme != "https" {
		return fmt.Errorf("更新來源必須使用 HTTPS (%q)", u.Scheme)
	}
	for _, allowed := range allowedHosts {
		if host == allowed {
			return nil
		}
	}
	return fmt.Errorf("未受信任的更新來源主機：%s", host)
}
