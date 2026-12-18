package manager

import (
	"context"
	"fmt"

	"github.com/Dissssy/vsservman/internal/vsver"
)

// The official Vintage Story egg (pelican-eggs/games-standalone): its
// startup variables, and the console line that means the server is up.
const (
	VarReleaseVersion = "RELEASE_VERSION" // game version the install script downloads
	VarFilesBranch    = "FILES_BRANCH"    // stable, unstable or pre
	DoneLine          = "Dedicated Server now running on Port"
)

// GameVersion is the game version the server installs: its RELEASE_VERSION
// startup variable. "latest" is refused, since it doesn't say which version
// was installed; pin an exact version instead.
func (m *Manager) GameVersion(ctx context.Context) (string, error) {
	st, err := m.Pelican.Startup(ctx)
	if err != nil {
		return "", err
	}
	v := st.Var(VarReleaseVersion)
	if v == nil {
		return "", fmt.Errorf("server %s has no %s startup variable (is it on the Vintage Story egg?)", m.Cfg.PelicanServer, VarReleaseVersion)
	}
	game := v.Value
	if game == "" {
		game = v.Default
	}
	if !vsver.Parse(game).Valid() {
		return "", fmt.Errorf("%s is %q; set it to an exact game version such as 1.22.7 so vsm knows which version is installed", VarReleaseVersion, game)
	}
	return game, nil
}
