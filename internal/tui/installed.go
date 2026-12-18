package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Dissssy/vsservman/internal/lock"
	"github.com/Dissssy/vsservman/internal/manager"
	"github.com/Dissssy/vsservman/internal/moddb"
)

// installedPage shows the installed mods as cards, with what the mod DB
// has for the game version filled in once a background check returns.
type installedPage struct {
	list      cardList
	lock      *lock.File
	mods      []*lock.Mod // lock.Sorted()
	unmanaged []string
	status    map[string]manager.Status
	checking  bool
	checkErr  error // the last background check failed
	gen       int   // bumped by each refresh; older checks are dropped
}

// statusMsg carries a background check of the installed mods, made by the
// refresh numbered gen.
type statusMsg struct {
	gen    int
	report *manager.Report
	err    error
}

// refresh reloads the lock and the Mods folder listing, then checks the mod
// DB for updates in the background.
func (m *Model) refresh() tea.Cmd {
	if m.mgr == nil {
		return nil
	}
	p := &m.installed
	l, err := m.mgr.Lock()
	if err != nil {
		m.err = err
		return nil
	}
	un, err := m.mgr.Unmanaged()
	if err != nil {
		m.err = err
	}
	p.lock, p.mods, p.unmanaged = l, l.Sorted(), un
	p.list.setLen(len(p.mods))
	p.status = map[string]manager.Status{}
	p.gen++
	// The check runs even with no mods installed, since it also reads the
	// server's game version.
	p.checking, p.checkErr = true, nil
	mgr, gen := m.mgr, p.gen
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

func (p *installedPage) setStatus(msg statusMsg) {
	if msg.gen != p.gen {
		return
	}
	p.checking, p.checkErr = false, msg.err
	if msg.err == nil {
		for _, s := range msg.report.Statuses {
			p.status[s.ModID] = s
		}
	}
}

func (p *installedPage) selected() *lock.Mod {
	if p.list.cursor < len(p.mods) {
		return p.mods[p.list.cursor]
	}
	return nil
}

// installedDBIDs is the set of mod DB ids that are installed.
func (p *installedPage) installedDBIDs() map[int]bool {
	ids := map[int]bool{}
	for _, mod := range p.mods {
		if mod.DBModID != 0 {
			ids[mod.DBModID] = true
		}
	}
	return ids
}

func (p *installedPage) card(i int) modCard {
	mod := p.mods[i]
	c := modCard{DBID: mod.DBModID, Title: mod.Name, Side: mod.Side}
	if c.Title == "" {
		c.Title = mod.ModID
	}
	info := "v" + mod.Version + dimStyle.Render(" · "+mod.Why())
	st, ok := p.status[mod.ModID]
	switch {
	case ok:
		if st.Mod != nil {
			c.Author, c.Logo, c.Tags, c.Downloads = st.Mod.Author, st.Mod.Logo, st.Mod.Tags, st.Mod.Downloads
			c.Summary = plainText(st.Mod.Text)
		}
		switch {
		case st.Outdated() && st.Available != "" && st.Available != st.Installed:
			info += warnStyle.Render("  → " + st.Available + " available")
			c.Badges = append(c.Badges, badge("update", yellow))
		case st.Note != "" || st.Level == moddb.None || st.Level == moddb.Prerelease && st.Available == "":
			info += warnStyle.Render("  " + st.Describe())
		default:
			info += okStyle.Render("  ✓ " + st.Describe())
			if st.Newer != "" {
				info += dimStyle.Render("  (prerelease " + st.Newer + ")")
			}
		}
	case p.checking:
		info += dimStyle.Render("  checking…")
	case p.checkErr != nil:
		info += dimStyle.Render("  status unknown")
	}
	if mod.Pin != "" {
		c.Badges = append(c.Badges, badge("pinned "+mod.Pin, muted))
	}
	c.Info = info
	if len(mod.RequiredBy) > 0 {
		c.Extra = append(c.Extra, "required by "+strings.Join(mod.RequiredBy, ", "))
	}
	if len(mod.Dependencies) > 0 {
		var deps []string
		for d := range mod.Dependencies {
			if d != "game" {
				deps = append(deps, d)
			}
		}
		if len(deps) > 0 {
			c.Extra = append(c.Extra, "needs "+strings.Join(sorted(deps), ", "))
		}
	}
	for _, w := range mod.Warnings {
		c.Extra = append(c.Extra, warnStyle.Render("⚠ "+w))
	}
	return c
}

// header is the line above the cards.
func (p *installedPage) header() string {
	if p.lock == nil {
		return ""
	}
	n, updates := len(p.mods), 0
	for _, s := range p.status {
		if s.Outdated() {
			updates++
		}
	}
	h := boldStyle.Render(plural(n, "mod")) + " installed"
	if updates > 0 {
		h += warnStyle.Render(" · " + plural(updates, "update") + " available")
	}
	if len(p.unmanaged) > 0 {
		h += warnStyle.Render(" · not managed by vsm: " + strings.Join(p.unmanaged, ", "))
	}
	return h
}

func (m *Model) installedKeys(k tea.KeyPressMsg) tea.Cmd {
	mgr, p := m.mgr, &m.installed
	switch k.String() {
	case "enter":
		if mod := p.selected(); mod != nil && mod.DBModID != 0 {
			var dbm *moddb.Mod
			if st, ok := p.status[mod.ModID]; ok {
				dbm = st.Mod
			}
			return m.openDetail(mod.DBModID, dbm)
		}
	case "d", "delete":
		mod := p.selected()
		if mod == nil {
			return nil
		}
		id := mod.ModID
		return m.start("planning removal of "+id, true, func(ctx context.Context) tea.Msg {
			pl, err := mgr.Remove(ctx, []string{id})
			return planMsg{plan: pl, err: err}
		})
	case "u":
		return m.start("finding updates", true, func(ctx context.Context) tea.Msg {
			pl, err := mgr.Update(ctx)
			return planMsg{plan: pl, err: err}
		})
	case "s":
		return m.start("re-installing locked mods", false, func(context.Context) tea.Msg {
			return doneMsg{notice: "Mods folder synced", err: mgr.Sync()}
		})
	case "r":
		m.notice, m.err = "", nil
		return m.refresh()
	case "a":
		return m.switchPage(pageBrowse)
	}
	return nil
}

// lineFor says whether mod DB mod id is installed, for the detail page.
func (p *installedPage) lineFor(id int) string {
	for _, mod := range p.mods {
		if mod.DBModID == id {
			return okStyle.Render("installed: v"+mod.Version) + dimStyle.Render(" ("+mod.Why()+")")
		}
	}
	return ""
}

func sorted(ss []string) []string {
	slices.Sort(ss)
	return ss
}
