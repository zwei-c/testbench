// Package localterm runs in-app local shell sessions for the terminal UI.
//
// Windows shells are hosted through a ConPTY pseudoconsole so that interactive
// programs, resize and ANSI output behave like a real terminal. The session
// lifecycle mirrors the SSH terminal manager: one active subscriber, a 64KB
// replay ring and status frames on exit.
package localterm

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

// HostID is a reserved pseudo host ID used by local terminal tabs. It is never
// stored in the inventory and must be ignored by SFTP and host actions.
const HostID = "__local_terminal__"

// localDetachTTL bounds how long a local shell may stay detached if a popout
// handoff or window reload is abandoned. Normal popout windows keep an active
// subscriber and are unaffected.
const localDetachTTL = 10 * time.Minute

// Info describes a newly created local terminal session.
type Info struct {
	SessionID    string
	HostID       string
	Status       string
	RemoteBanner string
}

type shellSpec struct {
	Path  string
	Args  []string
	Label string
}

// shellProcess is the platform-specific child shell transport.
type shellProcess interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Resize(cols, rows int) error
	// CloseConsole closes the pseudoconsole (or otherwise asks the child to
	// exit). It is safe to call more than once.
	CloseConsole()
	// Terminate force-kills the child if it ignores CloseConsole.
	Terminate() error
	// Wait blocks until the child exits.
	Wait() error
	// Close releases OS handles after Wait and output draining complete.
	Close() error
	// Abort releases all handles when the process was never started/waited
	// (for example the manager shut down while spawning it).
	Abort()
}

// ExitError reports a non-zero local shell exit code.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("local shell exited with code %d", e.Code)
}

// Manager owns all live local terminal sessions.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	logger   *slog.Logger
	closed   bool
}

func NewManager(logger *slog.Logger) *Manager {
	return &Manager{
		sessions: make(map[string]*Session),
		logger:   logger,
	}
}

// Create starts a local shell and returns its session info. Shell candidates
// are tried in order; if one fails to start (for example PowerShell is blocked
// by policy) the next candidate is used.
func (m *Manager) Create(cols, rows int) (Info, error) {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return Info{}, errors.New("local terminal manager closed")
	}

	candidates := shellCandidates()
	if len(candidates) == 0 {
		return Info{}, errors.New("找不到可用的本機 shell")
	}
	var lastErr error
	for _, candidate := range candidates {
		proc, err := startLocalShell(candidate, cols, rows)
		if err != nil {
			lastErr = err
			if m.logger != nil {
				m.logger.Warn("start local shell failed", "shell", candidate.Path, "err", err)
			}
			continue
		}
		id := newSessionID()
		sess := newSession(id, candidate.Label, proc, m, m.logger)
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			proc.Abort()
			return Info{}, errors.New("local terminal manager closed")
		}
		m.sessions[id] = sess
		m.mu.Unlock()
		sess.start()
		if m.logger != nil {
			m.logger.Info("local terminal started", "session_id", id, "shell", candidate.Label, "path", candidate.Path)
		}
		return Info{
			SessionID:    id,
			HostID:       HostID,
			Status:       "active",
			RemoteBanner: sess.RemoteBanner,
		}, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no local shell could be started")
	}
	return Info{}, fmt.Errorf("無法啟動本機終端: %w", lastErr)
}

func (m *Manager) Get(sessionID string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	return sess, ok
}

