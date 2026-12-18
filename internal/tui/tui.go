// Package tui is vsm's interactive interface: configuration on first run,
// then the installed mods with add, remove, update, sync and game-version
// checks. It drives the same manager as the CLI.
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

type mode int

const (
	modeMods   mode = iota // the installed mods table
	modeForm               // a huh form (setup, add, check)
	modePlan               // reviewing a plan before applying it
	modeReport             // result of checking a game version
)

// Model is the root Bubble Tea model. Screens are modes of it rather than
// separate models, since they all share the manager, the busy state and the
// status line.
type Model struct {
	cfgPath       string
	mgr           *manager.Manager // nil until a valid config is saved
	width, height int
	mode          mode

	// modeForm
	form     *huh.Form
	onSubmit func() tea.Cmd
	onAbort  func() tea.Cmd

	mods   modsView
	plan   *manager.Plan   // modePlan
	report *manager.Report // modeReport
	scroll viewport.Model  // modePlan and modeReport content

	// A long-running operation; keys other than esc/ctrl+c are ignored.
	busy   string
	cancel context.CancelFunc // nil if the operation can't be cancelled
	spin   spinner.Model

	notice string
	err    error
}

// New builds the model for cfgPath. Only an unreadable config is an error.
func New(cfgPath string) (*Model, error) {
	m := &Model{
		cfgPath: cfgPath,
		mods:    newModsView(),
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
			m.mgr = manager.New(cfg)
		}
	}
	return m, nil
}

func (m *Model) Init() tea.Cmd {
	if m.mode == modeForm {
		return m.form.Init()
	}
	return m.refresh()
}

// ---- messages from background work ----------------------------------------

type planMsg struct {
	plan *manager.Plan
	err  error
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

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.mods.resize(msg.Width, m.bodyHeight())
		m.scroll.SetWidth(msg.Width)
		m.scroll.SetHeight(m.bodyHeight())

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			m.finish()
			return m, tea.Quit
		}
		if m.busy != "" {
			if msg.String() == "esc" && m.cancel != nil {
				m.cancel()
			}
			return m, nil
		}

	case spinner.TickMsg:
		if m.busy == "" && !m.mods.checking {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case statusMsg:
		m.mods.setStatus(msg)
		return m, nil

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
			m.plan = msg.plan
			m.mode = modePlan
			m.scroll.SetContent(renderPlan(msg.plan))
			m.scroll.GotoTop()
		}
		return m, nil

	case reportMsg:
		m.finish()
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.report = msg.report
		m.mode = modeReport
		m.scroll.SetContent(renderReport(msg.report))
		m.scroll.GotoTop()
		return m, nil

	case doneMsg:
		m.finish()
		m.mode, m.plan = modeMods, nil
		m.notice, m.err = msg.notice, msg.err
		return m, m.refresh()
	}

	switch m.mode {
	case modeForm:
		return m.updateForm(msg)
	case modePlan:
		return m.updatePlan(msg)
	case modeReport:
		return m.updateReport(msg)
	default:
		return m.updateMods(msg)
	}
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

func (m *Model) updateForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	f, cmd := m.form.Update(msg)
	m.form = f.(*huh.Form)
	switch m.form.State {
	case huh.StateCompleted:
		m.mode = modeMods
		return m, tea.Batch(cmd, m.onSubmit())
	case huh.StateAborted:
		m.mode = modeMods
		if m.onAbort != nil {
			return m, m.onAbort()
		}
		return m, nil
	}
	return m, cmd
}

// ---- plan and report -------------------------------------------------------

func (m *Model) updatePlan(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "y", "enter":
			p, mgr := m.plan, m.mgr
			n := len(p.Changes)
			return m, m.start("applying changes", false, func(context.Context) tea.Msg {
				if err := mgr.Apply(p); err != nil {
					return doneMsg{err: err}
				}
				return doneMsg{notice: plural(n, "change") + " applied"}
			})
		case "n", "esc", "q":
			m.mode, m.plan = modeMods, nil
			m.notice = "plan discarded"
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.scroll, cmd = m.scroll.Update(msg)
	return m, cmd
}

func (m *Model) updateReport(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc", "q", "enter":
			m.mode, m.report = modeMods, nil
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.scroll, cmd = m.scroll.Update(msg)
	return m, cmd
}

// ---- view ------------------------------------------------------------------

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	okStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	noticeStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("14"))
)

// Lines around the body: header, blank, unmanaged, status, help.
const chromeLines = 5

func (m *Model) bodyHeight() int { return max(m.height-chromeLines, 3) }

func (m *Model) View() tea.View {
	var body string
	switch m.mode {
	case modeForm:
		body = m.form.View()
	case modePlan, modeReport:
		body = m.scroll.View()
	default:
		body = m.mods.view()
	}
	// Pad the body so the status and help lines sit at the bottom.
	if pad := m.height - chromeLines - lipgloss.Height(body); pad > 0 {
		body += strings.Repeat("\n", pad)
	}
	content := m.header() + "\n\n" + body + "\n" + m.statusLine() + "\n" + dimStyle.Render(m.help())

	v := tea.NewView(content)
	v.AltScreen = true
	v.WindowTitle = "vsm"
	return v
}

func (m *Model) header() string {
	h := titleStyle.Render("vsm")
	if m.mgr == nil {
		return h + dimStyle.Render("  setup · "+m.cfgPath)
	}
	game := m.mods.game
	if game == "" {
		game = "?"
	}
	return h + dimStyle.Render("  game "+game+" · "+m.mgr.Cfg.ModsDir)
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
	case m.mode == modeMods && m.mods.checking:
		return m.spin.View() + dimStyle.Render(" checking the server and the mod db…")
	case m.mode == modeMods && m.mods.checkErr != nil:
		return warnStyle.Render("couldn't check for updates: " + m.mods.checkErr.Error())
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
	}
	return "a add · d remove · u update all · s sync · r refresh · g check game version · c config · q quit"
}
