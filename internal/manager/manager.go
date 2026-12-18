// Package manager ties config, mod DB, store, resolver and lock together.
// Both the CLI and (later) the TUI and daemon drive it.
package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Dissssy/vsservman/internal/config"
	"github.com/Dissssy/vsservman/internal/lock"
	"github.com/Dissssy/vsservman/internal/moddb"
	"github.com/Dissssy/vsservman/internal/modinfo"
	"github.com/Dissssy/vsservman/internal/pelican"
	"github.com/Dissssy/vsservman/internal/resolve"
	"github.com/Dissssy/vsservman/internal/store"
	"github.com/Dissssy/vsservman/internal/vsver"
)

type Manager struct {
	Cfg      config.Config
	DB       *moddb.Client
	Store    *store.Store
	Resolver *resolve.Resolver
	Pelican  *pelican.Client
}

func New(cfg config.Config) *Manager {
	db := moddb.New()
	st := store.New(cfg.StoreDir)
	st.UID, st.GID = cfg.FileUID, cfg.FileGID
	return &Manager{
		Cfg: cfg, DB: db, Store: st,
		Resolver: &resolve.Resolver{DB: db, Store: st},
		Pelican:  pelican.New(cfg.PelicanURL, cfg.PelicanKey, cfg.PelicanServer),
	}
}

func (m *Manager) Lock() (*lock.File, error) { return lock.Load(m.Cfg.LockFile) }

// Policy is how releases are chosen.
func (m *Manager) Policy() moddb.Policy {
	return moddb.Policy{AllowPrerelease: m.Cfg.AllowPrerelease, AllowMinorFallback: m.Cfg.AllowMinorFallback}
}

// ---- planning ------------------------------------------------------------

type ChangeKind string

const (
	Added      ChangeKind = "add"
	Removed    ChangeKind = "remove"
	Upgraded   ChangeKind = "upgrade"
	Downgraded ChangeKind = "downgrade"
	Reason     ChangeKind = "reason" // explicit <-> dependency only
)

type Change struct {
	Kind     ChangeKind
	ModID    string
	Name     string
	From, To string
	Explicit bool
}

type Plan struct {
	Old, New *lock.File
	Changes  []Change
	Warnings []string
}

func (p *Plan) Empty() bool { return len(p.Changes) == 0 }

// PlanFor resolves intents against the current lock.
func (m *Manager) PlanFor(ctx context.Context, intents []*lock.Mod, upgrade bool, fresh map[int]bool) (*Plan, error) {
	old, err := m.Lock()
	if err != nil {
		return nil, err
	}
	game, err := m.GameVersion(ctx)
	if err != nil {
		return nil, err
	}
	res, err := m.Resolver.Resolve(ctx, intents, old, resolve.Options{
		Game: game, Policy: m.Policy(), Upgrade: upgrade, Fresh: fresh,
	})
	if err != nil {
		return nil, err
	}
	return &Plan{Old: old, New: res.Lock, Changes: Diff(old, res.Lock), Warnings: res.Warnings}, nil
}

// Add plans installing refs as explicit mods (on top of what's there).
func (m *Manager) Add(ctx context.Context, refs []string, allowPre bool) (*Plan, error) {
	old, err := m.Lock()
	if err != nil {
		return nil, err
	}
	intents := old.Explicit()
	fresh := map[int]bool{}
	for _, r := range refs {
		in, err := m.intentFromRef(ctx, r, allowPre)
		if err != nil {
			return nil, err
		}
		intents = replaceIntent(intents, in)
		fresh[in.DBModID] = true
	}
	return m.PlanFor(ctx, intents, false, fresh)
}

// Remove plans dropping explicit mods; orphaned dependencies go with them.
func (m *Manager) Remove(ctx context.Context, ids []string) (*Plan, error) {
	old, err := m.Lock()
	if err != nil {
		return nil, err
	}
	drop := map[string]bool{}
	for _, id := range ids {
		mod := old.Find(strings.ToLower(id))
		if mod == nil {
			return nil, fmt.Errorf("%s is not installed", id)
		}
		if !mod.Explicit {
			return nil, fmt.Errorf("%s is only a dependency (of %s); remove those instead", mod.ModID, strings.Join(mod.RequiredBy, ", "))
		}
		drop[mod.ModID] = true
	}
	var intents []*lock.Mod
	for _, in := range old.Explicit() {
		if !drop[in.ModID] {
			intents = append(intents, in)
		}
	}
	return m.PlanFor(ctx, intents, false, nil)
}

