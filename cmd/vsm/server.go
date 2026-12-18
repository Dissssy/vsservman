package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/spf13/cobra"

	"github.com/Dissssy/vsservman/internal/manager"
	"github.com/Dissssy/vsservman/internal/pelican"
)

// serverCmd is `vsm server`: the game server on Pelican.
func serverCmd(load func(*cobra.Command, []string) error, mgr **manager.Manager) *cobra.Command {
	s := &cobra.Command{
		Use:               "server",
		Short:             "Control the game server on Pelican",
		PersistentPreRunE: load,
	}
	p := func() *pelican.Client { return (*mgr).Pelican }

	s.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show the server's state, game version and image",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			info, err := p().Info(ctx)
			if err != nil {
				return err
			}
			res, err := p().Resources(ctx)
			if err != nil {
				return err
			}
			st, err := p().Startup(ctx)
			if err != nil {
				return err
			}
			w := tab()
			fmt.Fprintf(w, "server\t%s (%s)\n", info.Name, info.UUID)
			state := res.State
			if info.Status != "" {
				state += " (" + info.Status + ")"
			}
			fmt.Fprintf(w, "state\t%s\n", state)
			if res.State != "offline" {
				fmt.Fprintf(w, "uptime\t%s\n", time.Duration(res.Usage.UptimeMs)*time.Millisecond)
				fmt.Fprintf(w, "memory\t%s\n", humanize.IBytes(uint64(res.Usage.MemoryBytes)))
				fmt.Fprintf(w, "cpu\t%.0f%%\n", res.Usage.CPUAbsolute)
			}
			for _, env := range []string{manager.VarReleaseVersion, manager.VarFilesBranch} {
				if v := st.Var(env); v != nil {
					fmt.Fprintf(w, "%s\t%s\n", env, valueOr(v))
				}
			}
			fmt.Fprintf(w, "image\t%s\n", info.DockerImage)
			fmt.Fprintf(w, "backups\tlimit %d\n", info.Limits.Backups)
			return w.Flush()
		},
	})

	s.AddCommand(&cobra.Command{
		Use:   "start",
		Short: "Start the server and follow its console until it is up",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return powerAndWatch(cmd.Context(), p(), pelican.Start, untilUp())
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "restart",
		Short: "Restart the server and follow its console until it is up",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return powerAndWatch(cmd.Context(), p(), pelican.Restart, untilUp())
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "stop",
		Short: "Stop the server and follow its console until it is offline",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return powerAndWatch(cmd.Context(), p(), pelican.Stop, untilOffline)
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "kill",
		Short: "Kill the server process",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return p().Power(cmd.Context(), pelican.Kill)
		},
	})

	s.AddCommand(&cobra.Command{
		Use:   "console",
		Short: "Follow the console; lines typed are sent as commands",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			con, err := p().Console(ctx)
			if err != nil {
				return err
			}
			go func() {
				sc := bufio.NewScanner(os.Stdin)
				for sc.Scan() {
					if line := strings.TrimSpace(sc.Text()); line != "" {
						if err := p().Command(ctx, line); err != nil {
							fmt.Fprintln(os.Stderr, "error:", err)
						}
					}
				}
			}()
			for ev := range con.Events {
				printEvent(ev)
			}
			if errors.Is(con.Err(), context.Canceled) {
				return nil
			}
			return con.Err()
		},
	})

	s.AddCommand(&cobra.Command{
		Use:   "backups",
		Short: "List backups",
		RunE: func(cmd *cobra.Command, _ []string) error {
			bs, err := p().Backups(cmd.Context())
			if err != nil {
				return err
			}
			w := tab()
			fmt.Fprintln(w, "UUID\tNAME\tCREATED\tSIZE\tSTATE")
			for _, b := range bs {
				state := "ok"
				switch {
				case b.CompletedAt == nil:
					state = "in progress"
				case !b.Successful:
					state = "failed"
				case b.Locked:
					state = "ok, locked"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", b.UUID, b.Name, b.CreatedAt.Local().Format("2006-01-02 15:04"), humanize.IBytes(uint64(b.Bytes)), state)
			}
			return w.Flush()
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "backup [name]",
		Short: "Back up the server and wait for it to finish",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := "vsm " + time.Now().Format("2006-01-02 15:04")
			if len(args) == 1 {
				name = args[0]
			}
			b, err := p().CreateBackup(ctx, name)
			if err != nil {
				return err
			}
			fmt.Printf("backing up as %q…\n", b.Name)
			if b, err = p().WaitBackup(ctx, b.UUID); err != nil {
				return err
			}
			fmt.Printf("done: %s (%s)\n", b.UUID, humanize.IBytes(uint64(b.Bytes)))
			return nil
		},
	})

	var yes bool
	restore := &cobra.Command{
		Use:   "restore <backup-uuid>",
		Short: "Replace the server's files with a backup (the server must be stopped)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			b, err := p().Backup(ctx, args[0])
			if err != nil {
				return err
			}
			state, err := liveState(ctx, p())
			if err != nil {
				return err
			}
			if state != "offline" {
				return fmt.Errorf("the server is %s; stop it first", state)
			}
			if !yes && !confirm(fmt.Sprintf("delete every server file and restore %q from %s?", b.Name, b.CreatedAt.Local().Format("2006-01-02 15:04"))) {
				return errors.New("aborted")
			}
			if err := p().RestoreBackup(ctx, b.UUID, true); err != nil {
				return err
			}
			fmt.Println("restoring…")
			if err := p().WaitIdle(ctx); err != nil {
				return err
			}
			fmt.Println("restored. vsm's lock may no longer match the Mods folder; `vsm sync` reinstalls what the lock says.")
			return nil
		},
	}
	restore.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	s.AddCommand(restore)

	s.AddCommand(&cobra.Command{
		Use:   "vars",
		Short: "List the startup variables",
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := p().Startup(cmd.Context())
			if err != nil {
				return err
			}
			w := tab()
			fmt.Fprintln(w, "VARIABLE\tVALUE\tNAME")
			for _, v := range st.Variables {
				name := v.Name
				if !v.Editable {
					name += " (read-only)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", v.Env, valueOr(&v), name)
			}
			return w.Flush()
		},
	})
	s.AddCommand(&cobra.Command{
		Use:   "set <VARIABLE> <value>",
		Short: "Change a startup variable (RELEASE_VERSION applies at the next reinstall)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return p().SetVariable(cmd.Context(), args[0], args[1])
		},
	})

	s.AddCommand(&cobra.Command{
		Use:   "image [name|image]",
		Short: "Show the egg's Docker images, or switch to one",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := p().Startup(ctx)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				img, ok := st.Images[args[0]]
				if !ok {
					img = args[0]
				}
				return p().SetDockerImage(ctx, img)
			}
			info, err := p().Info(ctx)
			if err != nil {
				return err
			}
			names := make([]string, 0, len(st.Images))
			for n := range st.Images {
				names = append(names, n)
			}
			slices.Sort(names)
			w := tab()
			for _, n := range names {
				mark := " "
				if st.Images[n] == info.DockerImage {
					mark = "*"
				}
				fmt.Fprintf(w, "%s %s\t%s\n", mark, n, st.Images[n])
			}
			return w.Flush()
		},
	})

	var reYes bool
	reinstall := &cobra.Command{
		Use:   "reinstall",
		Short: "Rerun the egg's install script (downloads RELEASE_VERSION; data/ is kept)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if !reYes && !confirm("stop the server and reinstall it?") {
				return errors.New("aborted")
			}
			cctx, stop := context.WithCancel(ctx)
			defer stop()
			con, err := p().Console(cctx)
			if err != nil {
				return err
			}
			go func() {
				for ev := range con.Events {
					if ev.Event == pelican.EventInstallOutput {
						fmt.Println(ev.Arg())
					}
				}
			}()
			if err := p().Reinstall(ctx); err != nil {
				return err
			}
			if err := p().WaitIdle(ctx); err != nil {
				return err
			}
			fmt.Println("reinstalled.")
			return nil
		},
	}
	reinstall.Flags().BoolVarP(&reYes, "yes", "y", false, "don't ask for confirmation")
	s.AddCommand(reinstall)
	return s
}

