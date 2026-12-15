package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
	ErrInvalid  = errors.New("invalid input")
)

type AuthType string

const (
	AuthPassword   AuthType = "password"
	AuthPrivateKey AuthType = "private_key"
	AuthKeyFile    AuthType = "key_file"
)

// Folder represents a host grouping folder (supports nesting).
type Folder struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	ParentID    *string  `json:"parent_id"`
	SortOrder   int      `json:"sort_order"`
	JumpHostIDs []string `json:"jump_host_ids"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// Credential is the safe API representation of a stored credential (never exposes secrets).
type Credential struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	AuthType      AuthType `json:"auth_type"`
	KeyFilePath   *string  `json:"key_file_path"`
	HasSecret     bool     `json:"has_secret"`
	HasPassphrase bool     `json:"has_passphrase"`
	HasTOTP       bool     `json:"has_totp"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

// CredentialSecret holds encrypted secret blobs for internal SSH dialing only.
type CredentialSecret struct {
	ID                  string
	Name                string
	AuthType            AuthType
	SecretEncrypted     []byte
	KeyFilePath         *string
	PassphraseEncrypted []byte
	TOTPSecretEncrypted []byte
}

type HostProtocol string

const (
	ProtocolSSH HostProtocol = "ssh"
	ProtocolRDP HostProtocol = "rdp"
	ProtocolVNC HostProtocol = "vnc"
)

type VNCScaleMode string

const (
	VNCScaleFit    VNCScaleMode = "fit"
	VNCScaleActual VNCScaleMode = "actual"
	VNCScaleRemote VNCScaleMode = "remote"
)

// VNCOptions stores VNC-specific transport, authentication, and display preferences.
type VNCOptions struct {
	SSHPort         int          `json:"ssh_port,omitempty"`
	TunnelViaSSH    *bool        `json:"tunnel_via_ssh,omitempty"`
	VNCCredentialID string       `json:"vnc_credential_id,omitempty"`
	VNCUsername     string       `json:"vnc_username,omitempty"`
	IgnoreTLSVerify *bool        `json:"ignore_tls_verify,omitempty"`
	ScaleMode       VNCScaleMode `json:"scale_mode,omitempty"`
	ViewOnly        bool         `json:"view_only,omitempty"`
	SharedSession   *bool        `json:"shared_session,omitempty"`
}

type RDPAudioMode string

const (
	RDPAudioLocal  RDPAudioMode = "local"
	RDPAudioRemote RDPAudioMode = "remote"
	RDPAudioNone   RDPAudioMode = "none"
)

type RDPServerType string

const (
	RDPServerWindows RDPServerType = "windows"
	RDPServerXRDP    RDPServerType = "xrdp"
)

type RDPKeyboardHookMode string

const (
	RDPKeyboardLocal      RDPKeyboardHookMode = "local"
	RDPKeyboardRemote     RDPKeyboardHookMode = "remote"
	RDPKeyboardFullscreen RDPKeyboardHookMode = "fullscreen"
)

// RDPOptions stores RDP-specific server profile, display, audio, clipboard, redirection, keyboard hook, and xRDP SSH/SFTP preferences.
type RDPOptions struct {
	ServerType        RDPServerType       `json:"server_type,omitempty"`
	ColorDepth        int                 `json:"color_depth,omitempty"`
	Domain            string              `json:"domain,omitempty"`
	RedirectClipboard *bool               `json:"redirect_clipboard,omitempty"`
	RedirectDrives    bool                `json:"redirect_drives,omitempty"`
	AdminSession      bool                `json:"admin_session,omitempty"`
	IgnoreCertWarning *bool               `json:"ignore_cert_warning,omitempty"`
	AudioMode         RDPAudioMode        `json:"audio_mode,omitempty"`
	KeyboardHookMode  RDPKeyboardHookMode `json:"keyboard_hook_mode,omitempty"`
	SSHPort           int                 `json:"ssh_port,omitempty"`
	SSHUsername       string              `json:"ssh_username,omitempty"`
	SSHCredentialID   string              `json:"ssh_credential_id,omitempty"`
}

