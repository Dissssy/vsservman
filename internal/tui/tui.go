// Package tui is vsm's interactive interface: configuration on first run,
// then panels for the installed mods and a mod DB browser. It drives the
// same manager as the CLI.
package tui

import (
	"context"
	"errors"
	"os"
	"strings"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Dissssy/vsservman/internal/config"
	"github.com/Dissssy/vsservman/internal/manager"
)

// Run starts the TUI on the config at cfgPath. A missing or incomplete
// config opens the setup form first.
func Run(cfgPath string) error {
	m, err := New(cfgPath)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(m).Run()
	return err
}

// page is a tab: what the body shows when no overlay is open.
type page int

const (
	pageInstalled page = iota
	pageBrowse
)

var pageNames = []string{"Installed", "Browse"}

// mode is an overlay that takes over the body.
type mode int

const (
	modeNone   mode = iota // the current page
	modeForm               // a huh form (setup, add, check)
	modePlan               // reviewing a plan before applying it
	modeReport             // result of checking a game version
	modeDetail             // a mod's page
)

// Model is the root Bubble Tea model. Pages and overlays share the
// manager, the image cache, the busy state and the status line.
type Model struct {
	cfgPath       string
	mgr           *manager.Manager // nil until a valid config is saved
	width, height int
	page          page
	mode          mode

	// modeForm
	form     *huh.Form
	onSubmit func() tea.Cmd
	onAbort  func() tea.Cmd

	installed installedPage
	browse    browsePage
	detail    detailPage
	images    *images

	plan            *manager.Plan   // modePlan
	planClearsQueue bool            // applying plan installs the browse queue
	report          *manager.Report // modeReport
	scroll          viewport.Model  // modePlan and modeReport content

	// A long-running operation; keys other than esc/ctrl+c are ignored.
	busy   string
	cancel context.CancelFunc // nil if the operation can't be cancelled
	spin   spinner.Model

	notice string
	err    error

	tabs [][2]int // x ranges of the tabs on the tab line, for clicks

	// gameVer is the server's game version, as last read from Pelican;
	// empty until then.
	gameVer string
}

// New builds the model for cfgPath. Only an unreadable config is an error.
func New(cfgPath string) (*Model, error) {
	m := &Model{
		cfgPath: cfgPath,
		browse:  newBrowsePage(),
		images:  newImages(),
		scroll:  viewport.New(),
		spin:    spinner.New(spinner.WithSpinner(spinner.Dot)),
	}
	cfg, err := config.Read(cfgPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		m.openSetup(cfg)
	case err != nil:
		return nil, err
	default:
		if err := cfg.Validate(); err != nil {
			m.err = err
			m.openSetup(cfg)
		} else {
			m.setManager(manager.New(cfg))
		}
	}
	return m, nil
}

func (m *Model) setManager(mgr *manager.Manager) {
	m.mgr = mgr
	m.images.db = mgr.DB
}

// game is the server's game version, which mods are chosen for, or "" if
// it hasn't been read yet.
func (m *Model) game() string { return m.gameVer }

func (m *Model) Init() tea.Cmd {
	if m.mode == modeForm {
		return m.form.Init()
	}
	return m.refresh()
}

// ---- messages from background work ----------------------------------------

type planMsg struct {
	plan        *manager.Plan
	err         error
	clearsQueue bool // the plan installs the browse queue
}

type reportMsg struct {
	report *manager.Report
	err    error
}

// doneMsg ends an operation that changed the Mods folder.
type doneMsg struct {
	notice string
	err    error
}

// start runs fn in the background, showing label with a spinner until its
// message arrives. If cancellable, esc cancels fn's context.
func (m *Model) start(label string, cancellable bool, fn func(ctx context.Context) tea.Msg) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.notice, m.err = label, "", nil
	if cancellable {
		m.cancel = cancel
	}
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		defer cancel()
		return fn(ctx)
	})
}

func (m *Model) finish() {
	if m.cancel != nil {
		m.cancel()
	}
	m.busy, m.cancel = "", nil
}

