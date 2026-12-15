package ssh

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ephemeralKeyPair holds an in-memory Ed25519 keypair valid for a single remote transfer.
type ephemeralKeyPair struct {
	Tag            string
	PrivateKey     ed25519.PrivateKey
	PublicKey      ssh.PublicKey
	AuthorizedLine string
}

func generateEphemeralKey(taskID string, allowPortForwardOnly bool) (*ephemeralKeyPair, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ephemeral ed25519 key: %w", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("convert ephemeral ssh public key: %w", err)
	}
	tag := "testbench-xfer-" + taskID
	keyBody := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	// Restrict PTY, X11, and nested agent forwarding while allowing exec / ProxyJump TCP forwarding.
	opts := "no-pty,no-X11-forwarding,no-agent-forwarding"
	if !allowPortForwardOnly {
		opts = "no-pty,no-X11-forwarding,no-agent-forwarding,no-port-forwarding"
	}
	line := fmt.Sprintf("%s %s %s", opts, keyBody, tag)
	return &ephemeralKeyPair{
		Tag:            tag,
		PrivateKey:     priv,
		PublicKey:      sshPub,
		AuthorizedLine: line,
	}, nil
}

// ephemeralAgentMux implements agent.ExtendedAgent for a single pooled *ssh.Client.
// Multiple concurrent transfers can register and remove their own ephemeral keys
// without colliding on ssh.Client.HandleChannelOpen("auth-agent@openssh.com").
type ephemeralAgentMux struct {
	mu   sync.RWMutex
	keys map[string]struct {
		signer  ssh.AlgorithmSigner
		pubBlob []byte
		comment string
	}
}

func newEphemeralAgentMux() *ephemeralAgentMux {
	return &ephemeralAgentMux{
		keys: make(map[string]struct {
			signer  ssh.AlgorithmSigner
			pubBlob []byte
			comment string
		}),
	}
}

func (a *ephemeralAgentMux) Register(kp *ephemeralKeyPair) error {
	s, err := ssh.NewSignerFromKey(kp.PrivateKey)
	if err != nil {
		return err
	}
	algSigner, ok := s.(ssh.AlgorithmSigner)
	if !ok {
		return errors.New("ephemeral key signer does not implement AlgorithmSigner")
	}
	a.mu.Lock()
	a.keys[kp.Tag] = struct {
		signer  ssh.AlgorithmSigner
		pubBlob []byte
		comment string
	}{
		signer:  algSigner,
		pubBlob: kp.PublicKey.Marshal(),
		comment: kp.Tag,
	}
	a.mu.Unlock()
	return nil
}

func (a *ephemeralAgentMux) Unregister(tag string) {
	a.mu.Lock()
	delete(a.keys, tag)
	a.mu.Unlock()
}

func (a *ephemeralAgentMux) List() ([]*agent.Key, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*agent.Key, 0, len(a.keys))
	for _, entry := range a.keys {
		out = append(out, &agent.Key{
			Format:  entry.signer.PublicKey().Type(),
			Blob:    append([]byte(nil), entry.pubBlob...),
			Comment: entry.comment,
		})
	}
	return out, nil
}

func (a *ephemeralAgentMux) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	return a.SignWithFlags(key, data, 0)
}

func (a *ephemeralAgentMux) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	want := key.Marshal()
	a.mu.RLock()
	var matched ssh.AlgorithmSigner
	for _, entry := range a.keys {
		if bytes.Equal(entry.pubBlob, want) {
			matched = entry.signer
			break
		}
	}
	a.mu.RUnlock()
	if matched == nil {
		return nil, errors.New("ephemeral agent: requested key not found")
	}
	alg := matched.PublicKey().Type()
	switch {
	case flags&agent.SignatureFlagRsaSha256 != 0:
		alg = ssh.KeyAlgoRSASHA256
	case flags&agent.SignatureFlagRsaSha512 != 0:
		alg = ssh.KeyAlgoRSASHA512
	}
	return matched.SignWithAlgorithm(rand.Reader, data, alg)
}

func (a *ephemeralAgentMux) Add(_ agent.AddedKey) error {
	return errors.New("ephemeral agent: external Add not permitted")
}

func (a *ephemeralAgentMux) Remove(_ ssh.PublicKey) error {
	return errors.New("ephemeral agent: external Remove not permitted")
}

func (a *ephemeralAgentMux) RemoveAll() error {
	return errors.New("ephemeral agent: external RemoveAll not permitted")
}

func (a *ephemeralAgentMux) Lock(_ []byte) error {
	return errors.New("ephemeral agent: Lock not supported")
}

