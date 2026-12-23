package desktop

import (
	"context"
	"log/slog"

	"testbench/internal/crypto"
	"testbench/internal/edit"
	"testbench/internal/localterm"
	"testbench/internal/popout"
	"testbench/internal/rdp"
	"testbench/internal/sftpdownloads"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/vnc"
)

// SavePathPicker prompts for a local save file (or directory ZIP) path.
type SavePathPicker func(ctx context.Context, defaultName string, isDir bool) (targetPath string, canceled bool, err error)

// DirectoryPicker prompts for a local destination directory.
type DirectoryPicker func(ctx context.Context, title string) (dirPath string, canceled bool, err error)

// Deps holds the shared backend dependencies used by desktop services. Fields
// are optional so individual services can be unit-tested in isolation.
type Deps struct {
	Store           *store.Store
	Cipher          *crypto.Cipher
	SSH             *ssh.ConnectionManager
	Sessions        *ssh.SessionManager
	LocalTerm       *localterm.Manager
	SFTP            *ssh.SFTPManager
	Transfers       *ssh.RemoteTransferManager
	Edit            *edit.Manager
	RDP             *rdp.EmbedManager
	VNC             *vnc.Manager
	Popout          *popout.Manager
	Downloads       *sftpdownloads.SFTPDownloadManager
	Events          EventSink
	Updater         UpdaterHost
	SavePathPicker  SavePathPicker
	DirectoryPicker DirectoryPicker
	Logger          *slog.Logger
}

func (d *Deps) emit(topic, eventType string, data any) {
	if d == nil || d.Events == nil {
		return
	}
	d.Events.Emit(topic, EventEnvelope{
		Topic: topic,
		Type:  eventType,
		Data:  data,
	})
}
