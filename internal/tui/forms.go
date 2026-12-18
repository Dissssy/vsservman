package tui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// openAdd adds mods by reference, for what the browser can't find: pinned
// versions and download links.
func (m *Model) openAdd() tea.Cmd {
	var refs string
	var pre bool
	form := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title("Add mods by reference").
			Description("Slugs (carryon), pinned versions (carryon@1.14.3) or download links,\nseparated by spaces").
			Value(&refs).
			Validate(func(s string) error {
				if strings.TrimSpace(s) == "" {
					return errors.New("enter at least one mod")
				}
				return nil
			}),
		huh.NewConfirm().
			Title("Allow prerelease versions of these mods?").
			Value(&pre),
	))
	mgr := m.mgr
	return m.openForm(form, func() tea.Cmd {
		args := strings.Fields(refs)
		return m.start("resolving "+strings.Join(args, ", "), true, func(ctx context.Context) tea.Msg {
			p, err := mgr.Add(ctx, args, pre)
			return planMsg{plan: p, err: err}
		})
	}, nil)
}

func (m *Model) openCheck() tea.Cmd {
	var game string
	form := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title("Check a game version").
			Description("Does every installed mod have a release for it? Leave empty for the latest stable version.").
			Placeholder("latest").
			Value(&game).
			Validate(func(s string) error {
				if strings.TrimSpace(s) == "" {
					return nil
				}
				return gameVersion(s)
			}),
	))
	mgr := m.mgr
	return m.openForm(form, func() tea.Cmd {
		game := strings.TrimSpace(game)
		label := "checking mods against " + game
		if game == "" {
			label = "checking mods against the latest game version"
		}
		return m.start(label, true, func(ctx context.Context) tea.Msg {
			if game == "" {
				g, err := mgr.DB.LatestStableGame(ctx)
				if err != nil {
					return reportMsg{err: err}
				}
				game = g
			}
			rep, err := mgr.Check(ctx, game)
			return reportMsg{rep, err}
		})
	}, nil)
}