func (a *ephemeralAgentMux) Unlock(_ []byte) error {
	return errors.New("ephemeral agent: Unlock not supported")
}

func (a *ephemeralAgentMux) Signers() ([]ssh.Signer, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]ssh.Signer, 0, len(a.keys))
	for _, entry := range a.keys {
		out = append(out, entry.signer)
	}
	return out, nil
}

func (a *ephemeralAgentMux) Extension(_ string, _ []byte) ([]byte, error) {
	return nil, agent.ErrExtensionUnsupported
}

// ephemeralAgentHub attaches at most one agent forwarder per pooled *ssh.Client
// and cleans up its map entry automatically once the *ssh.Client closes.
type ephemeralAgentHub struct {
	mu      sync.Mutex
	clients map[*ssh.Client]*ephemeralAgentMux
}

func newEphemeralAgentHub() *ephemeralAgentHub {
	return &ephemeralAgentHub{
		clients: make(map[*ssh.Client]*ephemeralAgentMux),
	}
}

func (h *ephemeralAgentHub) Attach(client *ssh.Client, kp *ephemeralKeyPair) (func(), error) {
	h.mu.Lock()
	mux, exists := h.clients[client]
	if !exists {
		mux = newEphemeralAgentMux()
		if err := agent.ForwardToAgent(client, mux); err != nil {
			h.mu.Unlock()
			return nil, fmt.Errorf("register ephemeral agent handler: %w", err)
		}
		h.clients[client] = mux
		go func(c *ssh.Client) {
			_ = c.Wait()
			h.mu.Lock()
			delete(h.clients, c)
			h.mu.Unlock()
		}(client)
	}
	h.mu.Unlock()

	if err := mux.Register(kp); err != nil {
		return nil, err
	}
	return func() {
		mux.Unregister(kp.Tag)
	}, nil
}

// hostAuthKeyLocker serializes ~/.ssh/authorized_keys edits per host ID.
type hostAuthKeyLocker struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newHostAuthKeyLocker() *hostAuthKeyLocker {
	return &hostAuthKeyLocker{locks: make(map[string]*sync.Mutex)}
}

func (l *hostAuthKeyLocker) lock(hostID string) func() {
	l.mu.Lock()
	m, ok := l.locks[hostID]
	if !ok {
		m = &sync.Mutex{}
		l.locks[hostID] = m
	}
	l.mu.Unlock()
	m.Lock()
	return m.Unlock
}

const maxAuthorizedKeysBytes = 2 * 1024 * 1024

// readAuthorizedKeysSafe reads the full authorized_keys file up to maxAuthorizedKeysBytes.
// If the file exceeds the safety limit or a read error occurs, it aborts instead of returning
// partial content so callers can never truncate the user's authorized_keys.
func readAuthorizedKeysSafe(client *sftp.Client, authKeysPath string) (content []byte, existed bool, err error) {
	f, openErr := client.Open(authKeysPath)
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("open authorized_keys: %w", openErr)
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxAuthorizedKeysBytes+1))
	closeErr := f.Close()
	if readErr != nil {
		return nil, true, fmt.Errorf("read authorized_keys: %w", readErr)
	}
	if closeErr != nil {
		return nil, true, fmt.Errorf("close authorized_keys: %w", closeErr)
	}
	if len(raw) > maxAuthorizedKeysBytes {
		return nil, true, fmt.Errorf("authorized_keys exceeds %d bytes safety limit; refusing to modify", maxAuthorizedKeysBytes)
	}
	return raw, true, nil
}

// sftpRenameOps is the subset of *sftp.Client used by the authorized_keys
// replacement fallback, kept as an interface for deterministic failure tests.
type sftpRenameOps interface {
	PosixRename(oldpath, newpath string) error
	Rename(oldpath, newpath string) error
	Remove(path string) error
}

// isSFTPOpUnsupported reports whether err explicitly means the SFTP server does
// not implement the requested operation (SSH_FXP_OP_UNSUPPORTED).
func isSFTPOpUnsupported(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *sftp.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.FxCode() == sftp.ErrSSHFxOpUnsupported
	}
	return errors.Is(err, sftp.ErrSSHFxOpUnsupported)
}

