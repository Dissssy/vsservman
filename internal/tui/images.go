package tui

import (
	"context"
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Dissssy/vsservman/internal/moddb"
	"github.com/Dissssy/vsservman/internal/termimg"
)

// maxImageBytes bounds a logo or screenshot download; mod logos run to a
// few hundred KB.
const maxImageBytes = 8 << 20

// images downloads mod logos and screenshots on demand and keeps them, and
// their renderings at each size, for the session.
type images struct {
	db      *moddb.Client
	entries map[string]*imageEntry
	sem     chan struct{} // bounds concurrent downloads
}

type imageEntry struct {
	img      image.Image // nil while loading or after a failure
	failed   bool
	rendered map[[2]int]string
}

type imageMsg struct {
	url string
	img image.Image
	err error
}

func newImages() *images {
	return &images{entries: map[string]*imageEntry{}, sem: make(chan struct{}, 4)}
}

// fetch returns commands downloading the urls not seen before.
func (c *images) fetch(urls []string) tea.Cmd {
	if c.db == nil {
		return nil
	}
	var cmds []tea.Cmd
	for _, u := range urls {
		if u == "" || c.entries[u] != nil {
			continue
		}
		c.entries[u] = &imageEntry{rendered: map[[2]int]string{}}
		db, u := c.db, u
		cmds = append(cmds, func() tea.Msg {
			c.sem <- struct{}{}
			defer func() { <-c.sem }()
			b, err := db.Fetch(context.Background(), u, maxImageBytes)
			if err != nil {
				return imageMsg{url: u, err: err}
			}
			img, err := termimg.Decode(b)
			return imageMsg{url: u, img: img, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (c *images) set(msg imageMsg) {
	if e := c.entries[msg.url]; e != nil {
		e.img, e.failed = msg.img, msg.err != nil
	}
}

// view renders the image at url in cols×rows cells, or a placeholder of
// that size while it loads, if it failed, or if url is empty.
func (c *images) view(url string, cols, rows int) string {
	e := c.entries[url]
	if e == nil || e.img == nil {
		mark := "·"
		switch {
		case url == "":
			mark = "no logo"
		case e != nil && e.failed:
			mark = "✕"
		}
		return placeholder(mark, cols, rows)
	}
	key := [2]int{cols, rows}
	s, ok := e.rendered[key]
	if !ok {
		s = termimg.Render(e.img, cols, rows, imageBG)
		e.rendered[key] = s
	}
	return s
}

// rows is how many rows the image at url takes at cols wide, at most
// maxRows: its own aspect ratio once loaded, 16:9 until then.
func (c *images) rows(url string, cols, maxRows int) int {
	w, h := 16, 9
	if e := c.entries[url]; e != nil && e.img != nil {
		b := e.img.Bounds()
		w, h = max(b.Dx(), 1), b.Dy()
	}
	// Each row is two pixels.
	return min(max((cols*h+w)/(2*w), 1), maxRows)
}

func placeholder(mark string, cols, rows int) string {
	if cols <= 0 || rows <= 0 {
		return ""
	}
	st := lipgloss.NewStyle().Background(imageBG).Foreground(faint)
	if lipgloss.Width(mark) > cols {
		mark = ""
	}
	lines := make([]string, rows)
	for i := range lines {
		text := ""
		if i == rows/2 {
			text = mark
		}
		pad := cols - lipgloss.Width(text)
		lines[i] = st.Render(strings.Repeat(" ", pad/2) + text + strings.Repeat(" ", pad-pad/2))
	}
	return strings.Join(lines, "\n")
}
