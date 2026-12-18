package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

type Config struct {
	// The server's Mods folder, i.e. inside the Pelican volume:
	// /var/lib/pelican/volumes/<server-uuid>/data/Mods (exact path depends on the egg).
	ModsDir string `toml:"mods_dir"`
	// Where downloaded zips are staged. Keep it on the same filesystem as
	// ModsDir so installs are hard links rather than copies.
	StoreDir string `toml:"store_dir"`
	LockFile string `toml:"lock_file"`

	// Game version to resolve mods against until Pelican integration can
	// read it from the server.
	GameVersion string `toml:"game_version"`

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

// Load reads path; relative store/lock paths resolve against the config's dir.
func Load(path string) (Config, error) {
	c := Default()
	if _, err := toml.DecodeFile(path, &c); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, fmt.Errorf("no config at %s (create one with `vsm init`)", path)
		}
		return c, err
	}
	base := filepath.Dir(path)
	for _, p := range []*string{&c.StoreDir, &c.LockFile, &c.ModsDir} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	if c.ModsDir == "" {
		return c, fmt.Errorf("%s: mods_dir is required", path)
	}
	if c.GameVersion == "" {
		return c, fmt.Errorf("%s: game_version is required", path)
	}
	return c, nil
}

const Example = `# vsm configuration

# The server's Mods folder inside the Pelican volume.
mods_dir = "/var/lib/pelican/volumes/SERVER-UUID/Mods"

# Staging area for downloaded zips. Same filesystem as mods_dir => hard links.
store_dir = "/var/lib/vsm/store"
lock_file = "/var/lib/vsm/vsm.lock.json"

# Game version mods are resolved against.
game_version = "1.22.7"

# Accept dev/pre/rc mod releases by default (can also be opted in per mod).
allow_prerelease = false
# If a mod has no release tagged for the exact game version, accept one tagged
# for another patch of the same minor version (with a warning).
allow_minor_fallback = true

# Owner for files placed in mods_dir (Pelican's container user is usually 988).
file_uid = -1
file_gid = -1
`
