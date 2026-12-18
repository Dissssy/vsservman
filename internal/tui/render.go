package tui

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"charm.land/lipgloss/v2"

	"github.com/Dissssy/vsservman/internal/manager"
)

// renderPlan lists what applying p would change, one colored line per mod.
func renderPlan(p *manager.Plan) string {
	var buf strings.Builder
	w := tabwriter.NewWriter(&buf, 0, 2, 2, ' ', 0)
	var styles []lipgloss.Style
	for _, c := range p.Changes {
		why := "dependency"
		if c.Explicit {
			why = "explicit"
		}
		switch c.Kind {
		case manager.Added:
			fmt.Fprintf(w, "+ %s\t%s\t%s\n", c.ModID, c.To, why)
			styles = append(styles, okStyle)
		case manager.Removed:
			fmt.Fprintf(w, "- %s\t%s\t\n", c.ModID, c.From)
			styles = append(styles, errStyle)
		case manager.Upgraded, manager.Downgraded:
			fmt.Fprintf(w, "~ %s\t%s → %s\t%s\n", c.ModID, c.From, c.To, c.Kind)
			styles = append(styles, warnStyle)
		case manager.Reason:
			fmt.Fprintf(w, "= %s\t%s\tnow %s\n", c.ModID, c.To, why)
			styles = append(styles, dimStyle)
		}
	}
	w.Flush()

	out := []string{titleStyle.Render("Apply these changes?"), ""}
	for i, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		out = append(out, "  "+styles[i].Render(line))
	}
	for _, warn := range p.Warnings {
		out = append(out, "", warnStyle.Render("warning: "+warn))
	}
	return strings.Join(out, "\n")
}

// renderReport shows, per installed mod, what exists for the report's game.
func renderReport(r *manager.Report) string {
	var buf strings.Builder
	w := tabwriter.NewWriter(&buf, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "MOD\tINSTALLED\tAVAILABLE\tSTATUS")
	for _, s := range r.Statuses {
		avail := s.Available
		if avail == "" {
			avail = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.ModID, s.Installed, avail, s.Describe())
	}
	w.Flush()

	summary := okStyle.Render("Every mod has a release for " + r.Game + ".")
	if !r.Ready {
		summary = errStyle.Render("Some mods have no acceptable release for " + r.Game + ".")
	}
	return titleStyle.Render("Game "+r.Game) + "\n\n" + buf.String() + "\n" + summary
}

// plural formats n with noun, adding an s unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
