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
	"testbench/internal/rdp"
	"testbench/internal/server"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/updater"
	"testbench/internal/version"
	"testbench/internal/vnc"
)

// CoreConfig configures the shared Testbench backend lifecycle.
type CoreConfig struct {
	DBPath        string
	KeyFile       string
	MasterKeyHex  string
	TempDir       string
	DetachTTL     time.Duration
	SFTPIdleTTL   time.Duration
	UpdaterConfig updater.Config
	ServerOptions server.Options
}

// Core owns the shared Testbench backend subsystems and coordinates ordered shutdown.
type Core struct {
	Store       *store.Store
	Cipher      *crypto.Cipher
	SSHMgr      *ssh.ConnectionManager
	SesMgr      *ssh.SessionManager
	SFTPMgr     *ssh.SFTPManager
	TransferMgr *ssh.RemoteTransferManager
	EditMgr     *edit.Manager
	EmbedRDPMgr *rdp.EmbedManager
	VNCMgr      *vnc.Manager
	UpdaterMgr  *updater.Manager
	Server      *server.Server
	Logger      *slog.Logger

	closeOnce sync.Once
}

// NewCore initializes encryption, SQLite store, SSH/Session/SFTP managers, and the HTTP server.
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
	sftpMgr := ssh.NewSFTPManager(sshMgr, cfg.SFTPIdleTTL, logger)
	transferMgr := ssh.NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	editMgr := edit.NewManager(st, sftpMgr, tempDir, logger)
	embedRdpMgr := rdp.NewEmbedManager(st, cipher, sshMgr, logger)
	vncMgr := vnc.NewManager(st, cipher, sshMgr, logger)
	updCfg := cfg.UpdaterConfig
	if updCfg.CurrentVersion == "" {
		updCfg.CurrentVersion = version.Version
	}
	updaterMgr := updater.NewManager(updCfg, logger)

	srvOpts := cfg.ServerOptions
	if srvOpts.EditManager == nil {
		srvOpts.EditManager = editMgr
	}
	if srvOpts.EmbedRDPManager == nil {
		srvOpts.EmbedRDPManager = embedRdpMgr
	}
	if srvOpts.VNCManager == nil {
		srvOpts.VNCManager = vncMgr
	}
	if srvOpts.UpdaterManager == nil {
		srvOpts.UpdaterManager = updaterMgr
	}
	if srvOpts.TransferManager == nil {
		srvOpts.TransferManager = transferMgr
	}
	srv := server.NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, logger, srvOpts)

	return &Core{
		Store:       st,
		Cipher:      cipher,
		SSHMgr:      sshMgr,
		SesMgr:      sesMgr,
		SFTPMgr:     sftpMgr,
		TransferMgr: transferMgr,
		EditMgr:     editMgr,
		EmbedRDPMgr: embedRdpMgr,
		VNCMgr:      vncMgr,
		UpdaterMgr:  updaterMgr,
		Server:      srv,
		Logger:      logger,
	}, nil
}

// Close tears down all backend subsystems in strict reverse dependency order.
func (c *Core) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		if c.UpdaterMgr != nil {
			c.UpdaterMgr.Close()
		}
		if c.EmbedRDPMgr != nil {
			c.EmbedRDPMgr.CloseAll()
		}
		if c.VNCMgr != nil {
			c.VNCMgr.CloseAll()
		}
		if c.EditMgr != nil {
			c.EditMgr.CloseAll()
		}
		if c.Server != nil {
			c.Server.BeginClose()
		}
		if c.TransferMgr != nil {
			c.TransferMgr.CloseAll()
		}
		if c.SFTPMgr != nil {
			c.SFTPMgr.CloseAll()
		}
		if c.SesMgr != nil {
			c.SesMgr.CloseAll()
		}
		if c.SSHMgr != nil {
			c.SSHMgr.CloseAll()
		}
		if c.Server != nil {
			c.Server.WaitClose()
		}
		if c.Store != nil {
			if err := c.Store.Close(); err != nil && c.Logger != nil {
				c.Logger.Warn("close sqlite store", "err", err)
			}
		}
	})
}