// Update handles msg, then starts downloading any image that came into view.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	return m, tea.Batch(cmd, m.images.fetch(m.visibleImages()))
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		if m.mode == modeDetail {
			m.buildDetail()
		}
		return nil

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.finish()
			return tea.Quit
		}
		if m.busy != "" {
			if msg.String() == "esc" && m.cancel != nil {
				m.cancel()
			}
			return nil
		}

	case spinner.TickMsg:
		if m.busy == "" && !m.installed.checking && !m.browse.loading {
			return nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return cmd

	case imageMsg:
		m.images.set(msg)
		if m.mode == modeDetail {
			m.buildDetail()
		}
		return nil

	case statusMsg:
		if msg.gen == m.installed.gen && msg.err == nil {
			m.gameVer = msg.report.Game
		}
		m.installed.setStatus(msg)
		return nil

	case browseMsg:
		if msg.gen == m.browse.gen && msg.game != "" {
			m.gameVer = msg.game
		}
		m.browse.setMods(msg)
		return nil

	case detailMsg:
		m.finish()
		if msg.id != m.detail.id || m.mode != modeDetail {
			return nil
		}
		if msg.err != nil {
			m.mode, m.err = modeNone, msg.err
			return nil
		}
		m.detail.mod = msg.mod
		m.buildDetail()
		return nil

	case planMsg:
		m.finish()
		switch {
		case msg.err != nil:
			m.err = msg.err
		case msg.plan.Empty():
			m.notice = "nothing to do"
			if len(msg.plan.Warnings) > 0 {
				m.notice += " (warning: " + strings.Join(msg.plan.Warnings, "; ") + ")"
			}
		default:
			m.plan, m.planClearsQueue = msg.plan, msg.clearsQueue
			m.mode = modePlan
			m.scroll.SetContent(renderPlan(msg.plan))
			m.scroll.GotoTop()
		}
		return nil

	case reportMsg:
		m.finish()
		if msg.err != nil {
			m.err = msg.err
			return nil
		}
		m.report = msg.report
		m.mode = modeReport
		m.scroll.SetContent(renderReport(msg.report))
		m.scroll.GotoTop()
		return nil

	case doneMsg:
		m.finish()
		if msg.err == nil && m.planClearsQueue {
			m.browse.queue = nil
		}
		m.mode, m.plan, m.planClearsQueue = modeNone, nil, false
		m.notice, m.err = msg.notice, msg.err
		return m.refresh()
	}

	switch m.mode {
	case modeForm:
		return m.updateForm(msg)
	case modePlan:
		return m.updatePlan(msg)
	case modeReport:
		return m.updateReport(msg)
	case modeDetail:
		return m.updateDetail(msg)
	}
	return m.updatePage(msg)
}

// ---- layout ----------------------------------------------------------------

// Lines around the body: title and tabs above, status and help below.
const (
	bodyTop     = 2
	chromeLines = 4
)

// inspectorWidth is the width of the side panel, shown when there is room.
const inspectorWidth = 46

func (m *Model) bodyHeight() int { return max(m.height-chromeLines, 3) }

func (m *Model) hasInspector() bool { return m.width >= 110 }

// listWidth is the width of the card list.
func (m *Model) listWidth() int {
	if m.hasInspector() {
		return m.width - inspectorWidth - 1
	}
	return m.width
}

// pageHeader is the text between the tabs and the cards.
func (m *Model) pageHeader() string {
	if m.page == pageBrowse {
		return m.browse.header(m.game())
	}
	return m.installed.header()
}

// listTop is the screen line the cards start on, and listHeight how many
// lines they get.
func (m *Model) listTop() int    { return bodyTop + lipgloss.Height(m.pageHeader()) + 1 }
func (m *Model) listHeight() int { return max(m.height-chromeLines-(m.listTop()-bodyTop), cardHeight) }

func (m *Model) layout() {
	m.scroll.SetWidth(m.width)
	m.scroll.SetHeight(m.bodyHeight())
	m.detail.scroll.SetWidth(m.width)
	m.detail.scroll.SetHeight(m.bodyHeight())
	m.browse.search.SetWidth(max(m.listWidth()-4, 10))
	m.currentList().follow(m.listHeight())
}

func (m *Model) currentList() *cardList {
	if m.page == pageBrowse {
		return &m.browse.list
	}
	return &m.installed.list
}

func (m *Model) currentCard(i int) modCard {
	if m.page == pageBrowse {
		return m.browseCard(i)
	}
	return m.installed.card(i)
}

