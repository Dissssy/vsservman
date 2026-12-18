package tui

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"github.com/Dissssy/vsservman/internal/config"
	"github.com/Dissssy/vsservman/internal/manager"
	"github.com/Dissssy/vsservman/internal/vsver"
)

// openSetup edits cfg and saves it to the config path. Leaving the form on
// first run (no valid config yet) quits, since there is nothing to manage.
func (m *Model) openSetup(cfg config.Config) tea.Cmd {
	modsDir, storeDir, lockFile, game := cfg.ModsDir, cfg.StoreDir, cfg.LockFile, cfg.GameVersion
	pre, fuzzy := cfg.AllowPrerelease, cfg.AllowMinorFallback
	uid, gid := strconv.Itoa(cfg.FileUID), strconv.Itoa(cfg.FileGID)

	form := huh.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title("Server files").
				Description("Saved to "+m.cfgPath),
			huh.NewInput().
				Title("Mods folder").
				Description("The server's Mods folder inside the Pelican volume,\ne.g. /var/lib/pelican/volumes/<server-uuid>/data/Mods").
				Value(&modsDir).
				Validate(absPath),
			huh.NewInput().
				Title("Store folder").
				Description("Where downloaded zips are kept. Put it on the same\nfilesystem as the Mods folder so installs are hard links.").
				Value(&storeDir).
				Validate(absPath),
			huh.NewInput().
				Title("Lock file").
				Description("vsm's record of what is installed and why.").
				Value(&lockFile).
				Validate(absPath),
		),
		huh.NewGroup(
			huh.NewInput().
				Title("Game version").
				Description("The version mods are resolved against, e.g. 1.22.7").
				Value(&game).
				Validate(gameVersion),
			huh.NewConfirm().
				Title("Allow prerelease mods by default?").
				Description("dev/pre/rc releases; you can also opt in per mod").
				Value(&pre),
			huh.NewConfirm().
				Title("Fall back to other patches of the same minor version?").
				Description("Used with a warning when a mod has no release tagged for the exact version").
				Value(&fuzzy),
		),
		huh.NewGroup(
			huh.NewInput().
				Title("Owner uid for installed files").
				Description("-1 leaves it as is. Pelican's container user is usually 988.").
				Value(&uid).
				Validate(isInt),
			huh.NewInput().
				Title("Owner gid for installed files").
				Value(&gid).
				Validate(isInt),
		),
	)

	submit := func() tea.Cmd {
		c := cfg
		c.ModsDir, c.StoreDir, c.LockFile = cleanPath(modsDir), cleanPath(storeDir), cleanPath(lockFile)
		c.GameVersion = strings.TrimSpace(game)
		c.AllowPrerelease, c.AllowMinorFallback = pre, fuzzy
		c.FileUID, _ = strconv.Atoi(strings.TrimSpace(uid))
		c.FileGID, _ = strconv.Atoi(strings.TrimSpace(gid))
		if err := config.Save(m.cfgPath, c); err != nil {
			m.err = err
			return m.openSetup(c)
		}
		m.mgr = manager.New(c)
		m.notice, m.err = "saved "+m.cfgPath, nil
		return m.refresh()
	}
	abort := func() tea.Cmd {
		if m.mgr == nil {
			return tea.Quit
		}
		return nil
	}
	return m.openForm(form, submit, abort)
}

func absPath(s string) error {
	if !filepath.IsAbs(strings.TrimSpace(s)) {
		return errors.New("must be an absolute path")
	}
	return nil
}

func gameVersion(s string) error {
	if !vsver.Parse(s).Valid() {
		return errors.New("not a version like 1.22.7")
	}
	return nil
}

func isInt(s string) error {
	if _, err := strconv.Atoi(strings.TrimSpace(s)); err != nil {
		return errors.New("must be a number")
	}
	return nil
}

func cleanPath(s string) string { return filepath.Clean(strings.TrimSpace(s)) }
