package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"

	"testbench/internal/edit"
	"testbench/internal/popout"
	"testbench/internal/rdp"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/updater"
	"testbench/internal/version"
	"testbench/internal/vnc"
)

// Options configures optional loopback security, CORS, and subsystem dependencies for Server.
type Options struct {
	// AuthToken, when non-empty, requires loopback authentication on /api/* and /ws/*.
	AuthToken string
	// AllowedOrigins restricts CORS origins when AuthToken is enabled.
	AllowedOrigins []string
	// ExtraWSOriginPatterns appends patterns to WebSocket AcceptOptions.OriginPatterns.
	ExtraWSOriginPatterns []string
	// EmbedRDPManager optionally wires embedded mstscax.dll panel endpoints.
	EmbedRDPManager *rdp.EmbedManager
	// VNCManager optionally wires embedded Linux VNC endpoints.
	VNCManager *vnc.Manager
	// EditManager optionally wires Windows external editor sync endpoints.
	EditManager *edit.Manager
	// PopoutManager optionally wires native popout window endpoints.
	PopoutManager *popout.Manager
	// UpdaterManager optionally wires GitHub Releases auto-updater endpoints.
	UpdaterManager *updater.Manager
	// TransferManager optionally wires host-to-host SFTP transfer endpoints.
	TransferManager *ssh.RemoteTransferManager
	// StaticFS optionally serves embedded SPA static files for non-API/WS routes.
	StaticFS fs.FS
}

// transferMaintenance is the maintenance surface used by host deletion and
// backup import handlers. It is satisfied by *ssh.RemoteTransferManager and can
// be replaced with a fake in tests.
type transferMaintenance interface {
	CancelHostAndWait(hostID string) error
	UnblockHost(hostID string)
	PauseAndCancelAll() (func(), error)
	Reset()
}

// Server exposes the REST API, WebSocket terminal endpoints, and embedded SPA.
type Server struct {
	store               *store.Store
	cipher              SecretCipher
	sshMgr              *ssh.ConnectionManager
	sesMgr              *ssh.SessionManager
	sftpMgr             *ssh.SFTPManager
	sftpDlMgr           *SFTPDownloadManager
	transferMgr         *ssh.RemoteTransferManager
	transferMaintenance transferMaintenance
	embedRdpMgr         *rdp.EmbedManager
	vncMgr              *vnc.Manager
	editMgr             *edit.Manager
	popoutMgr           *popout.Manager
	updaterMgr          *updater.Manager
	snippetHub          *snippetBroker
	logger              *slog.Logger
	opts                Options
	mux                 *http.ServeMux

	pickerMu        sync.RWMutex
	saveFilePicker  SaveFilePicker
	directoryPicker DirectoryPicker

	// batchDownloadMu serializes name reservation with active-download
	// registration so concurrent batch requests cannot claim the same path.
	batchDownloadMu sync.Mutex
}

// SecretCipher defines encryption and decryption operations needed by HTTP handlers.
type SecretCipher interface {
	Encrypt(plaintext []byte) ([]byte, error)
	Decrypt(blob []byte) ([]byte, error)
}

// New creates a configured HTTP handler for Testbench with default options.
func New(
	st *store.Store,
	cipher SecretCipher,
	sshMgr *ssh.ConnectionManager,
	sesMgr *ssh.SessionManager,
	sftpMgr *ssh.SFTPManager,
	logger *slog.Logger,
) *Server {
	return NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, logger, Options{})
}

// NewWithOptions creates a configured HTTP handler for Testbench with custom security options.
func NewWithOptions(
	st *store.Store,
	cipher SecretCipher,
	sshMgr *ssh.ConnectionManager,
	sesMgr *ssh.SessionManager,
	sftpMgr *ssh.SFTPManager,
	logger *slog.Logger,
	opts Options,
) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	transferMgr := opts.TransferManager
	if transferMgr == nil && st != nil && sshMgr != nil && sftpMgr != nil {
		transferMgr = ssh.NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	}
	var maintenance transferMaintenance
	if transferMgr != nil {
		maintenance = transferMgr
	}
	s := &Server{
		store:               st,
		cipher:              cipher,
		sshMgr:              sshMgr,
		sesMgr:              sesMgr,
		sftpMgr:             sftpMgr,
		sftpDlMgr:           NewSFTPDownloadManager(sftpMgr, logger),
		transferMgr:         transferMgr,
		transferMaintenance: maintenance,
		embedRdpMgr:         opts.EmbedRDPManager,
		vncMgr:              opts.VNCManager,
		editMgr:             opts.EditManager,
		popoutMgr:           opts.PopoutManager,
		updaterMgr:          opts.UpdaterManager,
		snippetHub:          newSnippetBroker(),
		logger:              logger,
		opts:                opts,
		mux:                 http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) SetPopoutManager(mgr *popout.Manager) {
	s.popoutMgr = mgr
}