// Update plans moving every mod to its newest acceptable release.
func (m *Manager) Update(ctx context.Context) (*Plan, error) {
	old, err := m.Lock()
	if err != nil {
		return nil, err
	}
	return m.PlanFor(ctx, old.Explicit(), true, nil)
}

func (m *Manager) intentFromRef(ctx context.Context, s string, allowPre bool) (*lock.Mod, error) {
	ref, err := moddb.ParseRef(s)
	if err != nil {
		return nil, err
	}
	in := &lock.Mod{Explicit: true, AllowPrerelease: allowPre, Source: lock.SourceModDB}
	switch ref.Kind {
	case moddb.RefMod:
		mod, err := m.DB.GetMod(ctx, ref.Mod)
		if err != nil {
			return nil, err
		}
		in.DBModID, in.URLAlias, in.Pin = mod.ModID, mod.URLAlias, ref.Version
		in.ModID = modIDOf(mod, ref.Mod)
		if ref.Version != "" && vsver.IsPrerelease(ref.Version) {
			in.AllowPrerelease = true
		}
	case moddb.RefFile:
		// A download link names a file, not a mod: fetch it to learn the mod
		// id, then pin to that release.
		path, _, err := m.Store.Fetch(ctx, ref.URL, store.KeyForFile(ref.FileID), "")
		if err != nil {
			return nil, err
		}
		info, err := modinfo.ReadZip(path)
		if err != nil {
			return nil, err
		}
		mod, err := m.DB.GetMod(ctx, info.ModID)
		if err != nil {
			return nil, err
		}
		rel := moddb.FindRelease(mod, "", ref.FileID)
		if rel == nil {
			return nil, fmt.Errorf("file %d is not a release of %s", ref.FileID, mod.Name)
		}
		in.ModID, in.DBModID, in.URLAlias, in.Pin = info.ModID, mod.ModID, mod.URLAlias, rel.ModVersion
	case moddb.RefURL:
		in.Source, in.SourceURL = lock.SourceURL, ref.URL
		path, _, err := m.Store.Fetch(ctx, ref.URL, store.KeyForURL(ref.URL), "")
		if err != nil {
			return nil, err
		}
		info, err := modinfo.ReadZip(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ref.URL, err)
		}
		in.ModID, in.Filename = info.ModID, filepath.Base(path)
	}
	return in, nil
}

func modIDOf(mod *moddb.Mod, fallback string) string {
	for _, r := range mod.Releases {
		if r.ModIDStr != "" {
			return strings.ToLower(r.ModIDStr)
		}
	}
	return fallback
}

func replaceIntent(list []*lock.Mod, in *lock.Mod) []*lock.Mod {
	for i, x := range list {
		if x.ModID == in.ModID || (in.DBModID != 0 && x.DBModID == in.DBModID) {
			list[i] = in
			return list
		}
	}
	return append(list, in)
}

func Diff(old, new *lock.File) []Change {
	var out []Change
	for _, n := range new.Sorted() {
		o, ok := old.Mods[n.ModID]
		switch {
		case !ok:
			out = append(out, Change{Kind: Added, ModID: n.ModID, Name: n.Name, To: n.Version, Explicit: n.Explicit})
		case o.FileID != n.FileID || o.SHA256 != n.SHA256:
			k := Upgraded
			if vsver.Compare(n.Version, o.Version) < 0 {
				k = Downgraded
			}
			out = append(out, Change{Kind: k, ModID: n.ModID, Name: n.Name, From: o.Version, To: n.Version, Explicit: n.Explicit})
		case o.Explicit != n.Explicit:
			out = append(out, Change{Kind: Reason, ModID: n.ModID, Name: n.Name, From: o.Version, To: n.Version, Explicit: n.Explicit})
		}
	}
	for _, o := range old.Sorted() {
		if _, ok := new.Mods[o.ModID]; !ok {
			out = append(out, Change{Kind: Removed, ModID: o.ModID, Name: o.Name, From: o.Version, Explicit: o.Explicit})
		}
	}
	return out
}

// ---- applying --------------------------------------------------------------

