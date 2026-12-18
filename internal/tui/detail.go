package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"charm.land/lipgloss/v2"
	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"

	"github.com/Dissssy/vsservman/internal/moddb"
	"github.com/Dissssy/vsservman/internal/vsver"
)

// detailPage is a mod's full page: logo, facts, releases, the description
// rendered from its HTML, and screenshots.
type detailPage struct {
	id     int
	mod    *moddb.Mod // nil while loading
	err    error
	scroll viewport.Model

	// The description is the slow part to render, so it is kept per width.
	desc      string
	descWidth int
}

type detailMsg struct {
	id  int
	mod *moddb.Mod
	err error
}

// maxScreenshots is how many screenshots the page shows.
const maxScreenshots = 4

// openDetail shows mod id, fetching it unless mod is given.
func (m *Model) openDetail(id int, mod *moddb.Mod) tea.Cmd {
	m.detail = detailPage{id: id, mod: mod, scroll: viewport.New()}
	m.mode = modeDetail
	m.layout()
	if mod != nil {
		m.buildDetail()
		return nil
	}
	db := m.mgr.DB
	return m.start("loading mod page", true, func(ctx context.Context) tea.Msg {
		mod, err := db.GetMod(ctx, itoa(id))
		return detailMsg{id, mod, err}
	})
}

func (p *detailPage) imageURLs() []string {
	if p.mod == nil {
		return nil
	}
	urls := []string{p.mod.Logo}
	for i, s := range p.mod.Screenshots {
		if i == maxScreenshots {
			break
		}
		urls = append(urls, s.MainFile)
	}
	return urls
}

// buildDetail renders the page into the viewport, keeping the scroll
// position. It runs again when the size changes or an image arrives.
func (m *Model) buildDetail() {
	p := &m.detail
	if p.mod == nil {
		return
	}
	mod := p.mod
	w := max(p.scroll.Width()-2, 20)

	logoCols := min(40, w/3)
	logoRows := m.images.rows(mod.Logo, logoCols, logoCols/2)
	logo := m.images.view(mod.Logo, logoCols, logoRows)

	facts := []string{titleStyle.Render(mod.Name)}
	if mod.Author != "" {
		facts = append(facts, dimStyle.Render("by ")+mod.Author)
	}
	facts = append(facts, "")
	facts = append(facts, m.compatLine(mod))
	if l := m.installed.lineFor(mod.ModID); l != "" {
		facts = append(facts, l)
	}
	if m.browse.queued(mod.ModID) {
		facts = append(facts, titleStyle.Render("queued for install"))
	}
	facts = append(facts, "",
		fmt.Sprintf("↓ %s downloads · %s followers", humanCount(mod.Downloads), humanCount(mod.Follows)),
	)
	var about []string
	if mod.Side != "" {
		about = append(about, mod.Side+" side")
	}
	if mod.Created != "" {
		about = append(about, "created "+dateOnly(mod.Created))
	}
	if mod.LastReleased != "" {
		about = append(about, "updated "+dateOnly(mod.LastReleased))
	}
	if len(about) > 0 {
		facts = append(facts, dimStyle.Render(strings.Join(about, " · ")))
	}
	if tags := strings.Join(nonEmpty(mod.Tags), ", "); tags != "" {
		facts = append(facts, dimStyle.Render("tags: ")+tags)
	}
	facts = append(facts, "")
	for _, link := range []struct{ name, url string }{
		{"page", moddb.PageURL(m.mgr.DB.BaseURL, mod.ModID, mod.URLAlias)},
		{"home", mod.HomepageURL}, {"source", mod.SourceCodeURL},
		{"issues", mod.IssueTrackerURL}, {"wiki", mod.WikiURL},
	} {
		if link.url != "" {
			facts = append(facts, dimStyle.Render(fmt.Sprintf("%-7s", link.name))+link.url)
		}
	}
	factW := max(w-logoCols-3, 20)
	for i, f := range facts {
		facts[i] = lipgloss.Wrap(f, factW, "/&?")
	}
	top := lipgloss.JoinHorizontal(lipgloss.Top, logo, "   ", strings.Join(facts, "\n"))

	sections := []string{top, "", section("Releases", w), m.releases(mod, w)}
	if p.descWidth != w {
		p.desc, p.descWidth = renderDescription(mod.Text, w), w
	}
	sections = append(sections, "", section("Description", w), p.desc)
	if len(mod.Screenshots) > 0 {
		sections = append(sections, section("Screenshots", w))
		shotCols := min(w, 80)
		for i, s := range mod.Screenshots {
			if i == maxScreenshots {
				sections = append(sections, dimStyle.Render(fmt.Sprintf("and %d more on the mod page", len(mod.Screenshots)-i)))
				break
			}
			sections = append(sections, m.images.view(s.MainFile, shotCols, m.images.rows(s.MainFile, shotCols, 40)), "")
		}
	}
	y := p.scroll.YOffset()
	p.scroll.SetContent(strings.Join(sections, "\n"))
	p.scroll.SetYOffset(y)
}

