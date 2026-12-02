package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultValues(t *testing.T) {
	cfg := Default()
	if cfg.Theme != "tide-night" {
		t.Fatalf("default theme = %q, want tide-night", cfg.Theme)
	}
	if cfg.Density != "compact" {
		t.Fatalf("default density = %q, want compact", cfg.Density)
	}
	if !cfg.Shadow || !cfg.ShowIcons {
		t.Fatalf("shadow=%v showIcons=%v, want both true", cfg.Shadow, cfg.ShowIcons)
	}
	if cfg.MaxParallel != 2 {
		t.Fatalf("default maxParallel = %d, want 2", cfg.MaxParallel)
	}
	if !cfg.AutoReconnect || !cfg.RecoverInterruptedTransfers || !cfg.CheckConnectivity {
		t.Fatalf("reliability defaults = reconnect=%v recovery=%v connectivity=%v, want all true",
			cfg.AutoReconnect, cfg.RecoverInterruptedTransfers, cfg.CheckConnectivity)
	}
	if cfg.Layout.FileSplit != 0.5 || cfg.Layout.BottomSplit != 0.28 {
		t.Fatalf("default layout = %+v, want 0.5/0.28", cfg.Layout)
	}
	if cfg.Sort.Key != "name" || cfg.Sort.Desc {
		t.Fatalf("default sort = %+v, want name/asc", cfg.Sort)
	}
}

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatalf("Load on missing file: %v", err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("Load on missing file = %+v, want defaults %+v", cfg, Default())
	}
}

// A corrupt file still yields a usable config so the app can start, but it
// must report ErrCorrupt as well: the file is there and holds the user's
// saved profiles, and a caller that cannot tell it apart from a missing file
// will happily save defaults straight over them.
func TestLoadCorruptFileReturnsDefaultsAndReportsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("this is not [ valid toml"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	cfg, err := Load(path)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Load on corrupt file err = %v, want ErrCorrupt", err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("Load on corrupt file = %+v, want defaults %+v", cfg, Default())
	}
}

// A missing file is the ordinary first run and must stay distinguishable from
// a corrupt one — no error at all.
func TestLoadMissingFileIsNotCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.toml")
	if _, err := Load(path); err != nil {
		t.Fatalf("Load on missing file = %v, want no error", err)
	}
}

func TestSaveThenLoadRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	want := Config{
		Theme:       "nord",
		Density:     "comfortable",
		Shadow:      false,
		ShowIcons:   false,
		MaxParallel: 4,
		Editor:      "nvim",
		Layout:      Layout{FileSplit: 0.63, BottomSplit: 0.21},
		Sort:        Sort{Key: "size", Desc: true},
		// One profile carries bookmarks and the other leaves them nil, so this
		// covers both the round trip and the omitempty case. The assertion
		// below is a whole-struct DeepEqual, which would catch a nil coming
		// back as an empty slice.
		LocalBookmarks: []string{"/home/bob/projects", "/etc/nginx"},
		Profiles: []Profile{
			{ID: "p1", Name: "bob@ftp.example.com (sftp)", Protocol: "sftp", Host: "ftp.example.com", Port: 2222, User: "bob", StartPath: "/home/bob", IdentityFile: "/home/bob/.ssh/custom_key", KnownHosts: "/home/bob/.ssh/kh", LastUsedUnix: 1700000000, Bookmarks: []string{"/var/www", "/var/log/nginx"}},
			{ID: "p2", Name: "locked-down", Protocol: "sftp", Host: "secure.example.com", Port: 22, User: "ops", StartPath: "/srv", HostKeyPolicy: "strict", Auth: "password"},
		},
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
}

func TestSaveCreatesParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "config.toml")
	if err := Save(path, Default()); err != nil {
		t.Fatalf("Save into missing parent dirs: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saved file missing: %v", err)
	}
}

func TestSaveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := Save(path, Default()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// No leftover temp files after a successful save.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" {
		t.Fatalf("directory has %v, want only config.toml", entries)
	}
}

// The next two tests assert the Unix XDG layout; on other platforms the
// stdlib helpers return platform-specific roots, so they are Unix-only.

func TestResolveHonoursXDGEnvironment(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg/config")
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg/state")
	t.Setenv("XDG_CACHE_HOME", "/tmp/xdg/cache")

	got := Resolve()
	want := Paths{
		Config: "/tmp/xdg/config/tideftp",
		State:  "/tmp/xdg/state/tideftp",
		Cache:  "/tmp/xdg/cache/tideftp",
	}
	if got != want {
		t.Fatalf("Resolve = %+v, want %+v", got, want)
	}
	if ConfigPath() != "/tmp/xdg/config/tideftp/config.toml" {
		t.Fatalf("ConfigPath = %q", ConfigPath())
	}
}

func TestResolveFallsBackToHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")

	got := Resolve()
	want := Paths{
		Config: filepath.Join(home, ".config", "tideftp"),
		State:  filepath.Join(home, ".local", "state", "tideftp"),
		Cache:  filepath.Join(home, ".cache", "tideftp"),
	}
	if got != want {
		t.Fatalf("Resolve = %+v, want %+v", got, want)
	}
}

// Profiles from before IDs existed get one on load, and it is stable once saved.
func TestLoadAssignsProfileIDsAndKeepsThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	old := "[[profiles]]\nname = \"web\"\nprotocol = \"sftp\"\nhost = \"web1.example.com\"\nport = 22\nuser = \"deploy\"\nstart_path = \"\"\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	id := cfg.Profiles[0].ID
	if id == "" {
		t.Fatal("a profile from an older config was not given an ID")
	}
	cfg.Profiles[0].KnownHosts = "/tmp/kh"
	cfg.Profiles[0].FTPSInsecure = true
	cfg.Profiles[0].LastUsedUnix = 42
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Profiles, cfg.Profiles) {
		t.Fatalf("round trip = %+v, want %+v", again.Profiles, cfg.Profiles)
	}
	if again.Profiles[0].ID != id {
		t.Fatalf("ID changed across save/load: %q -> %q", id, again.Profiles[0].ID)
	}
}
