// Package resolve turns the set of explicitly wanted mods into a full,
// dependency-closed lock for a given game version.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Dissssy/vsservman/internal/lock"
	"github.com/Dissssy/vsservman/internal/moddb"
	"github.com/Dissssy/vsservman/internal/modinfo"
	"github.com/Dissssy/vsservman/internal/store"
	"github.com/Dissssy/vsservman/internal/vsver"
)

type ModDB interface {
	GetMod(ctx context.Context, ref string) (*moddb.Mod, error)
}

type Fetcher interface {
	Fetch(ctx context.Context, url, key, filename string) (path, sha string, err error)
}

type Resolver struct {
	DB    ModDB
	Store Fetcher
}

type Options struct {
	Game   string
	Policy moddb.Policy
	// Upgrade re-picks the newest release for every mod. Without it, a mod
	// keeps its locked release as long as that is still valid, so adding one
	// mod doesn't silently upgrade everything else.
	Upgrade bool
	// Fresh lists mod DB ids to re-pick regardless of what's locked: mods
	// the user just (re-)added, so `add carryon --pre` takes effect.
	Fresh map[int]bool
}

type Result struct {
	Lock     *lock.File
	Warnings []string
}

// Resolve computes the lock for intents (explicit mods) against current.
func (r *Resolver) Resolve(ctx context.Context, intents []*lock.Mod, current *lock.File, opt Options) (*Result, error) {
	if current == nil {
		current = lock.New()
	}
	run := &run{r: r, opt: opt, current: current, mods: map[string]*moddb.Mod{}}
	mins := map[string]string{}
	// A constraint discovered late (B needs A>=2 after A was already picked)
	// triggers another pass with that minimum known up front.
	for pass := 0; pass < 4; pass++ {
		res, violated, err := run.pass(ctx, intents, mins)
		if err != nil {
			return nil, err
		}
		if len(violated) == 0 {
			return res, nil
		}
		changed := false
		for id, min := range violated {
			if old, ok := mins[id]; !ok || vsver.Compare(min, old) > 0 {
				mins[id], changed = min, true
			}
		}
		if !changed {
			for id, min := range violated {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: no release satisfies required version >= %s", id, min))
			}
			return res, nil
		}
	}
	return nil, errors.New("dependency resolution did not converge")
}

type run struct {
	r       *Resolver
	opt     Options
	current *lock.File
	mods    map[string]*moddb.Mod // GetMod cache
}

type item struct {
	intent     *lock.Mod
	minVer     string
	requiredBy string
}

func (u *run) pass(ctx context.Context, intents []*lock.Mod, mins map[string]string) (*Result, map[string]string, error) {
	res := &Result{Lock: lock.New()}
	res.Lock.GameVersion = u.opt.Game
	violated := map[string]string{}
	resolved := res.Lock.Mods

	queue := make([]item, 0, len(intents))
	for _, in := range intents {
		queue = append(queue, item{intent: in})
	}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		key := strings.ToLower(it.intent.ModID)

		if m, ok := resolved[key]; ok && !it.intent.Explicit {
			if it.minVer != "" && !satisfies(m.Version, it.minVer) {
				violated[key] = maxVer(violated[key], it.minVer)
			}
			continue
		}
		min := maxVer(it.minVer, mins[key])
		m, warns, err := u.pick(ctx, it.intent, min)
		if err != nil {
			if it.requiredBy != "" {
				return nil, nil, fmt.Errorf("%s (required by %s): %w", it.intent.ModID, it.requiredBy, err)
			}
			return nil, nil, err
		}
		if prev, ok := resolved[m.ModID]; ok {
			// Two explicit refs (e.g. slug and url) resolved to the same mod.
			prev.Explicit = prev.Explicit || m.Explicit
			continue
		}
		m.Warnings = warns
		resolved[m.ModID] = m
		if min != "" && !satisfies(m.Version, min) {
			violated[m.ModID] = maxVer(violated[m.ModID], min)
		}
		for _, dep := range sortedKeys(m.Dependencies) {
			queue = append(queue, item{
				intent:     &lock.Mod{ModID: dep, Source: lock.SourceModDB},
				minVer:     depMin(m.Dependencies[dep]),
				requiredBy: m.ModID,
			})
		}
	}

	for _, m := range resolved {
		for dep := range m.Dependencies {
			if d, ok := resolved[dep]; ok {
				d.RequiredBy = append(d.RequiredBy, m.ModID)
			}
		}
	}
	for _, m := range res.Lock.Sorted() {
		sort.Strings(m.RequiredBy)
		for _, w := range m.Warnings {
			res.Warnings = append(res.Warnings, m.ModID+": "+w)
		}
	}
	return res, violated, nil
}

