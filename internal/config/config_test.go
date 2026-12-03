package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDesktopDataDir(t *testing.T) {
	t.Run("flag overrides env and portable", func(t *testing.T) {
		exeDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(exeDir, "data"), 0o755); err != nil {
			t.Fatal(err)
		}
		dir, portable, err := ResolveDesktopDataDir(exeDir, "/custom/flag-dir", "/custom/env-dir", true)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if portable {
			t.Fatalf("expected portable=false when flagDataDir is set")
		}
		if dir != filepath.Clean("/custom/flag-dir") {
			t.Fatalf("got %q, want %q", dir, filepath.Clean("/custom/flag-dir"))
		}
	})

	t.Run("env overrides portable and default", func(t *testing.T) {
		exeDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(exeDir, "data"), 0o755); err != nil {
			t.Fatal(err)
		}
		dir, portable, err := ResolveDesktopDataDir(exeDir, "", "/custom/env-dir", true)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if portable {
			t.Fatalf("expected portable=false when envDataDir is set")
		}
		if dir != filepath.Clean("/custom/env-dir") {
			t.Fatalf("got %q, want %q", dir, filepath.Clean("/custom/env-dir"))
		}
	})

	t.Run("portable flag forces exe data dir", func(t *testing.T) {
		exeDir := t.TempDir()
		dir, portable, err := ResolveDesktopDataDir(exeDir, "", "", true)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !portable {
			t.Fatalf("expected portable=true")
		}
		want := filepath.Join(exeDir, "data")
		if dir != want {
			t.Fatalf("got %q, want %q", dir, want)
		}
	})

	t.Run("existing exe data dir enables portable mode automatically", func(t *testing.T) {
		exeDir := t.TempDir()
		want := filepath.Join(exeDir, "data")
		if err := os.Mkdir(want, 0o755); err != nil {
			t.Fatal(err)
		}
		dir, portable, err := ResolveDesktopDataDir(exeDir, "", "", false)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !portable {
			t.Fatalf("expected portable=true when exe/data dir exists")
		}
		if dir != want {
			t.Fatalf("got %q, want %q", dir, want)
		}
	})

	t.Run("regular file named data does not trigger portable", func(t *testing.T) {
		exeDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(exeDir, "data"), []byte("not a dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir, portable, err := ResolveDesktopDataDir(exeDir, "", "", false)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if portable {
			t.Fatalf("expected portable=false when data is a regular file")
		}
		cfgDir, _ := os.UserConfigDir()
		want := filepath.Join(cfgDir, "testbench")
		if dir != want {
			t.Fatalf("got %q, want %q", dir, want)
		}
	})

	t.Run("defaults to user config dir", func(t *testing.T) {
		exeDir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir, portable, err := ResolveDesktopDataDir(exeDir, "", "", false)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if portable {
			t.Fatalf("expected portable=false")
		}
		cfgDir, _ := os.UserConfigDir()
		want := filepath.Join(cfgDir, "testbench")
		if dir != want {
			t.Fatalf("got %q, want %q", dir, want)
		}
	})
}

func TestLoadDesktopWithArgs(t *testing.T) {
	exeDir := t.TempDir()
	dataDir := filepath.Join(exeDir, "custom-store")
	t.Setenv("TESTBENCH_MASTER_KEY", "0123456789abcdef")

	cfg, err := LoadDesktopWithArgs(exeDir, []string{"-data-dir", dataDir})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if cfg.DataDir != dataDir || cfg.IsPortable {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.DBPath != filepath.Join(dataDir, "testbench.db") {
		t.Fatalf("unexpected DBPath: %s", cfg.DBPath)
	}
	if cfg.KeyFile != filepath.Join(dataDir, "master.key") {
		t.Fatalf("unexpected KeyFile: %s", cfg.KeyFile)
	}
	if cfg.WebViewDir != filepath.Join(dataDir, "webview2") {
		t.Fatalf("unexpected WebViewDir: %s", cfg.WebViewDir)
	}
	if cfg.LogFile != filepath.Join(dataDir, "logs", "testbench.log") {
		t.Fatalf("unexpected LogFile: %s", cfg.LogFile)
	}
	if cfg.MasterKeyHex != "0123456789abcdef" {
		t.Fatalf("unexpected MasterKeyHex: %s", cfg.MasterKeyHex)
	}
}

func TestResolveDesktopDataDir_NormalizesRelativePathsToAbs(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)

	want := filepath.Join(base, "sub", "store")

	dirFlag, portable, err := ResolveDesktopDataDir(base, "./sub/../sub/store", "", false)
	if err != nil {
		t.Fatalf("ResolveDesktopDataDir relative flag: %v", err)
	}
	if portable || dirFlag != want {
		t.Fatalf("relative flag got (%q, %v), want (%q, false)", dirFlag, portable, want)
	}

	dirEnv, portable, err := ResolveDesktopDataDir(base, "", "sub/store", false)
	if err != nil {
		t.Fatalf("ResolveDesktopDataDir relative env: %v", err)
	}
	if portable || dirEnv != want {
		t.Fatalf("relative env got (%q, %v), want (%q, false)", dirEnv, portable, want)
	}

	dirPortable, portable, err := ResolveDesktopDataDir(".", "", "", true)
	if err != nil {
		t.Fatalf("ResolveDesktopDataDir relative exeDir portable: %v", err)
	}
	wantPortable := filepath.Join(base, "data")
	if !portable || dirPortable != wantPortable {
		t.Fatalf("relative portable got (%q, %v), want (%q, true)", dirPortable, portable, wantPortable)
	}
}