// replaceAuthorizedKeysWithFallback installs tmpPath over authKeysPath. The
// non-atomic two-step fallback is used only when the server explicitly reports
// that posix-rename@openssh.com is unsupported. Any other PosixRename error
// leaves the original file untouched.
func replaceAuthorizedKeysWithFallback(client sftpRenameOps, tmpPath, authKeysPath, backupPath string, existed bool) error {
	posixErr := client.PosixRename(tmpPath, authKeysPath)
	if posixErr == nil {
		return nil
	}
	if !isSFTPOpUnsupported(posixErr) {
		_ = client.Remove(tmpPath)
		return fmt.Errorf("atomic replace authorized_keys failed: %w", posixErr)
	}

	// Fallback for SFTP servers without posix-rename@openssh.com:
	// 1. If authorized_keys does not exist yet, standard Rename succeeds atomically.
	if !existed {
		if err := client.Rename(tmpPath, authKeysPath); err == nil {
			return nil
		}
		_ = client.Remove(tmpPath)
		return fmt.Errorf("rename new authorized_keys failed")
	}

	// 2. Move existing file to a backup path, rename temp into place, and restore backup on failure.
	if err := client.Rename(authKeysPath, backupPath); err != nil {
		_ = client.Remove(tmpPath)
		return fmt.Errorf("server does not support safe atomic authorized_keys replace: %w", err)
	}
	if err := client.Rename(tmpPath, authKeysPath); err != nil {
		restoreErr := client.Rename(backupPath, authKeysPath)
		_ = client.Remove(tmpPath)
		if restoreErr != nil {
			return fmt.Errorf("replace authorized_keys failed: %v (restore original failed: %v; backup retained at %s)", err, restoreErr, backupPath)
		}
		return fmt.Errorf("replace authorized_keys failed (original restored): %w", err)
	}
	_ = client.Remove(backupPath)
	return nil
}

// writeAuthorizedKeysSafe atomically replaces authKeysPath using a temp file and rename.
// It never performs an unsafe in-place O_TRUNC write on an existing authorized_keys file.
func writeAuthorizedKeysSafe(client *sftp.Client, sshDir, authKeysPath, tmpFileName string, data []byte, existed bool) error {
	tmpPath := path.Join(sshDir, tmpFileName)
	tf, err := client.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("open temp authorized_keys: %w", err)
	}
	n, writeErr := tf.Write(data)
	closeErr := tf.Close()
	if writeErr != nil {
		_ = client.Remove(tmpPath)
		return fmt.Errorf("write temp authorized_keys: %w", writeErr)
	}
	if n != len(data) {
		_ = client.Remove(tmpPath)
		return fmt.Errorf("short write temp authorized_keys (%d/%d bytes)", n, len(data))
	}
	if closeErr != nil {
		_ = client.Remove(tmpPath)
		return fmt.Errorf("close temp authorized_keys: %w", closeErr)
	}
	if err := client.Chmod(tmpPath, 0o600); err != nil {
		_ = client.Remove(tmpPath)
		return fmt.Errorf("chmod temp authorized_keys: %w", err)
	}

	backupPath := path.Join(sshDir, ".authorized_keys.bak."+tmpFileName)
	return replaceAuthorizedKeysWithFallback(client, tmpPath, authKeysPath, backupPath, existed)
}

// installEphemeralAuthorizedKey atomically appends kp.AuthorizedLine to ~/.ssh/authorized_keys
// on hostID using Testbench's pooled SFTP client.
func (m *RemoteTransferManager) installEphemeralAuthorizedKey(ctx context.Context, hostID string, kp *ephemeralKeyPair) error {
	unlock := m.authKeyLocks.lock(hostID)
	defer unlock()

	entry, err := m.sftpMgr.acquireClient(ctx, hostID)
	if err != nil {
		return fmt.Errorf("acquire sftp for authorized_keys on %s: %w", hostID, err)
	}
	var opErr error
	defer func() {
		m.sftpMgr.releaseClient(entry, opErr)
	}()

	homeDir, err := entry.client.Getwd()
	if err != nil {
		opErr = err
		return fmt.Errorf("resolve home directory: %w", err)
	}
	sshDir := path.Join(homeDir, ".ssh")
	if _, statErr := entry.client.Stat(sshDir); statErr != nil {
		if mkErr := entry.client.MkdirAll(sshDir); mkErr != nil {
			opErr = mkErr
			return fmt.Errorf("create ~/.ssh: %w", mkErr)
		}
		_ = entry.client.Chmod(sshDir, 0o700)
	}

	authKeysPath := path.Join(sshDir, "authorized_keys")
	existing, existed, readErr := readAuthorizedKeysSafe(entry.client, authKeysPath)
	if readErr != nil {
		opErr = readErr
		return readErr
	}

	var buf bytes.Buffer
	if len(existing) > 0 {
		buf.Write(existing)
		if existing[len(existing)-1] != '\n' {
			buf.WriteByte('\n')
		}
	}
	buf.WriteString(kp.AuthorizedLine)
	buf.WriteByte('\n')

	if err := writeAuthorizedKeysSafe(entry.client, sshDir, authKeysPath, ".authorized_keys."+kp.Tag, buf.Bytes(), existed); err != nil {
		opErr = err
		return err
	}
	return nil
}