// Apply makes the Mods folder match p.New and saves the lock. Only files vsm
// installed (listed in the old lock) are ever removed.
func (m *Manager) Apply(p *Plan) error {
	if err := m.link(p.New); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, n := range p.New.Mods {
		keep[n.Filename] = true
	}
	for _, o := range p.Old.Mods {
		if keep[o.Filename] {
			continue
		}
		if err := os.Remove(filepath.Join(m.Cfg.ModsDir, filepath.Base(o.Filename))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return p.New.Save(m.Cfg.LockFile)
}

// Sync re-links every locked mod (repairs a Mods folder that drifted).
func (m *Manager) Sync() error {
	l, err := m.Lock()
	if err != nil {
		return err
	}
	return m.link(l)
}

func (m *Manager) link(l *lock.File) error {
	if err := os.MkdirAll(m.Cfg.ModsDir, 0o755); err != nil {
		return err
	}
	for _, mod := range l.Sorted() {
		src := m.Store.Path(mod.StoreKey, mod.Filename)
		if _, err := os.Stat(src); err != nil {
			if _, _, err := m.Store.Fetch(context.Background(), mod.Download, mod.StoreKey, mod.Filename); err != nil {
				return fmt.Errorf("%s: %w", mod.ModID, err)
			}
		}
		if err := m.Store.Link(src, m.Cfg.ModsDir, mod.Filename); err != nil {
			return fmt.Errorf("%s: %w", mod.ModID, err)
		}
	}
	return nil
}

// Unmanaged lists files in the Mods folder that vsm doesn't know about.
func (m *Manager) Unmanaged() ([]string, error) {
	l, err := m.Lock()
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, mod := range l.Mods {
		known[mod.Filename] = true
	}
	ents, err := os.ReadDir(m.Cfg.ModsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !known[e.Name()] && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// ---- reports -----------------------------------------------------------------

type Status struct {
	ModID     string
	Name      string
	Explicit  bool
	Installed string
	Available string      // best acceptable release for the target game
	Level     moddb.Level // how well Available fits
	Newer     string      // a newer prerelease that policy skipped
	Note      string
	Mod       *moddb.Mod // the mod DB's entry; nil for mods not from it
}

type Report struct {
	Game     string
	Statuses []Status
	Ready    bool // every mod has an acceptable release
}

// Check reports, per installed mod, what is available for game. It only
// queries the mod DB (no downloads), so dependency changes in new releases
// are not reflected; `update --dry-run` gives the exact plan.
func (m *Manager) Check(ctx context.Context, game string) (*Report, error) {
	l, err := m.Lock()
	if err != nil {
		return nil, err
	}
	rep := &Report{Game: game, Ready: true}
	for _, mod := range l.Sorted() {
		st := Status{ModID: mod.ModID, Name: mod.Name, Explicit: mod.Explicit, Installed: mod.Version}
		if mod.Source == lock.SourceURL || mod.DBModID == 0 {
			st.Note = "not from the mod db; check manually"
			rep.Statuses = append(rep.Statuses, st)
			continue
		}
		dbm, err := m.DB.GetMod(ctx, fmt.Sprint(mod.DBModID))
		if err != nil {
			return nil, err
		}
		st.Mod = dbm
		if mod.Pin != "" {
			st.Note = "pinned to " + mod.Pin
			if rel := moddb.FindRelease(dbm, mod.Pin, 0); rel != nil && rel.HasTag(game) {
				st.Available, st.Level = mod.Pin, moddb.Exact
			} else {
				st.Note += ", which is not marked for this game version"
				rep.Ready = false
			}
			rep.Statuses = append(rep.Statuses, st)
			continue
		}
		p := m.Policy()
		p.AllowPrerelease = p.AllowPrerelease || mod.AllowPrerelease || vsver.IsPrerelease(mod.Version)
		c := moddb.Best(dbm, game, p)
		st.Level = c.Level
		if c.Release != nil {
			st.Available = c.Release.ModVersion
		} else {
			rep.Ready = false
		}
		if c.BestPrerelease != nil && c.BestPrerelease != c.Release {
			st.Newer = c.BestPrerelease.ModVersion
		}
		rep.Statuses = append(rep.Statuses, st)
	}
	return rep, nil
}

// Describe is the human-readable status of s, e.g. "ok" or
// "no release for this version (prerelease 2.0.0-rc.1 available)".
func (s Status) Describe() string {
	d := s.Level.String()
	switch {
	case s.Note != "":
		d = s.Note
	case s.Level == moddb.Prerelease && s.Available == "":
		d = "only a prerelease exists"
	case s.Level == moddb.None:
		d = "no release for this version"
	}
	if s.Newer != "" {
		d += fmt.Sprintf(" (prerelease %s available)", s.Newer)
	}
	return d
}

// Outdated is whether a newer release than the installed one is available.
func (s Status) Outdated() bool {
	return (s.Available != "" && s.Available != s.Installed) || s.Newer != ""
}
