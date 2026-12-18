// vsm — Vintage Story server manager.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Dissssy/vsservman/internal/config"
	"github.com/Dissssy/vsservman/internal/manager"
	"github.com/Dissssy/vsservman/internal/moddb"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := root().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	var cfgPath string
	var mgr *manager.Manager
	load := func(cmd *cobra.Command, _ []string) error {
		cfg, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		mgr = manager.New(cfg)
		return nil
	}

	defCfg := os.Getenv("VSM_CONFIG")
	if defCfg == "" {
		defCfg = "/etc/vsm/vsm.toml"
	}
	r := &cobra.Command{Use: "vsm", Short: "Vintage Story server manager", SilenceUsage: true, SilenceErrors: true}
	r.PersistentFlags().StringVarP(&cfgPath, "config", "c", defCfg, "config file ($VSM_CONFIG)")

	r.AddCommand(&cobra.Command{
		Use:   "init",
		Short: "Write an example config file",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := os.Stat(cfgPath); err == nil {
				return fmt.Errorf("%s already exists", cfgPath)
			}
			if err := os.MkdirAll(dirOf(cfgPath), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(cfgPath, []byte(config.Example), 0o644); err != nil {
				return err
			}
			fmt.Println("wrote", cfgPath, "- edit mods_dir and game_version before use")
			return nil
		},
	})

	var opts applyOpts
	var pre bool
	add := &cobra.Command{
		Use:     "add <mod>...",
		Short:   "Install mods by slug (carryon, carryon@1.14.3) or link",
		Args:    cobra.MinimumNArgs(1),
		PreRunE: load,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mgr.Add(cmd.Context(), args, pre)
			if err != nil {
				return err
			}
			return finish(mgr, p, opts)
		},
	}
	add.Flags().BoolVar(&pre, "pre", false, "allow prerelease (dev/pre/rc) versions of these mods")
	opts.bind(add)
	r.AddCommand(add)

	var rmOpts applyOpts
	rm := &cobra.Command{
		Use:     "remove <modid>...",
		Aliases: []string{"rm"},
		Short:   "Uninstall mods and any dependencies nothing else needs",
		Args:    cobra.MinimumNArgs(1),
		PreRunE: load,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := mgr.Remove(cmd.Context(), args)
			if err != nil {
				return err
			}
			return finish(mgr, p, rmOpts)
		},
	}
	rmOpts.bind(rm)
	r.AddCommand(rm)

	var upOpts applyOpts
	up := &cobra.Command{
		Use:     "update",
		Short:   "Update all mods to the newest release for the current game version",
		PreRunE: load,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := mgr.Update(cmd.Context())
			if err != nil {
				return err
			}
			return finish(mgr, p, upOpts)
		},
	}
	upOpts.bind(up)
	r.AddCommand(up)

	r.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed mods",
		PreRunE: load,
		RunE: func(cmd *cobra.Command, _ []string) error {
			l, err := mgr.Lock()
			if err != nil {
				return err
			}
			w := tab()
			fmt.Fprintln(w, "MOD\tVERSION\tSIDE\tWHY")
			for _, m := range l.Sorted() {
				why := "explicit"
				if !m.Explicit {
					why = "dep of " + strings.Join(m.RequiredBy, ", ")
				}
				if m.Pin != "" {
					why += " (pinned)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", m.ModID, m.Version, m.Side, why)
			}
			w.Flush()
			un, err := mgr.Unmanaged()
			if err != nil {
				return err
			}
			if len(un) > 0 {
				fmt.Println("\nnot managed by vsm:", strings.Join(un, ", "))
			}
			return nil
		},
	})

	r.AddCommand(&cobra.Command{
		Use:     "sync",
		Short:   "Re-install every locked mod into the Mods folder",
		PreRunE: load,
		RunE:    func(cmd *cobra.Command, _ []string) error { return mgr.Sync() },
	})

	r.AddCommand(&cobra.Command{
		Use:     "outdated",
		Short:   "Show mods with newer releases for the current game version",
		PreRunE: load,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rep, err := mgr.Check(cmd.Context(), mgr.Cfg.GameVersion)
			if err != nil {
				return err
			}
			printReport(rep, true)
			return nil
		},
	})

	r.AddCommand(&cobra.Command{
		Use:     "check [game-version|latest]",
		Short:   "Check whether every installed mod has a release for a game version",
		Args:    cobra.MaximumNArgs(1),
		PreRunE: load,
		RunE: func(cmd *cobra.Command, args []string) error {
			game := "latest"
			if len(args) == 1 {
				game = args[0]
			}
			if game == "latest" {
				g, err := mgr.DB.LatestStableGame(cmd.Context())
				if err != nil {
					return err
				}
				game = g
			}
			rep, err := mgr.Check(cmd.Context(), game)
			if err != nil {
				return err
			}
			printReport(rep, false)
			return nil
		},
	})
	return r
}

