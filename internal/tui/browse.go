package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/Dissssy/vsservman/internal/moddb"
)

// browsePage searches the mod DB's mod list. The list is fetched once per
// filter and searched locally, so typing is instant.
type browsePage struct {
	list        cardList
	search      textinput.Model
	all         []moddb.Listing
	hay         []string // lowercased searchable text of each of all
	shown       []int    // indexes into all, after search and sort
	loaded      bool
	loading     bool
	err         error
	allVersions bool // list mods for every game version, not just ours
	order       int  // index into sortOrders
	gen         int

	queue []moddb.Listing // mods to install, in the order queued
}

type browseMsg struct {
	gen  int
	game string // the server's game version, if it was read for the filter
	mods []moddb.Listing
	err  error
}

var sortOrders = []struct {
	name string
	less func(a, b *moddb.Listing) int
}{
	{"most downloaded", func(a, b *moddb.Listing) int { return b.Downloads - a.Downloads }},
	{"trending", func(a, b *moddb.Listing) int { return b.TrendingPoints - a.TrendingPoints }},
	{"most followed", func(a, b *moddb.Listing) int { return b.Follows - a.Follows }},
	{"recently updated", func(a, b *moddb.Listing) int { return strings.Compare(b.LastReleased, a.LastReleased) }},
	{"name", func(a, b *moddb.Listing) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	}},
}

func newBrowsePage() browsePage {
	in := textinput.New()
	in.Prompt = "⌕ "
	in.Placeholder = "search mods  (/ to focus)"
	return browsePage{search: in}
}

// load fetches the mod list for the current filter.
func (m *Model) loadBrowse() tea.Cmd {
	p := &m.browse
	p.gen++
	p.loading, p.err = true, nil
	mgr, gen, all := m.mgr, p.gen, p.allVersions
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		ctx := context.Background()
		game := ""
		if !all {
			var err error
			if game, err = mgr.GameVersion(ctx); err != nil {
				return browseMsg{gen: gen, err: err}
			}
		}
		mods, err := mgr.DB.Mods(ctx, game)
		return browseMsg{gen, game, mods, err}
	})
}

func (p *browsePage) setMods(msg browseMsg) {
	if msg.gen != p.gen {
		return
	}
	p.loading, p.err = false, msg.err
	if msg.err == nil {
		p.all, p.loaded = msg.mods, true
		p.hay = make([]string, len(p.all))
		for i, l := range p.all {
			p.hay[i] = strings.ToLower(strings.Join(append([]string{l.Name, l.Summary, l.Author, l.URLAlias, strings.Join(l.ModIDStrs, " ")}, l.Tags...), " "))
		}
	}
	p.apply()
	p.list.top()
}

// apply recomputes shown from the search text and sort order. Every word
// of the query must appear in the mod's name, summary, author, ids or tags.
func (p *browsePage) apply() {
	words := strings.Fields(strings.ToLower(p.search.Value()))
	p.shown = p.shown[:0]
	for i, hay := range p.hay {
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			p.shown = append(p.shown, i)
		}
	}
	less := sortOrders[p.order].less
	slices.SortStableFunc(p.shown, func(a, b int) int { return less(&p.all[a], &p.all[b]) })
	p.list.setLen(len(p.shown))
}

func (p *browsePage) selected() *moddb.Listing {
	if p.list.cursor < len(p.shown) {
		return &p.all[p.shown[p.list.cursor]]
	}
	return nil
}

func (p *browsePage) queued(id int) bool {
	return slices.ContainsFunc(p.queue, func(l moddb.Listing) bool { return l.ModID == id })
}

func (p *browsePage) toggleQueue(l moddb.Listing) {
	if i := slices.IndexFunc(p.queue, func(q moddb.Listing) bool { return q.ModID == l.ModID }); i >= 0 {
		p.queue = slices.Delete(p.queue, i, i+1)
		return
	}
	p.queue = append(p.queue, l)
}

