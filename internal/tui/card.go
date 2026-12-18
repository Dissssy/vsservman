package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/net/html"
)

// modCard is what the card list and the inspector show for one mod,
// whether it comes from the lock, the mod list or a mod's page.
type modCard struct {
	DBID      int // mod DB id; 0 for mods not from it
	Title     string
	Author    string
	Summary   string
	Logo      string // URL
	Side      string
	Tags      []string
	Downloads int
	Badges    []string // rendered
	Info      string   // rendered, e.g. installed and available versions
	Extra     []string // rendered lines only the inspector shows
}

// Logo sizes in cells. Half blocks make pixels square, so a card logo is
// 20×10 pixels.
const (
	cardLogoCols, cardLogoRows = 20, cardHeight - 2
)

func (m *Model) renderCard(c modCard, width int, selected bool) string {
	border := faint
	if selected {
		border = accent
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).Width(width)
	inner := width - 2
	textW := max(inner-cardLogoCols-2, 10)

	title := boldStyle.Render(c.Title)
	if selected {
		title = titleStyle.Render(c.Title)
	}
	if c.Author != "" {
		title += dimStyle.Render(" by " + c.Author)
	}
	badges := strings.Join(c.Badges, " ")
	line1 := ansi.Truncate(title, max(textW-lipgloss.Width(badges)-1, 4), "…")
	if badges != "" {
		gap := textW - lipgloss.Width(line1) - lipgloss.Width(badges)
		line1 += strings.Repeat(" ", max(gap, 1)) + badges
	}

	summary := wrapLines(c.Summary, textW, 2)
	for len(summary) < 2 {
		summary = append(summary, "")
	}
	text := strings.Join([]string{
		ansi.Truncate(line1, textW, "…"),
		ansi.Truncate(c.Info, textW, "…"),
		summary[0],
		summary[1],
		ansi.Truncate(dimStyle.Render(cardFooter(c)), textW, "…"),
	}, "\n")
	logo := m.images.view(c.Logo, cardLogoCols, cardLogoRows)
	return box.Render(lipgloss.JoinHorizontal(lipgloss.Top, logo, "  ", text))
}

func cardFooter(c modCard) string {
	var parts []string
	if c.Downloads > 0 {
		parts = append(parts, "↓ "+humanCount(c.Downloads))
	}
	if c.Side != "" {
		parts = append(parts, c.Side+" side")
	}
	if tags := strings.Join(nonEmpty(c.Tags), ", "); tags != "" {
		parts = append(parts, tags)
	}
	return strings.Join(parts, " · ")
}

// wrapLines word-wraps s to width and keeps at most n lines, marking a cut
// with an ellipsis.
func wrapLines(s string, width, n int) []string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || width <= 0 {
		return nil
	}
	lines := strings.Split(lipgloss.Wrap(s, width, ""), "\n")
	if len(lines) > n {
		lines = lines[:n]
		lines[n-1] = ansi.Truncate(lines[n-1]+" …", width, "…")
	}
	return lines
}

// plainText reduces a mod page's HTML to its text, for summaries.
func plainText(h string) string {
	z := html.NewTokenizer(strings.NewReader(h))
	var b strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
		case html.TextToken:
			b.Write(z.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			// Block elements separate words; inline ones don't.
			name, _ := z.TagName()
			switch string(name) {
			case "p", "br", "div", "li", "ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "td", "th", "blockquote", "hr":
				b.WriteByte(' ')
			}
		}
	}
}

func humanCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return itoa(n)
}

func itoa(n int) string { return fmt.Sprint(n) }

func nonEmpty(ss []string) []string {
	var out []string
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}
