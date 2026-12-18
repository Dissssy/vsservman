package tui

import "strings"

// cardList is a vertically scrolling list of equally tall cards. It only
// tracks positions; pages supply the cards.
type cardList struct {
	n      int // number of cards
	cursor int
	offset int // first visible card
}

// cardHeight is the height of one card, border included.
const cardHeight = 7

// perPage is how many cards fit in height lines, keeping one for the
// scroll hint.
func perPage(height int) int { return max((height-1)/cardHeight, 1) }

func (l *cardList) setLen(n int) {
	l.n = n
	l.cursor = min(l.cursor, max(n-1, 0))
}

func (l *cardList) move(delta, height int) {
	if l.n == 0 {
		return
	}
	l.cursor = min(max(l.cursor+delta, 0), l.n-1)
	l.follow(height)
}

func (l *cardList) top() { l.cursor, l.offset = 0, 0 }

// follow scrolls so the cursor is visible in height lines.
func (l *cardList) follow(height int) {
	vis := perPage(height)
	if l.cursor < l.offset {
		l.offset = l.cursor
	}
	if l.cursor >= l.offset+vis {
		l.offset = l.cursor - vis + 1
	}
	l.offset = min(max(l.offset, 0), max(l.n-vis, 0))
}

// visible is the range of cards shown in height lines.
func (l *cardList) visible(height int) (from, to int) {
	vis := perPage(height)
	return l.offset, min(l.offset+vis, l.n)
}

// at returns the card at line y of the list, if any.
func (l *cardList) at(y, height int) (int, bool) {
	if y < 0 || y >= height {
		return 0, false
	}
	i := l.offset + y/cardHeight
	return i, i < l.n && y/cardHeight < perPage(height)
}

// view renders the visible cards with card(i, selected).
func (l *cardList) view(height int, card func(i int, selected bool) string) string {
	from, to := l.visible(height)
	var parts []string
	for i := from; i < to; i++ {
		parts = append(parts, card(i, i == l.cursor))
	}
	out := strings.Join(parts, "\n")
	if l.n > to-from {
		// A scroll position hint in place of a scrollbar.
		out += "\n" + dimStyle.Render(strings.Repeat(" ", 2)+scrollHint(l.cursor+1, l.n))
	}
	return out
}

func scrollHint(pos, n int) string {
	return "▲▼ " + itoa(pos) + " of " + itoa(n)
}
