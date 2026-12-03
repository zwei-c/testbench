package config

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DesktopConfig holds runtime configuration for the Windows desktop application.
type DesktopConfig struct {
	DataDir      string
	IsPortable   bool
	DBPath       string
	KeyFile      string
	WebViewDir   string
	LogFile      string
	MasterKeyHex string
	DetachTTL    time.Duration
	SFTPIdleTTL  time.Duration
}

func normalizeAbsDir(dir string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return "", fmt.Errorf("resolve data dir %q: %w", dir, err)
	}
	return abs, nil
}

// ResolveDesktopDataDir resolves the desktop data directory according to priority:
// 1. explicit -data-dir flag
// 2. TESTBENCH_DATA_DIR environment variable
// 3. portable mode (-portable flag or existing <exeDir>/data directory)
// 4. os.UserConfigDir()/testbench (e.g. %APPDATA%\testbench on Windows)
func ResolveDesktopDataDir(exeDir, flagDataDir, envDataDir string, portableFlag bool) (dataDir string, isPortable bool, err error) {
	if v := strings.TrimSpace(flagDataDir); v != "" {
		dir, err := normalizeAbsDir(v)
		return dir, false, err
	}
	if v := strings.TrimSpace(envDataDir); v != "" {
		dir, err := normalizeAbsDir(v)
		return dir, false, err
	}

	if strings.TrimSpace(exeDir) != "" {
		portableDir := filepath.Join(exeDir, "data")
		if portableFlag {
			dir, err := normalizeAbsDir(portableDir)
			return dir, true, err
		}
		if info, statErr := os.Stat(portableDir); statErr == nil && info.IsDir() {
			dir, err := normalizeAbsDir(portableDir)
			return dir, true, err
		}
	} else if portableFlag {
		dir, err := normalizeAbsDir(filepath.Join(".", "data"))
		return dir, true, err
	}

	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", false, fmt.Errorf("resolve user config dir: %w", err)
	}
	dir, err := normalizeAbsDir(filepath.Join(cfgDir, "testbench"))
	return dir, false, err
}

// LoadDesktop parses desktop CLI flags and environment variables for the desktop runtime.
func LoadDesktop(exeDir string) (DesktopConfig, error) {
	return LoadDesktopWithArgs(exeDir, os.Args[1:])
}

// LoadDesktopWithArgs parses desktop configuration from the supplied CLI argument slice.
func LoadDesktopWithArgs(exeDir string, args []string) (DesktopConfig, error) {
	cfg := DesktopConfig{
		MasterKeyHex: os.Getenv("TESTBENCH_MASTER_KEY"),
		DetachTTL:    60 * time.Second,
		SFTPIdleTTL:  5 * time.Minute,
	}

	if rawTTL := os.Getenv("TESTBENCH_DETACH_TTL"); rawTTL != "" {
		d, err := time.ParseDuration(rawTTL)
		if err != nil {
			return DesktopConfig{}, err
		}
		cfg.DetachTTL = d
	}
	if rawSFTPTTL := os.Getenv("TESTBENCH_SFTP_IDLE_TTL"); rawSFTPTTL != "" {
		d, err := time.ParseDuration(rawSFTPTTL)
		if err != nil {
			return DesktopConfig{}, err
		}
		cfg.SFTPIdleTTL = d
	}

	var flagDataDir string
	var portableFlag bool

	fs := flag.NewFlagSet("testbench-desktop", flag.ContinueOnError)
	fs.StringVar(&flagDataDir, "data-dir", "", "Desktop data directory path")
	fs.BoolVar(&portableFlag, "portable", false, "Store data inside <exe>/data")
	fs.DurationVar(&cfg.DetachTTL, "detach-ttl", cfg.DetachTTL, "Detached terminal session retention TTL")
	fs.DurationVar(&cfg.SFTPIdleTTL, "sftp-idle-ttl", cfg.SFTPIdleTTL, "Idle pooled SFTP client retention TTL")
	if err := fs.Parse(args); err != nil {
		return DesktopConfig{}, err
	}

	dataDir, isPortable, err := ResolveDesktopDataDir(exeDir, flagDataDir, os.Getenv("TESTBENCH_DATA_DIR"), portableFlag)
	if err != nil {
		return DesktopConfig{}, err
	}

	cfg.DataDir = dataDir
	cfg.IsPortable = isPortable
	cfg.DBPath = filepath.Join(dataDir, "testbench.db")
	cfg.KeyFile = filepath.Join(dataDir, "master.key")
	cfg.WebViewDir = filepath.Join(dataDir, "webview2")
	cfg.LogFile = filepath.Join(dataDir, "logs", "testbench.log")

	return cfg, nil
}
