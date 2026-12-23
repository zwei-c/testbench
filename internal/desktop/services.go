package desktop

// Services bundles the stateless Wails v3 service instances so the desktop
// bootstrap can register them in one place.
type Services struct {
	Runtime     *RuntimeService
	Auth        *AuthChallengeService
	Backup      *BackupService
	Edit        *EditService
	Popout      *PopoutService
	EventsSvc   *EventService
	Hosts       *HostsService
	Credentials *CredentialsService
	Folders     *FoldersService
	Desktop     *DesktopService
	Settings    *SettingsService
	SFTP        *SFTPService
	Updater     *UpdaterService
	RDP         *RDPService
	Sessions    *SessionsService
	VNC         *VNCService
	Snippets    *SnippetsService
}

// NewServices constructs the service bundle for the given backend dependencies.
func NewServices(deps *Deps, runtimeConfig RuntimeConfig, host DesktopHost, updaterHost UpdaterHost) *Services {
	if deps != nil {
		deps.Updater = updaterHost
	}
	return &Services{
		Runtime:     &RuntimeService{Config: runtimeConfig},
		Auth:        NewAuthChallengeService(deps),
		Backup:      NewBackupService(deps),
		Edit:        NewEditService(deps),
		Popout:      NewPopoutService(deps),
		EventsSvc:   NewEventService(deps),
		Hosts:       NewHostsService(deps),
		Credentials: NewCredentialsService(deps),
		Folders:     NewFoldersService(deps),
		Desktop:     &DesktopService{Host: host, DataDir: runtimeConfig.DataDir},
		Settings:    NewSettingsService(deps),
		SFTP:        NewSFTPService(deps),
		Updater:     &UpdaterService{Host: updaterHost},
		RDP:         NewRDPService(deps),
		Sessions:    NewSessionsService(deps),
		VNC:         NewVNCService(deps),
		Snippets:    NewSnippetsService(deps),
	}
}
