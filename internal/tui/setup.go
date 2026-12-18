package tui

import (
	"errors"
	"net/url"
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
	modsDir, storeDir, lockFile := cfg.ModsDir, cfg.StoreDir, cfg.LockFile
	panel, key, server := cfg.PelicanURL, cfg.PelicanKey, cfg.PelicanServer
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
				Title("Pelican panel URL").
				Description("e.g. https://panel.example.com").
				Value(&panel).
				Validate(httpURL),
			huh.NewInput().
				Title("Pelican client API key").
				Description("From Account > API Keys in the panel.").
				EchoMode(huh.EchoModePassword).
				Value(&key).
				Validate(required),
			huh.NewInput().
				Title("Server identifier").
				Description("The short id in the server's panel URL, or its UUID.\nvsm reads the game version from its RELEASE_VERSION variable.").
				Value(&server).
				Validate(required),
		),
		huh.NewGroup(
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
		c.PelicanURL, c.PelicanKey, c.PelicanServer = strings.TrimRight(strings.TrimSpace(panel), "/"), strings.TrimSpace(key), strings.TrimSpace(server)
		c.AllowPrerelease, c.AllowMinorFallback = pre, fuzzy
		c.FileUID, _ = strconv.Atoi(strings.TrimSpace(uid))
		c.FileGID, _ = strconv.Atoi(strings.TrimSpace(gid))
		if err := config.Save(m.cfgPath, c); err != nil {
			m.err = err
			return m.openSetup(c)
		}
		m.setManager(manager.New(c))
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

func httpURL(s string) error {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("must be a URL like https://panel.example.com")
	}
	return nil
}

func required(s string) error {
	if strings.TrimSpace(s) == "" {
		return errors.New("required")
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