type applyOpts struct{ dryRun, yes bool }

func (o *applyOpts) bind(c *cobra.Command) {
	c.Flags().BoolVarP(&o.dryRun, "dry-run", "n", false, "show the plan without changing anything")
	c.Flags().BoolVarP(&o.yes, "yes", "y", false, "don't ask for confirmation")
}

func finish(mgr *manager.Manager, p *manager.Plan, o applyOpts) error {
	printPlan(p)
	if p.Empty() || o.dryRun {
		return nil
	}
	if !o.yes && !confirm("apply these changes?") {
		return errors.New("aborted")
	}
	if err := mgr.Apply(p); err != nil {
		return err
	}
	fmt.Println("done.")
	return nil
}

func printPlan(p *manager.Plan) {
	for _, w := range p.Warnings {
		fmt.Println("warning:", w)
	}
	if p.Empty() {
		fmt.Println("nothing to do.")
		return
	}
	w := tab()
	for _, c := range p.Changes {
		why := "dependency"
		if c.Explicit {
			why = "explicit"
		}
		switch c.Kind {
		case manager.Added:
			fmt.Fprintf(w, "  + %s\t%s\t(%s)\n", c.ModID, c.To, why)
		case manager.Removed:
			fmt.Fprintf(w, "  - %s\t%s\t\n", c.ModID, c.From)
		case manager.Upgraded, manager.Downgraded:
			fmt.Fprintf(w, "  ~ %s\t%s -> %s\t(%s)\n", c.ModID, c.From, c.To, c.Kind)
		case manager.Reason:
			fmt.Fprintf(w, "  = %s\t%s\t(now %s)\n", c.ModID, c.To, why)
		}
	}
	w.Flush()
}

func printReport(rep *manager.Report, onlyOutdated bool) {
	w := tab()
	fmt.Fprintf(w, "game %s\n\nMOD\tINSTALLED\tAVAILABLE\tSTATUS\n", rep.Game)
	n := 0
	for _, s := range rep.Statuses {
		if onlyOutdated && (s.Available == "" || s.Available == s.Installed) && s.Newer == "" {
			continue
		}
		n++
		status := s.Level.String()
		switch {
		case s.Note != "":
			status = s.Note
		case s.Level == moddb.Prerelease && s.Available == "":
			status = "only a prerelease exists"
		case s.Level == moddb.None:
			status = "no release for this version"
		}
		if s.Newer != "" {
			status += fmt.Sprintf(" (prerelease %s available)", s.Newer)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.ModID, s.Installed, dash(s.Available), status)
	}
	w.Flush()
	if onlyOutdated && n == 0 {
		fmt.Println("everything is up to date.")
	}
	if !onlyOutdated {
		if rep.Ready {
			fmt.Printf("\nall mods have a release for %s.\n", rep.Game)
		} else {
			fmt.Printf("\nsome mods have no acceptable release for %s.\n", rep.Game)
		}
	}
}

func confirm(q string) bool {
	fmt.Print(q + " [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), "y")
}

func tab() *tabwriter.Writer { return tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0) }

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func dirOf(p string) string {
	if i := strings.LastIndex(p, "/"); i > 0 {
		return p[:i]
	}
	return "."
}