// SetSaveFilePicker registers the native desktop save-path dialog callback.
func (s *Server) SetSaveFilePicker(fn SaveFilePicker) {
	s.pickerMu.Lock()
	s.saveFilePicker = fn
	s.pickerMu.Unlock()
}

func (s *Server) getSaveFilePicker() SaveFilePicker {
	s.pickerMu.RLock()
	fn := s.saveFilePicker
	s.pickerMu.RUnlock()
	return fn
}

// SetDirectoryPicker registers the native desktop folder-selection dialog callback.
func (s *Server) SetDirectoryPicker(fn DirectoryPicker) {
	s.pickerMu.Lock()
	s.directoryPicker = fn
	s.pickerMu.Unlock()
}

func (s *Server) getDirectoryPicker() DirectoryPicker {
	s.pickerMu.RLock()
	fn := s.directoryPicker
	s.pickerMu.RUnlock()
	return fn
}

// BeginClose cancels background tasks owned by Server without waiting for transport shutdown.
func (s *Server) BeginClose() {
	if s == nil {
		return
	}
	if s.sftpDlMgr != nil {
		s.sftpDlMgr.CancelAndMarkClosed()
	}
	if s.transferMgr != nil {
		s.transferMgr.CancelAndMarkClosed()
	}
}

// WaitClose waits for background Server workers to finish cleanup.
func (s *Server) WaitClose() {
	if s == nil {
		return
	}
	if s.sftpDlMgr != nil {
		s.sftpDlMgr.Wait()
	}
	if s.transferMgr != nil {
		s.transferMgr.Wait()
	}
}

// Close releases background resources owned by Server (such as active SFTP downloads).
func (s *Server) Close() {
	s.BeginClose()
	s.WaitClose()
}

func (s *Server) Handler() http.Handler {
	if s.opts.AuthToken == "" {
		return s.mux
	}
	return s.loopbackAuthMiddleware(s.mux)
}

func (s *Server) wsOriginPatterns() []string {
	patterns := []string{"localhost:*", "127.0.0.1:*", "[::1]:*"}
	for _, p := range s.opts.ExtraWSOriginPatterns {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}
	return patterns
}