func (m *Model) switchPage(p page) tea.Cmd {
	m.page = p
	m.layout()
	if p == pageBrowse && !m.browse.loaded && !m.browse.loading && m.mgr != nil {
		return m.loadBrowse()
	}
	return nil
}

// visibleImages are the images on screen, so they can be fetched.
func (m *Model) visibleImages() []string {
	if m.mgr == nil {
		return nil
	}
	switch m.mode {
	case modeDetail:
		return m.detail.imageURLs()
	case modeNone:
		l := m.currentList()
		from, to := l.visible(m.listHeight())
		var urls []string
		for i := from; i < to; i++ {
			urls = append(urls, m.currentCard(i).Logo)
		}
		return urls
	}
	return nil
}

// ---- pages -----------------------------------------------------------------

func (m *Model) updatePage(msg tea.Msg) tea.Cmd {
	if m.mgr == nil {
		// Setup was saved but failed; only quitting makes sense.
		if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "q" {
			return tea.Quit
		}
		return nil
	}
	list, h := m.currentList(), m.listHeight()
	switch msg := msg.(type) {
	case tea.MouseWheelMsg:
		switch msg.Button {
		case tea.MouseWheelUp:
			list.move(-1, h)
		case tea.MouseWheelDown:
			list.move(1, h)
		}
		return nil
	case tea.MouseClickMsg:
		return m.click(msg.Mouse())
	case tea.PasteMsg:
		if m.page == pageBrowse {
			m.browse.search.Focus()
			var cmd tea.Cmd
			m.browse.search, cmd = m.browse.search.Update(msg)
			m.browse.apply()
			return cmd
		}
		return nil
	case tea.KeyPressMsg:
		if m.page == pageBrowse && m.browse.search.Focused() {
			return m.searchKeys(msg)
		}
		switch msg.String() {
		case "q":
			return tea.Quit
		case "tab", "right", "l":
			return m.switchPage((m.page + 1) % page(len(pageNames)))
		case "shift+tab", "left", "h":
			return m.switchPage((m.page + page(len(pageNames)) - 1) % page(len(pageNames)))
		case "1":
			return m.switchPage(pageInstalled)
		case "2":
			return m.switchPage(pageBrowse)
		case "up", "k":
			list.move(-1, h)
			return nil
		case "down", "j":
			list.move(1, h)
			return nil
		case "pgup":
			list.move(-perPage(h), h)
			return nil
		case "pgdown":
			list.move(perPage(h), h)
			return nil
		case "home", "g":
			if msg.String() == "home" {
				list.move(-list.n, h)
				return nil
			}
			return m.openCheck()
		case "end", "G":
			list.move(list.n, h)
			return nil
		case "c":
			m.notice, m.err = "", nil
			return m.openSetup(m.mgr.Cfg)
		}
		if m.page == pageBrowse {
			return m.browseKeys(msg)
		}
		return m.installedKeys(msg)
	}
	return nil
}

// click selects a card, or opens it if it is already selected, or switches
// tabs.
func (m *Model) click(ms tea.Mouse) tea.Cmd {
	if ms.Button != tea.MouseLeft {
		return nil
	}
	if ms.Y == 1 {
		for i, r := range m.tabs {
			if ms.X >= r[0] && ms.X < r[1] {
				return m.switchPage(page(i))
			}
		}
		return nil
	}
	if ms.X >= m.listWidth() {
		return nil
	}
	list := m.currentList()
	i, ok := list.at(ms.Y-m.listTop(), m.listHeight())
	if !ok {
		return nil
	}
	if i != list.cursor {
		list.cursor = i
		return nil
	}
	if m.page == pageBrowse {
		return m.browseKeys(tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	return m.installedKeys(tea.KeyPressMsg{Code: tea.KeyEnter})
}

// ---- forms -----------------------------------------------------------------

// openForm shows f; onSubmit runs when it is completed and onAbort (may be
// nil) when esc leaves it.
func (m *Model) openForm(f *huh.Form, onSubmit, onAbort func() tea.Cmd) tea.Cmd {
	keys := huh.NewDefaultKeyMap()
	keys.Quit.SetKeys("esc")
	keys.Quit.SetHelp("esc", "cancel")
	m.form = f.WithKeyMap(keys).WithShowHelp(true)
	m.onSubmit, m.onAbort = onSubmit, onAbort
	m.mode = modeForm
	return m.form.Init()
}

func (m *Model) updateForm(msg tea.Msg) tea.Cmd {
	f, cmd := m.form.Update(msg)
	m.form = f.(*huh.Form)
	switch m.form.State {
	case huh.StateCompleted:
		m.mode = modeNone
		return tea.Batch(cmd, m.onSubmit())
	case huh.StateAborted:
		m.mode = modeNone
		if m.onAbort != nil {
			return m.onAbort()
		}
		return nil
	}
	return cmd
}

// ---- overlays --------------------------------------------------------------

func (m *Model) updatePlan(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "y", "enter":
			p, mgr := m.plan, m.mgr
			n := len(p.Changes)
			return m.start("applying changes", false, func(context.Context) tea.Msg {
				if err := mgr.Apply(p); err != nil {
					return doneMsg{err: err}
				}
				return doneMsg{notice: plural(n, "change") + " applied"}
			})
		case "n", "esc", "q":
			m.mode, m.plan, m.planClearsQueue = modeNone, nil, false
			m.notice = "plan discarded"
			return nil
		}
	}
	var cmd tea.Cmd
	m.scroll, cmd = m.scroll.Update(msg)
	return cmd
}