// Delete stops a local terminal and waits briefly for its process/handles to
// be released.
func (m *Manager) Delete(sessionID string) error {
	sess, ok := m.Get(sessionID)
	if !ok {
		return store.ErrNotFound
	}
	sess.Close()
	select {
	case <-sess.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

// CloseAll terminates every live local terminal.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	m.closed = true
	sessions := make([]*Session, 0, len(m.sessions))
	for _, sess := range m.sessions {
		sessions = append(sessions, sess)
	}
	m.mu.Unlock()
	for _, sess := range sessions {
		sess.Close()
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for _, sess := range sessions {
		select {
		case <-sess.done:
		case <-deadline.C:
			return
		}
	}
}

func (m *Manager) remove(sessionID string) {
	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()
}

// Session is one live local shell process.
type Session struct {
	ID           string
	HostID       string
	RemoteBanner string

	mgr    *Manager
	proc   shellProcess
	logger *slog.Logger
	ring   *ssh.RingBuffer

	mu          sync.Mutex
	activeSub   *ssh.WSSubscriber
	closed      bool
	status      string
	detachTimer *time.Timer

	finishOnce sync.Once
	closeOnce  sync.Once
	pumpDone   chan struct{}
	done       chan struct{}
}

func newSession(id, label string, proc shellProcess, mgr *Manager, logger *slog.Logger) *Session {
	return &Session{
		ID:           id,
		HostID:       HostID,
		RemoteBanner: "本機 — " + label,
		mgr:          mgr,
		proc:         proc,
		logger:       logger,
		ring:         ssh.NewRingBuffer(ssh.DefaultRingBufferSize),
		status:       "active",
		pumpDone:     make(chan struct{}),
		done:         make(chan struct{}),
	}
}

func (s *Session) start() {
	go s.pumpOutput()
	go s.waitProcess()
}

func (s *Session) pumpOutput() {
	defer close(s.pumpDone)
	buf := make([]byte, 8192)
	for {
		n, err := s.proc.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			s.mu.Lock()
			s.ring.Write(chunk)
			sub := s.activeSub
			if sub != nil && !sendFrame(sub, ssh.WSFrame{Binary: true, Data: chunk}) {
				s.activeSub = nil
			}
			s.mu.Unlock()
		}
		if err != nil {
			if !errors.Is(err, os.ErrClosed) && s.logger != nil {
				s.logger.Debug("local terminal output ended", "session_id", s.ID, "err", err)
			}
			return
		}
	}
}

func (s *Session) waitProcess() {
	err := s.proc.Wait()
	// Closing the pseudoconsole flushes the final frame and makes the output
	// reader observe EOF. It is idempotent and asynchronous because
	// ClosePseudoConsole can wait on stubborn child processes.
	s.proc.CloseConsole()
	s.finish(err)
}

func (s *Session) finish(waitErr error) {
	s.finishOnce.Do(func() {
		s.mu.Lock()
		userClosed := s.closed
		s.closed = true
		s.status = "disconnected"
		if s.detachTimer != nil {
			s.detachTimer.Stop()
			s.detachTimer = nil
		}
		s.mu.Unlock()

		// Let the pump drain final output before the terminal is told the shell
		// ended. Keep the active subscriber attached during this short drain.
		select {
		case <-s.pumpDone:
		case <-time.After(750 * time.Millisecond):
		}

		s.mu.Lock()
		sub := s.activeSub
		s.activeSub = nil
		s.mu.Unlock()
		if sub != nil {
			if !userClosed {
				sendFinalFrame(sub, waitErr)
				time.AfterFunc(150*time.Millisecond, sub.Close)
			} else {
				sub.Close()
			}
		}

		_ = s.proc.Close()
		s.mgr.remove(s.ID)
		close(s.done)
	})
}

func sendFinalFrame(sub *ssh.WSSubscriber, waitErr error) {
	var payload []byte
	var err error
	if waitErr != nil {
		payload, err = json.Marshal(map[string]any{
			"type":      "error",
			"message":   "本機終端已結束：" + waitErr.Error(),
			"reason":    "local_exit",
			"retryable": false,
		})
	} else {
		payload, err = json.Marshal(map[string]any{
			"type":      "status",
			"state":     "disconnected",
			"reason":    "local_exit",
			"retryable": false,
		})
	}
	if err == nil {
		sendFrame(sub, ssh.WSFrame{Binary: false, Data: payload})
	}
}

func sendFrame(sub *ssh.WSSubscriber, frame ssh.WSFrame) bool {
	select {
	case <-sub.Done():
		return false
	default:
	}
	select {
	case sub.Send <- frame:
		return true
	case <-sub.Done():
		return false
	default:
		// Drop a stalled subscriber rather than blocking shell I/O.
		sub.Close()
		return false
	}
}

// Attach binds a subscriber and returns the replay ring snapshot.
func (s *Session) Attach(sub *ssh.WSSubscriber) ([]byte, error) {
	if sub == nil {
		return nil, errors.New("nil subscriber")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, store.ErrNotFound
	}
	if s.activeSub != nil && s.activeSub != sub {
		s.activeSub.Close()
	}
	if s.detachTimer != nil {
		s.detachTimer.Stop()
		s.detachTimer = nil
	}
	replay := s.ring.Snapshot()
	s.activeSub = sub
	s.status = "active"
	s.mu.Unlock()
	return replay, nil
}

func (s *Session) Detach(sub *ssh.WSSubscriber) {
	s.mu.Lock()
	if s.activeSub == sub {
		s.activeSub = nil
		if !s.closed {
			s.status = "detached"
			if s.detachTimer != nil {
				s.detachTimer.Stop()
			}
			s.detachTimer = time.AfterFunc(localDetachTTL, func() {
				s.mu.Lock()
				shouldClose := !s.closed && s.activeSub == nil
				s.mu.Unlock()
				if shouldClose {
					s.Close()
				}
			})
		}
	}
	s.mu.Unlock()
}

func (s *Session) WriteInput(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session closed")
	}
	for len(data) > 0 {
		n, err := s.proc.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return errors.New("short write to local shell")
		}
		data = data[n:]
	}
	return nil
}

