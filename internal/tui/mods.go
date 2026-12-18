package tui

import (
	"context"
	"errors"
	"strings"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"github.com/Dissssy/vsservman/internal/lock"
	"github.com/Dissssy/vsservman/internal/manager"
)

// modsView is the table of installed mods, with what the mod DB has for
// the configured game version filled in once a background check returns.
type modsView struct {
	table     table.Model
	lock      *lock.File
	unmanaged []string
	status    map[string]manager.Status
	checking  bool
	checkErr  error  // the last background check failed
	game      string // the server's game version, from the last check
	gen       int    // bumped by each refresh; older checks are dropped
	width     int
}

// statusMsg carries a background check of the installed mods, made by the
// refresh numbered gen.
type statusMsg struct {
	gen    int
	report *manager.Report
	err    error
}

func newModsView() modsView {
	styles := table.DefaultStyles()
	styles.Header = styles.Header.
		BorderStyle(lipgloss.NormalBorder()).
		BorderBottom(true).
		BorderForeground(lipgloss.Color("8"))
	return modsView{
		table:  table.New(table.WithFocused(true), table.WithStyles(styles)),
		status: map[string]manager.Status{},
	}
}

// refresh reloads the lock and the Mods folder listing, then checks the mod
// DB for updates in the background.
func (m *Model) refresh() tea.Cmd {
	if m.mgr == nil {
		return nil
	}
	l, err := m.mgr.Lock()
	if err != nil {
		m.err = err
		return nil
	}
	un, err := m.mgr.Unmanaged()
	if err != nil {
		m.err = err
	}
	m.mods.lock, m.mods.unmanaged = l, un
	m.mods.status = map[string]manager.Status{}
	m.mods.gen++
	m.mods.checking, m.mods.checkErr = true, nil
	m.mods.setRows()
	mgr, gen := m.mgr, m.mods.gen
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		ctx := context.Background()
		game, err := mgr.GameVersion(ctx)
		if err != nil {
			return statusMsg{gen: gen, err: err}
		}
		rep, err := mgr.Check(ctx, game)
		return statusMsg{gen: gen, report: rep, err: err}
	})
}

func (v *modsView) setStatus(msg statusMsg) {
	if msg.gen != v.gen {
		return
	}
	v.checking, v.checkErr = false, msg.err
	if msg.err == nil {
		v.game = msg.report.Game
		for _, s := range msg.report.Statuses {
			v.status[s.ModID] = s
		}
	}
	v.setRows()
}

func (v *modsView) resize(width, height int) {
	v.width = width
	// The table's height includes its header and border.
	v.table.SetHeight(max(height-1, 3))
	v.setRows()
}

func (v *modsView) setRows() {
	if v.lock == nil {
		return
	}
	titles := []string{"MOD", "INSTALLED", "AVAILABLE", "STATUS", "WHY"}
	var rows []table.Row
	for _, mod := range v.lock.Sorted() {
		avail, status := "", ""
		if s, ok := v.status[mod.ModID]; ok {
			avail, status = s.Available, s.Describe()
			if s.Available == "" && s.Note == "" {
				avail = "-"
			}
		} else if v.checking {
			status = "…"
		} else if v.checkErr != nil {
			avail, status = "?", "unknown"
		}
		rows = append(rows, table.Row{mod.ModID, mod.Version, avail, status, mod.Why()})
	}
	cols := make([]table.Column, len(titles))
	used := 0
	for i, t := range titles {
		w := len(t)
		for _, r := range rows {
			w = max(w, lipgloss.Width(r[i]))
		}
		cols[i] = table.Column{Title: t, Width: w}
		used += w + 2 // cell padding
	}
	// Give the overflow to the last column, which is the least important.
	if v.width > 0 && used > v.width {
		last := &cols[len(cols)-1]
		last.Width = max(last.Width-(used-v.width), 8)
	}
	// Columns before rows: SetRows renders against the current columns.
	v.table.SetRows(nil)
	v.table.SetColumns(cols)
	v.table.SetRows(rows)
	v.table.SetWidth(v.width)
}

func (v *modsView) selected() string {
	if r := v.table.SelectedRow(); r != nil {
		return r[0]
	}
	return ""
}

func (v *modsView) view() string {
	if v.lock == nil {
		return ""
	}
	var b strings.Builder
	if len(v.lock.Mods) == 0 {
		b.WriteString(dimStyle.Render("No mods installed yet. Press a to add one."))
	} else {
		b.WriteString(v.table.View())
	}
	b.WriteString("\n")
	if len(v.unmanaged) > 0 {
		b.WriteString(warnStyle.Render("not managed by vsm: " + strings.Join(v.unmanaged, ", ")))
	}
	return b.String()
}

func (m *Model) updateMods(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		var cmd tea.Cmd
		m.mods.table, cmd = m.mods.table.Update(msg)
		return m, cmd
	}
	if m.mgr == nil {
		// Setup was saved but failed; only quitting makes sense.
		if k.String() == "q" {
			return m, tea.Quit
		}
		return m, nil
	}
	mgr := m.mgr
	switch k.String() {
	case "q":
		return m, tea.Quit
	case "a":
		return m, m.openAdd()
	case "d", "delete":
		id := m.mods.selected()
		if id == "" {
			return m, nil
		}
		return m, m.start("planning removal of "+id, true, func(ctx context.Context) tea.Msg {
			p, err := mgr.Remove(ctx, []string{id})
			return planMsg{p, err}
		})
	case "u":
		return m, m.start("finding updates", true, func(ctx context.Context) tea.Msg {
			p, err := mgr.Update(ctx)
			return planMsg{p, err}
		})
	case "s":
		return m, m.start("re-installing locked mods", false, func(context.Context) tea.Msg {
			return doneMsg{notice: "Mods folder synced", err: mgr.Sync()}
		})
	case "r":
		m.notice, m.err = "", nil
		return m, m.refresh()
	case "g":
		return m, m.openCheck()
	case "c":
		m.notice, m.err = "", nil
		return m, m.openSetup(mgr.Cfg)
	}
	var cmd tea.Cmd
	m.mods.table, cmd = m.mods.table.Update(msg)
	return m, cmd
}

func (m *Model) openAdd() tea.Cmd {
	var refs string
	var pre bool
	form := huh.NewForm(huh.NewGroup(
		huh.NewInput().
			Title("Add mods").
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
			return planMsg{p, err}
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