func (m *Model) browseCard(i int) modCard {
	p := &m.browse
	l := &p.all[p.shown[i]]
	c := modCard{
		DBID: l.ModID, Title: l.Name, Author: l.Author, Summary: l.Summary, Logo: l.Logo,
		Side: l.Side, Tags: l.Tags, Downloads: l.Downloads,
	}
	if m.installed.installedDBIDs()[l.ModID] {
		c.Badges = append(c.Badges, badge("installed", green))
	}
	if p.queued(l.ModID) {
		c.Badges = append(c.Badges, badge("queued", accent))
	}
	info := dimStyle.Render(strings.Join(l.ModIDStrs, ", "))
	if l.LastReleased != "" {
		info += dimStyle.Render("  · updated " + dateOnly(l.LastReleased))
	}
	c.Info = info
	c.Extra = []string{
		fmt.Sprintf("%s followers · %s trending", humanCount(l.Follows), itoa(l.TrendingPoints)),
		dimStyle.Render(moddb.PageURL(m.mgr.DB.BaseURL, l.ModID, l.URLAlias)),
	}
	return c
}

func (p *browsePage) header(game string) string {
	filter := "for game " + game
	if game == "" {
		filter = "for the server's game version"
	}
	if p.allVersions {
		filter = "for every game version"
	}
	h := p.search.View() + "\n"
	switch {
	case p.loading:
		h += dimStyle.Render("loading the mod list " + filter + "…")
	case p.err != nil:
		h += errStyle.Render("couldn't load the mod list: " + p.err.Error())
	default:
		h += boldStyle.Render(plural(len(p.shown), "mod")) + dimStyle.Render(" "+filter+" · sorted by "+sortOrders[p.order].name)
	}
	if len(p.queue) > 0 {
		var names []string
		for _, q := range p.queue {
			names = append(names, q.Name)
		}
		h += "  " + titleStyle.Render("queued: ") + strings.Join(names, ", ")
	}
	return h
}

// searchKeys handles keys while the search box has focus.
func (m *Model) searchKeys(k tea.KeyPressMsg) tea.Cmd {
	p := &m.browse
	switch k.String() {
	case "esc":
		p.search.SetValue("")
		p.search.Blur()
	case "enter", "tab", "down":
		p.search.Blur()
	default:
		var cmd tea.Cmd
		p.search, cmd = p.search.Update(k)
		p.apply()
		p.list.top()
		return cmd
	}
	p.apply()
	return nil
}

func (m *Model) browseKeys(k tea.KeyPressMsg) tea.Cmd {
	p := &m.browse
	switch k.String() {
	case "/":
		return p.search.Focus()
	case "enter":
		if l := p.selected(); l != nil {
			return m.openDetail(l.ModID, nil)
		}
	case "space":
		if l := p.selected(); l != nil {
			p.toggleQueue(*l)
		}
	case "i":
		return m.installQueue()
	case "x":
		p.queue = nil
	case "v":
		p.allVersions = !p.allVersions
		return m.loadBrowse()
	case "o":
		p.order = (p.order + 1) % len(sortOrders)
		p.apply()
		p.list.top()
	case "r":
		return m.loadBrowse()
	case "+":
		return m.openAdd()
	}
	return nil
}

// installQueue plans adding every queued mod.
func (m *Model) installQueue() tea.Cmd {
	p := &m.browse
	if len(p.queue) == 0 {
		m.notice = "nothing queued: space queues the selected mod"
		return nil
	}
	refs := make([]string, len(p.queue))
	for i, q := range p.queue {
		refs[i] = itoa(q.ModID)
	}
	mgr := m.mgr
	return m.start("resolving "+plural(len(refs), "queued mod"), true, func(ctx context.Context) tea.Msg {
		pl, err := mgr.Add(ctx, refs, false)
		return planMsg{plan: pl, err: err, clearsQueue: true}
	})
}

func dateOnly(ts string) string {
	d, _, _ := strings.Cut(ts, " ")
	return d
}