// UnmarshalJSON decodes RDPOptions while silently ignoring the 5 legacy external mstsc.exe keys
// (screen_mode, width, height, smart_sizing, multi_mon) for backward-compatible backup imports,
// while still rejecting any other unknown keys.
func (o *RDPOptions) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	type rdpOptionsAlias RDPOptions
	type rdpOptionsWire struct {
		rdpOptionsAlias
		ScreenMode  json.RawMessage `json:"screen_mode,omitempty"`
		Width       json.RawMessage `json:"width,omitempty"`
		Height      json.RawMessage `json:"height,omitempty"`
		SmartSizing json.RawMessage `json:"smart_sizing,omitempty"`
		MultiMon    json.RawMessage `json:"multi_mon,omitempty"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var wire rdpOptionsWire
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	*o = RDPOptions(wire.rdpOptionsAlias)
	return nil
}

// SSHHost represents a target or jump SSH/RDP/VNC host plus its explicit ordered jump chain.
type SSHHost struct {
	ID                string       `json:"id"`
	FolderID          *string      `json:"folder_id"`
	Name              string       `json:"name"`
	Protocol          HostProtocol `json:"protocol"`
	Address           string       `json:"address"`
	Port              int          `json:"port"`
	Username          string       `json:"username"`
	CredentialID      string       `json:"credential_id"`
	KeepaliveSec      int          `json:"keepalive_sec"`
	TimeoutSec        int          `json:"timeout_sec"`
	Tags              []string     `json:"tags"`
	Notes             string       `json:"notes"`
	DisableSFTP       bool         `json:"disable_sftp"`
	IgnoreFolderJumps bool         `json:"ignore_folder_jumps"`
	RDPOptions        *RDPOptions  `json:"rdp_options,omitempty"`
	VNCOptions        *VNCOptions  `json:"vnc_options,omitempty"`
	SortOrder         int          `json:"sort_order"`
	JumpHostIDs       []string     `json:"jump_host_ids"`
	CreatedAt         string       `json:"created_at"`
	UpdatedAt         string       `json:"updated_at"`
}

// EffectiveSSHPort returns the SSH port for dialing this host over SSH.
// For VNC hosts, this is vnc_options.ssh_port (default 22); for xRDP hosts, it is
// rdp_options.ssh_port (default 22); for SSH hosts, it is Port (default 22).
func (h SSHHost) EffectiveSSHPort() int {
	if h.Protocol == ProtocolVNC {
		if h.VNCOptions != nil && h.VNCOptions.SSHPort >= 1 && h.VNCOptions.SSHPort <= 65535 {
			return h.VNCOptions.SSHPort
		}
		return 22
	}
	if h.Protocol == ProtocolRDP {
		if h.RDPOptions != nil && h.RDPOptions.ServerType == RDPServerXRDP && h.RDPOptions.SSHPort >= 1 && h.RDPOptions.SSHPort <= 65535 {
			return h.RDPOptions.SSHPort
		}
		return 22
	}
	if h.Port >= 1 && h.Port <= 65535 {
		return h.Port
	}
	return 22
}

// EffectiveVNCTunnelViaSSH reports whether a VNC host tunnels RFB traffic through its own SSH endpoint.
func (h SSHHost) EffectiveVNCTunnelViaSSH() bool {
	if h.Protocol != ProtocolVNC {
		return false
	}
	if h.VNCOptions == nil || h.VNCOptions.TunnelViaSSH == nil {
		return true
	}
	return *h.VNCOptions.TunnelViaSSH
}

// SupportsSSH reports whether this host has SSH connectivity (SSH host or VNC host with SSH credentials).
func (h SSHHost) SupportsSSH() bool {
	switch h.Protocol {
	case "", ProtocolSSH:
		return true
	case ProtocolVNC:
		return strings.TrimSpace(h.Username) != "" && strings.TrimSpace(h.CredentialID) != ""
	default:
		return false
	}
}

// SupportsSFTP reports whether SFTP is enabled and has effective SSH authentication configured.
func (h SSHHost) SupportsSFTP() bool {
	if h.DisableSFTP {
		return false
	}
	switch h.Protocol {
	case "", ProtocolSSH:
		return true
	case ProtocolVNC:
		return strings.TrimSpace(h.Username) != "" && strings.TrimSpace(h.CredentialID) != ""
	case ProtocolRDP:
		if h.RDPOptions == nil || h.RDPOptions.ServerType != RDPServerXRDP {
			return false
		}
		return h.EffectiveSFTPUsername() != "" && h.EffectiveSFTPCredentialID() != ""
	default:
		return false
	}
}

// EffectiveSFTPUsername returns the SSH username used for SFTP connections on this host.
func (h SSHHost) EffectiveSFTPUsername() string {
	if h.DisableSFTP {
		return ""
	}
	switch h.Protocol {
	case "", ProtocolSSH:
		return strings.TrimSpace(h.Username)
	case ProtocolVNC:
		if strings.TrimSpace(h.Username) != "" && strings.TrimSpace(h.CredentialID) != "" {
			return strings.TrimSpace(h.Username)
		}
		return ""
	case ProtocolRDP:
		if h.RDPOptions == nil || h.RDPOptions.ServerType != RDPServerXRDP {
			return ""
		}
		if u := strings.TrimSpace(h.RDPOptions.SSHUsername); u != "" {
			return u
		}
		return strings.TrimSpace(h.Username)
	default:
		return ""
	}
}

// EffectiveSFTPCredentialID returns the SSH credential ID used for SFTP connections on this host.
func (h SSHHost) EffectiveSFTPCredentialID() string {
	if h.DisableSFTP {
		return ""
	}
	switch h.Protocol {
	case "", ProtocolSSH:
		return strings.TrimSpace(h.CredentialID)
	case ProtocolVNC:
		if strings.TrimSpace(h.Username) != "" && strings.TrimSpace(h.CredentialID) != "" {
			return strings.TrimSpace(h.CredentialID)
		}
		return ""
	case ProtocolRDP:
		if h.RDPOptions == nil || h.RDPOptions.ServerType != RDPServerXRDP {
			return ""
		}
		if c := strings.TrimSpace(h.RDPOptions.SSHCredentialID); c != "" {
			return c
		}
		return strings.TrimSpace(h.CredentialID)
	default:
		return ""
	}
}

// SSHSessionRecord represents an audited session row in ssh_sessions.
type SSHSessionRecord struct {
	ID           string  `json:"id"`
	HostID       string  `json:"host_id"`
	Status       string  `json:"status"`
	RemoteBanner string  `json:"remote_banner"`
	ErrorMessage string  `json:"error_message"`
	StartedAt    string  `json:"started_at"`
	EndedAt      *string `json:"ended_at"`
}

// CommandSnippet represents a reusable user-defined command stored in command_snippets.
type CommandSnippet struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Command     string   `json:"command"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	SendEnter   bool     `json:"send_enter"`
	Pinned      bool     `json:"pinned"`
	SortOrder   int      `json:"sort_order"`
	UseCount    int      `json:"use_count"`
	LastUsedAt  *string  `json:"last_used_at"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

func classifySQLiteErr(err error, onFK error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "UNIQUE constraint failed"):
		return ErrConflict
	case strings.Contains(msg, "FOREIGN KEY constraint failed"):
		return onFK
	case strings.Contains(msg, "CHECK constraint failed"):
		return ErrInvalid
	default:
		return err
	}
}