// compatLine says which release vsm would pick for the game version.
func (m *Model) compatLine(mod *moddb.Mod) string {
	game := m.game()
	if game == "" {
		return dimStyle.Render("the server's game version isn't known yet")
	}
	c := moddb.Best(mod, game, m.mgr.Policy())
	switch {
	case c.Release != nil && c.Level == moddb.Exact:
		return okStyle.Render(fmt.Sprintf("✓ %s for game %s", c.Release.ModVersion, game))
	case c.Release != nil:
		return warnStyle.Render(fmt.Sprintf("~ %s for game %s (%s)", c.Release.ModVersion, game, c.Level))
	case c.Level == moddb.Prerelease:
		return warnStyle.Render("only a prerelease exists for game " + game)
	}
	return errStyle.Render("✕ no release for game " + game)
}

// releases lists the newest releases, marking those tagged for our game.
func (m *Model) releases(mod *moddb.Mod, w int) string {
	game := m.game()
	var lines []string
	for i, r := range mod.Releases {
		if i == 8 {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("  and %d older", len(mod.Releases)-i)))
			break
		}
		mark, st := "  ", dimStyle
		if r.HasTag(game) {
			mark, st = okStyle.Render("✓ "), lipgloss.NewStyle()
		}
		line := fmt.Sprintf("%-16s %s  %s", r.ModVersion, dateOnly(r.Created), tagRange(r.Tags))
		lines = append(lines, mark+st.Render(lipgloss.Wrap(line, w-2, " ")))
	}
	if len(lines) == 0 {
		return dimStyle.Render("no releases")
	}
	return strings.Join(lines, "\n")
}

// tagRange shortens a release's game version tags to "1.20.0 – 1.22.7".
func tagRange(tags []string) string {
	switch len(tags) {
	case 0:
		return ""
	case 1:
		return tags[0]
	}
	lo, hi := tags[0], tags[0]
	for _, t := range tags {
		if vsver.Compare(t, lo) < 0 {
			lo = t
		}
		if vsver.Compare(t, hi) > 0 {
			hi = t
		}
	}
	return lo + " – " + hi
}

func section(title string, w int) string {
	rule := strings.Repeat("─", max(w-lipgloss.Width(title)-3, 0))
	return titleStyle.Render(title) + " " + lipgloss.NewStyle().Foreground(faint).Render(rule)
}

// renderDescription turns the mod page's HTML into styled terminal text.
func renderDescription(h string, width int) string {
	if strings.TrimSpace(h) == "" {
		return dimStyle.Render("no description")
	}
	md, err := htmltomarkdown.ConvertString(h)
	if err != nil {
		return plainText(h)
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(descriptionStyle()),
		glamour.WithWordWrap(width),
		glamour.WithRemoteImageNotLoadedNote(""),
	)
	if err != nil {
		return md
	}
	out, err := r.Render(md)
	if err != nil {
		return md
	}
	return strings.Trim(out, "\n")
}

// descriptionStyle is glamour's dark style without the markdown heading
// markers (mod pages are HTML, not markdown) or a left margin.
func descriptionStyle() ansi.StyleConfig {
	s := styles.DarkStyleConfig
	s.Document.Margin = nil
	for _, h := range []*ansi.StyleBlock{&s.H2, &s.H3, &s.H4, &s.H5, &s.H6} {
		h.Prefix = ""
	}
	return s
}

func (m *Model) detailKeys(k tea.KeyPressMsg) tea.Cmd {
	p := &m.detail
	switch k.String() {
	case "esc", "q", "backspace":
		m.mode = modeNone
		return nil
	case "space":
		if p.mod != nil && !m.installed.installedDBIDs()[p.mod.ModID] {
			m.browse.toggleQueue(listingOf(p.mod))
			m.buildDetail()
		}
		return nil
	case "i":
		return m.installQueue()
	}
	var cmd tea.Cmd
	p.scroll, cmd = p.scroll.Update(k)
	return cmd
}

// listingOf is enough of a mod list entry to queue mod.
func listingOf(mod *moddb.Mod) moddb.Listing {
	return moddb.Listing{ModID: mod.ModID, Name: mod.Name, Author: mod.Author, URLAlias: mod.URLAlias, Logo: mod.Logo, Side: mod.Side, Tags: mod.Tags, Downloads: mod.Downloads}
}
