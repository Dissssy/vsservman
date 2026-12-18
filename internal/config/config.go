package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

type Config struct {
	// The server's Mods folder, i.e. inside the Pelican volume:
	// /var/lib/pelican/volumes/<server-uuid>/data/Mods (official Vintage Story egg).
	ModsDir string `toml:"mods_dir"`
	// Where downloaded zips are staged. Keep it on the same filesystem as
	// ModsDir so installs are hard links rather than copies.
	StoreDir string `toml:"store_dir"`
	LockFile string `toml:"lock_file"`

	// The Pelican panel and the server on it. The game version is read from
	// the server's RELEASE_VERSION startup variable. The key is a client API
	// key; it may reach other servers, but vsm only touches PelicanServer.
	PelicanURL    string `toml:"pelican_url"`
	PelicanKey    string `toml:"pelican_key"`
	PelicanServer string `toml:"pelican_server"` // identifier (short id) or UUID

	AllowPrerelease    bool `toml:"allow_prerelease"`
	AllowMinorFallback bool `toml:"allow_minor_fallback"`

	// Ownership for files placed in ModsDir (-1 leaves as-is).
	FileUID int `toml:"file_uid"`
	FileGID int `toml:"file_gid"`
}

func Default() Config {
	return Config{
		StoreDir:           "/var/lib/vsm/store",
		LockFile:           "/var/lib/vsm/vsm.lock.json",
		AllowMinorFallback: true,
		FileUID:            -1,
		FileGID:            -1,
	}
}

// Load reads path and checks that the required settings are present.
func Load(path string) (Config, error) {
	c, err := Read(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, fmt.Errorf("no config at %s (create one with `vsm init` or by running `vsm`)", path)
		}
		return c, err
	}
	if err := c.Validate(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Read decodes path over the defaults without validating it, so a partial
// config can be completed interactively. Relative store/lock/mods paths
// resolve against the config's directory. A missing file returns the
// defaults and an error wrapping os.ErrNotExist.
func Read(path string) (Config, error) {
	c := Default()
	if _, err := toml.DecodeFile(path, &c); err != nil {
		return Default(), err
	}
	base := filepath.Dir(path)
	for _, p := range []*string{&c.StoreDir, &c.LockFile, &c.ModsDir} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	return c, nil
}

// Validate reports the first required setting that is missing.
func (c Config) Validate() error {
	switch {
	case c.ModsDir == "":
		return errors.New("mods_dir is required")
	case c.StoreDir == "":
		return errors.New("store_dir is required")
	case c.LockFile == "":
		return errors.New("lock_file is required")
	case c.PelicanURL == "":
		return errors.New("pelican_url is required")
	case c.PelicanKey == "":
		return errors.New("pelican_key is required")
	case c.PelicanServer == "":
		return errors.New("pelican_server is required")
	}
	return nil
}

// Save writes c to path atomically, creating its directory. The file is
// readable by its owner only, since it holds the API key.
func Save(path string, c Config) error {
	var buf bytes.Buffer
	buf.WriteString("# vsm configuration (written by vsm; `vsm init` shows a commented example)\n\n")
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

const Example = `# vsm configuration

# The server's Mods folder inside the Pelican volume.
mods_dir = "/var/lib/pelican/volumes/SERVER-UUID/data/Mods"

# Staging area for downloaded zips. Same filesystem as mods_dir => hard links.
store_dir = "/var/lib/vsm/store"
lock_file = "/var/lib/vsm/vsm.lock.json"

# The Pelican panel, a client API key (Account > API Keys) and the server's
# identifier (the short id in its panel URL) or UUID. vsm reads the game
# version from the server's RELEASE_VERSION startup variable.
pelican_url = "https://panel.example.com"
pelican_key = "pacc_..."
pelican_server = "SERVER-ID"

# Accept dev/pre/rc mod releases by default (can also be opted in per mod).
allow_prerelease = false
# If a mod has no release tagged for the exact game version, accept one tagged
# for another patch of the same minor version (with a warning).
allow_minor_fallback = true

# Owner for files placed in mods_dir (Pelican's container user is usually 988).
file_uid = -1
file_gid = -1
`