func (m *Model) updateReport(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc", "q", "enter":
			m.mode, m.report = modeNone, nil
			return nil
		}
	}
	var cmd tea.Cmd
	m.scroll, cmd = m.scroll.Update(msg)
	return cmd
}

func (m *Model) updateDetail(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		return m.detailKeys(k)
	}
	if w, ok := msg.(tea.MouseWheelMsg); ok {
		switch w.Button {
		case tea.MouseWheelUp:
			m.detail.scroll.ScrollUp(3)
		case tea.MouseWheelDown:
			m.detail.scroll.ScrollDown(3)
		}
		return nil
	}
	var cmd tea.Cmd
	m.detail.scroll, cmd = m.detail.scroll.Update(msg)
	return cmd
}

// ---- view ------------------------------------------------------------------

func (m *Model) View() tea.View {
	var body string
	switch m.mode {
	case modeForm:
		body = m.form.View()
	case modePlan, modeReport:
		body = panelStyle.Width(m.width).Height(m.bodyHeight()).Render(m.scroll.View())
	case modeDetail:
		if m.detail.mod == nil {
			body = dimStyle.Render("loading…")
		} else {
			body = m.detail.scroll.View()
		}
	default:
		body = m.pageView()
	}
	body = fitLines(body, m.bodyHeight(), m.width)
	content := m.titleLine() + "\n" + m.tabLine() + "\n" + body + "\n" + m.statusLine() + "\n" + dimStyle.Render(ansi.Truncate(m.help(), m.width, "…"))

	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "vsm"
	return v
}