// pick chooses, downloads and inspects one mod.
func (u *run) pick(ctx context.Context, in *lock.Mod, min string) (*lock.Mod, []string, error) {
	out := &lock.Mod{
		Explicit:        in.Explicit,
		Pin:             in.Pin,
		AllowPrerelease: in.AllowPrerelease,
		Source:          in.Source,
		SourceURL:       in.SourceURL,
	}
	if out.Source == "" {
		out.Source = lock.SourceModDB
	}
	if out.Source == lock.SourceURL {
		key := store.KeyForURL(in.SourceURL)
		path, sum, err := u.r.Store.Fetch(ctx, in.SourceURL, key, in.Filename)
		if err != nil {
			return nil, nil, err
		}
		info, err := modinfo.ReadZip(path)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", in.SourceURL, err)
		}
		out.ModID, out.Name, out.Version, out.Side = info.ModID, info.Name, info.Version, info.Side
		out.Filename, out.StoreKey, out.Download, out.SHA256 = baseName(path), key, in.SourceURL, sum
		out.Dependencies = info.ModDeps()
		return out, []string{"installed from a direct url; not auto-updated"}, nil
	}

	mod, err := u.getMod(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	rel, warns, err := u.chooseRelease(mod, in, min)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", mod.Name, err)
	}
	key := store.KeyForFile(rel.FileID)
	path, sum, err := u.r.Store.Fetch(ctx, rel.MainFile, key, rel.Filename)
	if err != nil {
		return nil, nil, err
	}
	out.DBModID, out.URLAlias, out.Name, out.Side = mod.ModID, mod.URLAlias, mod.Name, mod.Side
	out.Version, out.FileID, out.Filename = rel.ModVersion, rel.FileID, rel.Filename
	out.StoreKey, out.Download, out.SHA256 = key, rel.MainFile, sum
	out.ModID = strings.ToLower(rel.ModIDStr)

	info, err := modinfo.ReadZip(path)
	switch {
	case errors.Is(err, modinfo.ErrNoModInfo):
		warns = append(warns, "no modinfo.json in zip; dependencies unknown")
	case err != nil:
		warns = append(warns, "could not read modinfo.json: "+err.Error())
	default:
		if info.ModID != "" {
			out.ModID = info.ModID // the id the game itself uses
		}
		out.Dependencies = info.ModDeps()
	}
	if out.ModID == "" {
		out.ModID = strings.ToLower(in.ModID)
	}
	return out, warns, nil
}

func (u *run) getMod(ctx context.Context, in *lock.Mod) (*moddb.Mod, error) {
	ref := in.ModID
	switch {
	case in.DBModID != 0:
		ref = strconv.Itoa(in.DBModID)
	case in.URLAlias != "":
		ref = in.URLAlias
	}
	if m, ok := u.mods[ref]; ok {
		return m, nil
	}
	m, err := u.r.DB.GetMod(ctx, ref)
	if err != nil {
		return nil, err
	}
	u.mods[ref] = m
	return m, nil
}

func (u *run) chooseRelease(mod *moddb.Mod, in *lock.Mod, min string) (*moddb.Release, []string, error) {
	game := u.opt.Game
	var warns []string

	if in.Pin != "" {
		rel := moddb.FindRelease(mod, in.Pin, 0)
		if rel == nil {
			return nil, nil, fmt.Errorf("pinned version %s not found", in.Pin)
		}
		if !rel.HasTag(game) {
			warns = append(warns, fmt.Sprintf("pinned %s is not marked for game %s", in.Pin, game))
		}
		return rel, warns, nil
	}

	policy := u.opt.Policy
	// Opt in per mod, or implicitly when a dependent requires a prerelease
	// (CarryOn 2.0.0-rc.1 requires CarryOnLib >= 1.0.0-rc.1).
	policy.AllowPrerelease = policy.AllowPrerelease || in.AllowPrerelease || vsver.IsPrerelease(min)
	choice := moddb.Best(mod, game, policy)
	rel := choice.Release

	// Keep the current release when not upgrading, when nothing better is
	// acceptable, and never downgrade a still-compatible one (e.g. an rc
	// installed before prereleases were disallowed). Only a pin downgrades.
	if cur := u.currentRelease(mod, in); cur != nil && u.compatible(cur, policy) && satisfies(cur.ModVersion, min) {
		repick := u.opt.Upgrade || u.opt.Fresh[mod.ModID]
		if rel == nil || !repick || vsver.Compare(cur.ModVersion, rel.ModVersion) > 0 {
			rel = cur
			choice.Level = levelOf(cur, game)
		}
	}
	if rel == nil {
		switch choice.Level {
		case moddb.Prerelease:
			return nil, nil, fmt.Errorf("only prerelease versions are marked for game %s (allow prereleases for this mod to use them)", game)
		default:
			return nil, nil, fmt.Errorf("no release marked for game %s", game)
		}
	}
	switch choice.Level {
	case moddb.Fuzzy:
		warns = append(warns, fmt.Sprintf("%s is not marked for %s, only for other %s.x versions", rel.ModVersion, game, vsver.Parse(game).MinorKey()))
	case moddb.Prerelease:
		warns = append(warns, fmt.Sprintf("%s is a prerelease", rel.ModVersion))
	}
	return rel, warns, nil
}

func (u *run) currentRelease(mod *moddb.Mod, in *lock.Mod) *moddb.Release {
	for _, m := range u.current.Mods {
		if m.DBModID == mod.ModID && m.FileID != 0 {
			return moddb.FindRelease(mod, "", m.FileID)
		}
	}
	return nil
}

func (u *run) compatible(r *moddb.Release, p moddb.Policy) bool {
	if r.HasTag(u.opt.Game) {
		return true
	}
	return p.AllowMinorFallback && r.HasMinor(vsver.Parse(u.opt.Game).MinorKey())
}

func levelOf(r *moddb.Release, game string) moddb.Level {
	switch {
	case !r.HasTag(game):
		return moddb.Fuzzy
	case r.IsPrerelease():
		return moddb.Prerelease
	}
	return moddb.Exact
}

// depMin normalises a modinfo dependency version ("", "*" mean any).
func depMin(v string) string {
	v = strings.TrimSpace(v)
	if v == "*" {
		return ""
	}
	return v
}

func satisfies(have, min string) bool { return min == "" || vsver.Compare(have, min) >= 0 }

func maxVer(a, b string) string {
	if a == "" || (b != "" && vsver.Compare(b, a) > 0) {
		return b
	}
	return a
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
