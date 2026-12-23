package app

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"testbench/internal/crypto"
	"testbench/internal/edit"
	"testbench/internal/localterm"
	"testbench/internal/rdp"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/vnc"
)

// CoreConfig configures the shared Testbench backend lifecycle.
type CoreConfig struct {
	DBPath       string
	KeyFile      string
	MasterKeyHex string
	TempDir      string
	DetachTTL    time.Duration
	SFTPIdleTTL  time.Duration
}

// Core owns the shared Testbench backend subsystems and coordinates ordered shutdown.
type Core struct {
	Store        *store.Store
	Cipher       *crypto.Cipher
	SSHMgr       *ssh.ConnectionManager
	SesMgr       *ssh.SessionManager
	LocalTermMgr *localterm.Manager
	SFTPMgr      *ssh.SFTPManager
	TransferMgr  *ssh.RemoteTransferManager
	EditMgr      *edit.Manager
	EmbedRDPMgr  *rdp.EmbedManager
	VNCMgr       *vnc.Manager
	Logger       *slog.Logger

	closeOnce sync.Once
}

// NewCore initializes encryption, SQLite store, and the shared SSH/Session/SFTP/RDP/VNC/Edit managers.
func NewCore(ctx context.Context, cfg CoreConfig, logger *slog.Logger) (*Core, error) {
	if logger == nil {
		logger = slog.Default()
	}

	keyBytes, err := crypto.LoadOrCreateKey(cfg.MasterKeyHex, cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load encryption key: %w", err)
	}
	cipher, err := crypto.NewCipher(keyBytes)
	if err != nil {
		return nil, fmt.Errorf("init cipher: %w", err)
	}

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite store: %w", err)
	}

	tempDir := cfg.TempDir
	if tempDir == "" && cfg.DBPath != "" {
		tempDir = filepath.Join(filepath.Dir(cfg.DBPath), "tmp")
	}

	sshMgr := ssh.NewConnectionManager(st, cipher, logger)
	sesMgr := ssh.NewSessionManager(st, sshMgr, cfg.DetachTTL, logger)
	localTermMgr := localterm.NewManager(logger)
	sftpMgr := ssh.NewSFTPManager(sshMgr, cfg.SFTPIdleTTL, logger)
	transferMgr := ssh.NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	editMgr := edit.NewManager(st, sftpMgr, tempDir, logger)
	embedRdpMgr := rdp.NewEmbedManager(st, cipher, sshMgr, logger)
	vncMgr := vnc.NewManager(st, cipher, sshMgr, logger)

	return &Core{
		Store:        st,
		Cipher:       cipher,
		SSHMgr:       sshMgr,
		SesMgr:       sesMgr,
		LocalTermMgr: localTermMgr,
		SFTPMgr:      sftpMgr,
		TransferMgr:  transferMgr,
		EditMgr:      editMgr,
		EmbedRDPMgr:  embedRdpMgr,
		VNCMgr:       vncMgr,
		Logger:       logger,
	}, nil
}

// Close tears down all backend subsystems in strict reverse dependency order.
func (c *Core) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		if c.EmbedRDPMgr != nil {
			c.EmbedRDPMgr.CloseAll()
		}
		if c.VNCMgr != nil {
			c.VNCMgr.CloseAll()
		}
		if c.EditMgr != nil {
			c.EditMgr.CloseAll()
		}
		if c.TransferMgr != nil {
			c.TransferMgr.CloseAll()
		}
		if c.SFTPMgr != nil {
			c.SFTPMgr.CloseAll()
		}
		if c.LocalTermMgr != nil {
			c.LocalTermMgr.CloseAll()
		}
		if c.SesMgr != nil {
			c.SesMgr.CloseAll()
		}
		if c.SSHMgr != nil {
			c.SSHMgr.CloseAll()
		}
		if c.Store != nil {
			if err := c.Store.Close(); err != nil && c.Logger != nil {
				c.Logger.Warn("close sqlite store", "err", err)
			}
		}
	})
}