// fitLines pads or cuts s to exactly n lines no wider than w.
func fitLines(s string, n, w int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	if w > 0 {
		for i, l := range lines {
			if lipgloss.Width(l) > w {
				lines[i] = ansi.Truncate(l, w, "")
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) pageView() string {
	if m.mgr == nil || m.installed.lock == nil {
		return ""
	}
	lw := m.listWidth()
	list := m.currentList()
	var cards string
	switch {
	case list.n > 0:
		cards = list.view(m.listHeight(), func(i int, sel bool) string {
			return m.renderCard(m.currentCard(i), lw, sel)
		})
	case m.page == pageInstalled:
		cards = dimStyle.Render("No mods installed yet. Press tab to browse the mod DB, or a to jump there.")
	case m.browse.loaded:
		cards = dimStyle.Render("No mods match.")
	}
	left := fitLines(m.pageHeader()+"\n\n"+cards, m.bodyHeight(), lw)
	if !m.hasInspector() {
		return left
	}
	left = lipgloss.NewStyle().Width(lw).Render(left)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, " ", m.inspector())
}

// inspector is the side panel: more about the selected mod.
func (m *Model) inspector() string {
	style := panelStyle.Width(inspectorWidth).Height(m.bodyHeight())
	list := m.currentList()
	if list.n == 0 {
		return style.Render(dimStyle.Render("nothing selected"))
	}
	c := m.currentCard(list.cursor)
	inner := inspectorWidth - 4
	lines := []string{
		m.images.view(c.Logo, inner, m.images.rows(c.Logo, inner, 14)),
		"",
		titleStyle.Render(ansi.Truncate(c.Title, inner, "…")),
	}
	if c.Author != "" {
		lines = append(lines, dimStyle.Render("by ")+c.Author)
	}
	if len(c.Badges) > 0 {
		lines = append(lines, strings.Join(c.Badges, " "))
	}
	lines = append(lines, "", lipgloss.Wrap(c.Info, inner, " "))
	for _, e := range c.Extra {
		lines = append(lines, lipgloss.Wrap(e, inner, " /"))
	}
	if f := cardFooter(c); f != "" {
		lines = append(lines, dimStyle.Render(lipgloss.Wrap(f, inner, " ")))
	}
	body := strings.Join(lines, "\n")
	room := m.bodyHeight() - 2 - lipgloss.Height(body) - 1
	if room > 0 && c.Summary != "" {
		body += "\n\n" + strings.Join(wrapLines(c.Summary, inner, room), "\n")
	}
	return style.Render(fitLines(body, m.bodyHeight()-2, inner))
}

func (m *Model) titleLine() string {
	left := logoStyle.Render("◆ vsm") + dimStyle.Render("  Vintage Story server manager")
	right := ""
	if m.mgr == nil {
		right = "setup · " + m.cfgPath
	} else {
		game := m.game()
		if game == "" {
			game = "?"
		}
		right = "game " + boldStyle.Render(game) + dimStyle.Render(" · "+m.mgr.Cfg.ModsDir)
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 1 {
		return ansi.Truncate(left+"  "+right, m.width, "…")
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *Model) tabLine() string {
	if m.mgr == nil {
		return ""
	}
	labels := []string{
		pageNames[pageInstalled] + " " + itoa(len(m.installed.mods)),
		pageNames[pageBrowse],
	}
	if n := len(m.browse.queue); n > 0 {
		labels[pageBrowse] += " · " + itoa(n) + " queued"
	}
	var b strings.Builder
	m.tabs = m.tabs[:0]
	x := 0
	for i, l := range labels {
		st := tabStyle
		if page(i) == m.page && m.mode == modeNone {
			st = tabActive
		}
		s := st.Render(l)
		m.tabs = append(m.tabs, [2]int{x, x + lipgloss.Width(s)})
		x += lipgloss.Width(s) + 1
		b.WriteString(s + " ")
	}
	if m.mode == modeDetail && m.detail.mod != nil {
		b.WriteString(dimStyle.Render("› ") + titleStyle.Render(m.detail.mod.Name))
	}
	return b.String()
}

func (m *Model) statusLine() string {
	switch {
	case m.busy != "":
		s := m.spin.View() + " " + m.busy + "…"
		if m.cancel != nil {
			s += dimStyle.Render("  (esc to cancel)")
		}
		return s
	case m.err != nil:
		return errStyle.Render("error: " + m.err.Error())
	case m.notice != "":
		return noticeStyle.Render(m.notice)
	case m.mode == modeNone && m.page == pageInstalled && m.installed.checking:
		return m.spin.View() + dimStyle.Render(" checking the server and the mod db…")
	case m.mode == modeNone && m.page == pageInstalled && m.installed.checkErr != nil:
		return warnStyle.Render("couldn't check for updates: " + m.installed.checkErr.Error())
	case m.mode == modeNone && m.page == pageBrowse && m.browse.loading:
		return m.spin.View() + dimStyle.Render(" loading the mod list…")
	}
	return ""
}

func (m *Model) help() string {
	switch {
	case m.busy != "":
		return "ctrl+c quit"
	case m.mode == modeForm:
		return "" // the form shows its own help
	case m.mode == modePlan:
		return "y apply · n discard · ↑/↓ scroll"
	case m.mode == modeReport:
		return "esc back · ↑/↓ scroll"
	case m.mode == modeDetail:
		return "esc back · ↑/↓ scroll · space queue · i install queued"
	case m.page == pageBrowse && m.browse.search.Focused():
		return "type to search · enter done · esc clear"
	case m.page == pageBrowse:
		return "/ search · enter details · space queue · i install queued · x clear queue · v all versions · o sort · + add by ref · tab installed · q quit"
	}
	return "enter details · d remove · u update all · s sync · r refresh · g check game version · a browse · c config · q quit"
}