func (s *Server) loopbackAuthMiddleware(next http.Handler) http.Handler {
	allowedOrigins := make([]string, 0, len(s.opts.AllowedOrigins))
	for _, o := range s.opts.AllowedOrigins {
		if trimmed := strings.TrimSpace(o); trimmed != "" {
			allowedOrigins = append(allowedOrigins, trimmed)
		}
	}
	expectedToken := []byte(s.opts.AuthToken)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")

		if origin := r.Header.Get("Origin"); origin != "" {
			if !slices.Contains(allowedOrigins, origin) {
				writeError(w, http.StatusForbidden, "origin not allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Testbench-Token")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Max-Age", "600")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		p := path.Clean(r.URL.Path)
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/ws/") {
			provided := r.Header.Get("X-Testbench-Token")
			if provided == "" && allowsQueryToken(r) {
				provided = r.URL.Query().Get("token")
			}
			if subtle.ConstantTimeCompare([]byte(provided), expectedToken) != 1 {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func allowsQueryToken(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	if p == "/ws/events" || p == "/api/auth-challenges/stream" || p == "/api/rdp/embed/events" || p == "/api/edit/events" || p == "/api/popout/events" || p == "/api/updater/events" {
		return true
	}
	if rest, ok := strings.CutPrefix(p, "/ws/sessions/"); ok {
		return rest != "" && !strings.Contains(rest, "/")
	}
	if rest, ok := strings.CutPrefix(p, "/ws/vnc/"); ok {
		return rest != "" && !strings.Contains(rest, "/")
	}
	if rest, ok := strings.CutPrefix(p, "/api/hosts/"); ok {
		parts := strings.Split(rest, "/")
		return len(parts) == 3 && parts[0] != "" && parts[1] == "sftp" &&
			(parts[2] == "download" || parts[2] == "download-zip")
	}
	return false
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /ws/events", s.handleEventsWS)
	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PUT /api/settings", s.handlePutSettings)

	s.mux.HandleFunc("GET /api/snippets", s.handleListSnippets)
	s.mux.HandleFunc("POST /api/snippets", s.handleCreateSnippet)
	s.mux.HandleFunc("PUT /api/snippets/{id}", s.handleUpdateSnippet)
	s.mux.HandleFunc("DELETE /api/snippets/{id}", s.handleDeleteSnippet)
	s.mux.HandleFunc("POST /api/snippets/{id}/use", s.handleUseSnippet)

	s.mux.HandleFunc("GET /api/folders", s.handleListFolders)
	s.mux.HandleFunc("POST /api/folders", s.handleCreateFolder)
	s.mux.HandleFunc("PUT /api/folders/{id}", s.handleUpdateFolder)
	s.mux.HandleFunc("DELETE /api/folders/{id}", s.handleDeleteFolder)

	s.mux.HandleFunc("GET /api/credentials", s.handleListCredentials)
	s.mux.HandleFunc("POST /api/credentials", s.handleCreateCredential)
	s.mux.HandleFunc("PUT /api/credentials/{id}", s.handleUpdateCredential)
	s.mux.HandleFunc("DELETE /api/credentials/{id}", s.handleDeleteCredential)

	s.mux.HandleFunc("GET /api/hosts", s.handleListHosts)
	s.mux.HandleFunc("POST /api/hosts", s.handleCreateHost)
	s.mux.HandleFunc("PUT /api/hosts/{id}", s.handleUpdateHost)
	s.mux.HandleFunc("DELETE /api/hosts/{id}", s.handleDeleteHost)
	s.mux.HandleFunc("POST /api/hosts/{id}/test", s.handleTestHost)
	s.mux.HandleFunc("POST /api/rdp/embed/open", s.handleRDPEmbedOpen)
	s.mux.HandleFunc("PUT /api/rdp/embed/{panelId}/bounds", s.handleRDPEmbedBounds)
	s.mux.HandleFunc("PUT /api/rdp/embed/{panelId}/window-mode", s.handleRDPEmbedWindowMode)
	s.mux.HandleFunc("POST /api/rdp/embed/{panelId}/focus", s.handleRDPEmbedFocus)
	s.mux.HandleFunc("POST /api/rdp/embed/{panelId}/occlude", s.handleRDPEmbedPanelOcclude)
	s.mux.HandleFunc("POST /api/rdp/embed/occlude", s.handleRDPEmbedOcclude)
	s.mux.HandleFunc("DELETE /api/rdp/embed/{panelId}", s.handleRDPEmbedClose)
	s.mux.HandleFunc("GET /api/rdp/embed/sessions", s.handleRDPEmbedList)
	s.mux.HandleFunc("GET /api/rdp/embed/events", s.handleRDPEmbedEvents)

	s.mux.HandleFunc("GET /api/hosts/{id}/sftp/list", s.handleSFTPList)
	s.mux.HandleFunc("GET /api/hosts/{id}/sftp/download", s.handleSFTPDownload)
	s.mux.HandleFunc("GET /api/hosts/{id}/sftp/download-zip", s.handleSFTPDownloadZip)
	s.mux.HandleFunc("POST /api/sftp/pick-save-path", s.handleSFTPPickSavePath)
	s.mux.HandleFunc("POST /api/sftp/pick-save-dir", s.handleSFTPPickSaveDir)
	s.mux.HandleFunc("GET /api/sftp/downloads", s.handleSFTPDownloadList)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/downloads", s.handleSFTPStartDownload)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/downloads/batch", s.handleSFTPStartBatchDownload)
	s.mux.HandleFunc("POST /api/sftp/downloads/{taskId}/cancel", s.handleSFTPCancelDownload)
	s.mux.HandleFunc("POST /api/sftp/downloads/{taskId}/retry", s.handleSFTPRetryDownload)
	s.mux.HandleFunc("POST /api/sftp/downloads/clear", s.handleSFTPClearDownloads)
	s.mux.HandleFunc("POST /api/sftp/transfers/plan", s.handleSFTPPlanTransfer)
	s.mux.HandleFunc("GET /api/sftp/transfers", s.handleSFTPTransferList)
	s.mux.HandleFunc("POST /api/sftp/transfers", s.handleSFTPStartTransfer)
	s.mux.HandleFunc("POST /api/sftp/transfers/{taskId}/cancel", s.handleSFTPCancelTransfer)
	s.mux.HandleFunc("POST /api/sftp/transfers/{taskId}/retry", s.handleSFTPRetryTransfer)
	s.mux.HandleFunc("POST /api/sftp/transfers/clear", s.handleSFTPClearTransfers)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/upload", s.handleSFTPUpload)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/mkdir", s.handleSFTPMkdir)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/touch", s.handleSFTPTouch)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/edit", s.handleEditOpen)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/rename", s.handleSFTPRename)
	s.mux.HandleFunc("DELETE /api/hosts/{id}/sftp/entry", s.handleSFTPRemove)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/chmod", s.handleSFTPChmod)
	s.mux.HandleFunc("POST /api/hosts/{id}/sftp/disconnect", s.handleSFTPDisconnect)

	s.mux.HandleFunc("GET /api/edit/sessions", s.handleEditList)
	s.mux.HandleFunc("GET /api/edit/events", s.handleEditEvents)
	s.mux.HandleFunc("POST /api/edit/sessions/{id}/sync", s.handleEditSync)
	s.mux.HandleFunc("PUT /api/edit/sessions/{id}/auto-sync", s.handleEditAutoSync)
	s.mux.HandleFunc("POST /api/edit/sessions/{id}/reload", s.handleEditReload)
	s.mux.HandleFunc("DELETE /api/edit/sessions/{id}", s.handleEditClose)

	s.mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("GET /ws/sessions/{id}", s.handleSessionWS)

	s.mux.HandleFunc("POST /api/vnc/sessions", s.handleCreateVNCSession)
	s.mux.HandleFunc("DELETE /api/vnc/sessions/{id}", s.handleDeleteVNCSession)
	s.mux.HandleFunc("GET /ws/vnc/{id}", s.handleVNCWS)

	s.mux.HandleFunc("GET /api/auth-challenges", s.handleListAuthChallenges)
	s.mux.HandleFunc("GET /api/auth-challenges/stream", s.handleStreamAuthChallenges)
	s.mux.HandleFunc("POST /api/auth-challenges/{id}", s.handleRespondAuthChallenge)

	s.mux.HandleFunc("POST /api/popout/open", s.handlePopoutOpen)
	s.mux.HandleFunc("POST /api/popout/drop-at-cursor", s.handlePopoutDropAtCursor)
	s.mux.HandleFunc("POST /api/popout/{panelId}/focus", s.handlePopoutFocus)
	s.mux.HandleFunc("PUT /api/popout/{panelId}/session", s.handlePopoutUpdateSession)
	s.mux.HandleFunc("DELETE /api/popout/windows/{windowId}", s.handlePopoutCloseWindow)
	s.mux.HandleFunc("DELETE /api/popout/{panelId}", s.handlePopoutClose)
	s.mux.HandleFunc("GET /api/popout/events", s.handlePopoutEvents)

	s.mux.HandleFunc("POST /api/backup/export", s.handleBackupExport)
	s.mux.HandleFunc("POST /api/backup/import", s.handleBackupImport)

	s.mux.HandleFunc("GET /api/updater/status", s.handleUpdaterStatus)
	s.mux.HandleFunc("POST /api/updater/check", s.handleUpdaterCheck)
	s.mux.HandleFunc("POST /api/updater/download", s.handleUpdaterDownload)
	s.mux.HandleFunc("POST /api/updater/apply", s.handleUpdaterApply)
	s.mux.HandleFunc("GET /api/updater/events", s.handleUpdaterEvents)

	var staticHandler http.Handler
	if s.opts.StaticFS != nil {
		staticHandler = http.FileServer(http.FS(s.opts.StaticFS))
	}
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if staticHandler != nil &&
			(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			!strings.HasPrefix(p, "/api/") &&
			!strings.HasPrefix(p, "/ws/") {
			clean := strings.TrimPrefix(path.Clean("/"+p), "/")
			if clean == "" {
				clean = "index.html"
			}
			if _, err := fs.Stat(s.opts.StaticFS, clean); err == nil {
				staticHandler.ServeHTTP(w, r)
				return
			}
			if path.Ext(clean) == "" {
				r2 := r.Clone(r.Context())
				u := *r.URL
				u.Path = "/"
				r2.URL = &u
				staticHandler.ServeHTTP(w, r2)
				return
			}
		}
		writeError(w, http.StatusNotFound, "endpoint not found")
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"version": version.Version,
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain a single JSON value")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		slog.Default().Error("unexpected store error", "err", err)
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