// removeEphemeralAuthorizedKey removes every line tagged with tag from ~/.ssh/authorized_keys.
func (m *RemoteTransferManager) removeEphemeralAuthorizedKey(hostID, tag string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	unlock := m.authKeyLocks.lock(hostID)
	defer unlock()

	entry, err := m.sftpMgr.acquireClient(ctx, hostID)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("cleanup ephemeral authorized_keys failed to acquire sftp", "host_id", hostID, "tag", tag, "err", err)
		}
		return
	}
	var opErr error
	defer func() {
		m.sftpMgr.releaseClient(entry, opErr)
	}()

	homeDir, err := entry.client.Getwd()
	if err != nil {
		opErr = err
		return
	}
	sshDir := path.Join(homeDir, ".ssh")
	authKeysPath := path.Join(sshDir, "authorized_keys")

	raw, existed, readErr := readAuthorizedKeysSafe(entry.client, authKeysPath)
	if readErr != nil {
		opErr = readErr
		if m.logger != nil {
			m.logger.Warn("cleanup ephemeral authorized_keys skipped due to read error", "host_id", hostID, "tag", tag, "err", readErr)
		}
		return
	}
	if !existed {
		return
	}

	lines := strings.Split(string(raw), "\n")
	kept := make([]string, 0, len(lines))
	removed := false
	for _, line := range lines {
		if strings.Contains(line, tag) {
			removed = true
			continue
		}
		kept = append(kept, line)
	}
	if !removed {
		return
	}

	cleaned := []byte(strings.Join(kept, "\n"))
	if err := writeAuthorizedKeysSafe(entry.client, sshDir, authKeysPath, ".authorized_keys.clean-"+tag, cleaned, true); err != nil {
		opErr = err
		if m.logger != nil {
			m.logger.Warn("cleanup ephemeral authorized_keys failed to replace file", "host_id", hostID, "tag", tag, "err", err)
		}
	}
}

// execOptions configures a remote SSH exec invocation.
type execOptions struct {
	Command      string
	Stdin        []byte
	ForwardAgent bool
	OnLine       func(line string)
}

// runRemoteExec executes a command on an existing *ssh.Client, forwarding the
// per-client ephemeral agent when requested and terminating promptly on ctx cancel.
func runRemoteExec(ctx context.Context, client *ssh.Client, opts execOptions) (stdout string, stderr string, err error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", "", fmt.Errorf("open ssh session: %w", err)
	}
	defer func() {
		_ = sess.Close()
	}()

	if opts.ForwardAgent {
		if err := agent.RequestAgentForwarding(sess); err != nil {
			return "", "", fmt.Errorf("request ssh agent forwarding: %w", err)
		}
	}

	if len(opts.Stdin) > 0 {
		sess.Stdin = bytes.NewReader(opts.Stdin)
	}

	stdoutPipe, err := sess.StdoutPipe()
	if err != nil {
		return "", "", fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := sess.StderrPipe()
	if err != nil {
		return "", "", fmt.Errorf("stderr pipe: %w", err)
	}

	if err := sess.Start(opts.Command); err != nil {
		return "", "", fmt.Errorf("start remote command: %w", err)
	}

	doneCh := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Signal(ssh.SIGKILL)
			_ = sess.Close()
		case <-doneCh:
		}
	}()

	var outBuf, errBuf bytes.Buffer
	var readWG sync.WaitGroup
	readStream := func(r io.Reader, dst *bytes.Buffer, captureLines bool) {
		defer readWG.Done()
		if !captureLines || opts.OnLine == nil {
			_, _ = io.Copy(dst, io.LimitReader(r, 128*1024))
			return
		}
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 4096), 64*1024)
		scanner.Split(splitCRorLF)
		for scanner.Scan() {
			line := scanner.Text()
			if dst.Len() < 64*1024 {
				dst.WriteString(line)
				dst.WriteByte('\n')
			}
			opts.OnLine(line)
		}
	}

	readWG.Add(2)
	go readStream(stdoutPipe, &outBuf, true)
	go readStream(stderrPipe, &errBuf, true)

	waitErr := sess.Wait()
	close(doneCh)
	readWG.Wait()

	if ctx.Err() != nil {
		return outBuf.String(), errBuf.String(), ctx.Err()
	}
	return outBuf.String(), errBuf.String(), waitErr
}

// splitCRorLF is a bufio.SplitFunc that splits on either '\r' or '\n' so
// rsync's carriage-return progress updates emit immediately.
func splitCRorLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[0:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}