// powerAndWatch sends signal and prints the console until done says the
// server got where it was going. The console is connected first, so
// nothing is missed.
func powerAndWatch(ctx context.Context, p *pelican.Client, signal string, done func(pelican.Event) (bool, error)) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	con, err := p.Console(ctx)
	if err != nil {
		return err
	}
	state, err := firstStatus(con)
	if err != nil {
		return err
	}
	switch {
	case signal == pelican.Start && state != "offline":
		return fmt.Errorf("the server is already %s", state)
	case signal == pelican.Stop && state == "offline":
		return errors.New("the server is already offline")
	}
	if err := p.Power(ctx, signal); err != nil {
		return err
	}
	for ev := range con.Events {
		printEvent(ev)
		if ok, err := done(ev); ok || err != nil {
			return err
		}
	}
	return con.Err()
}

// liveState asks the node for the server's state.
func liveState(ctx context.Context, p *pelican.Client) (string, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	con, err := p.Console(ctx)
	if err != nil {
		return "", err
	}
	return firstStatus(con)
}

// firstStatus reads con up to the node's first status event, which it
// sends right after accepting the token. (The panel's Resources can be 20
// seconds stale.)
func firstStatus(con *pelican.Console) (string, error) {
	for ev := range con.Events {
		if ev.Event == pelican.EventStatus {
			return ev.Arg(), nil
		}
	}
	return "", con.Err()
}

// untilUp waits for the egg's done line. Going offline after starting is a
// failed start; an earlier "offline" is just the state before the signal.
func untilUp() func(pelican.Event) (bool, error) {
	starting := false
	return func(ev pelican.Event) (bool, error) {
		switch {
		case ev.Event == pelican.EventConsoleOutput && strings.Contains(ev.Arg(), manager.DoneLine):
			return true, nil
		case ev.Event == pelican.EventStatus && ev.Arg() == "starting":
			starting = true
		case ev.Event == pelican.EventStatus && ev.Arg() == "offline" && starting:
			return false, errors.New("the server stopped before it was up")
		}
		return false, nil
	}
}

func untilOffline(ev pelican.Event) (bool, error) {
	return ev.Event == pelican.EventStatus && ev.Arg() == "offline", nil
}

func printEvent(ev pelican.Event) {
	switch ev.Event {
	case pelican.EventConsoleOutput, pelican.EventInstallOutput:
		fmt.Println(ev.Arg())
	case pelican.EventStatus:
		fmt.Println(dimLine("[server " + ev.Arg() + "]"))
	case pelican.EventDaemonMessage, pelican.EventDaemonError:
		fmt.Println(dimLine("[" + ev.Arg() + "]"))
	}
}

func dimLine(s string) string { return "\x1b[2m" + s + "\x1b[0m" }

func valueOr(v *pelican.Variable) string {
	if v.Value == "" {
		return v.Default + " (default)"
	}
	return v.Value
}