func (s *Session) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("session closed")
	}
	return s.proc.Resize(cols, rows)
}

// Close stops the shell. It is safe to call concurrently and multiple times.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.status = "disconnected"
		if s.detachTimer != nil {
			s.detachTimer.Stop()
			s.detachTimer = nil
		}
		sub := s.activeSub
		s.activeSub = nil
		s.mu.Unlock()
		if sub != nil {
			sub.Close()
		}
		// Start the watchdog before CloseConsole: ClosePseudoConsole may block
		// while conhost/children exit, and Terminate must be able to break it.
		go func() {
			select {
			case <-s.done:
			case <-time.After(2 * time.Second):
				_ = s.proc.Terminate()
			}
		}()
		s.proc.CloseConsole()
	})
}

func newSessionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("local-%d", time.Now().UnixNano())
	}
	return "local-" + hex.EncodeToString(b[:])
}

// shellCandidates returns the shells to try, most capable first. Windows
// always falls back to cmd.exe via %COMSPEC%, so a missing optional shell never
// leaves the user without a terminal. User profiles, WSL and Git Bash are
// intentionally not hard-coded; inheriting the interactive default avoids
// configuration and path errors.
func shellCandidates() []shellSpec {
	if runtime.GOOS == "windows" {
		var out []shellSpec
		seen := make(map[string]bool)
		add := func(path string, args []string, label string) {
			path = strings.TrimSpace(path)
			if path == "" || seen[strings.ToLower(path)] {
				return
			}
			seen[strings.ToLower(path)] = true
			out = append(out, shellSpec{Path: path, Args: args, Label: label})
		}
		if path, err := exec.LookPath("pwsh.exe"); err == nil {
			add(path, []string{"-NoLogo"}, "PowerShell 7")
		}
		if path, err := exec.LookPath("powershell.exe"); err == nil {
			add(path, []string{"-NoLogo"}, "Windows PowerShell")
		}
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			if st, err := os.Stat(comspec); err == nil && !st.IsDir() {
				add(comspec, nil, "命令提示字元")
			}
		}
		if path, err := exec.LookPath("cmd.exe"); err == nil {
			add(path, nil, "命令提示字元")
		}
		return out
	}

	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/sh"
	}
	if path, err := exec.LookPath(shell); err == nil {
		shell = path
	} else {
		shell = "/bin/sh"
	}
	return []shellSpec{{Path: shell, Label: filepath.Base(shell)}}
}

func shellWorkingDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if st, err := os.Stat(home); err == nil && st.IsDir() {
			return home
		}
	}
	return ""
}

func shellEnviron() []string {
	env := os.Environ()
	if runtime.GOOS == "windows" {
		return env
	}
	return append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
}
