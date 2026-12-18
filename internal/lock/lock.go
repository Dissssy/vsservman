// Package lock is vsm's record of what is installed and why.
//
// Explicit mods carry the user's intent (pin, prerelease opt-in, source).
// Everything else is a dependency and exists only while some explicit mod
// still needs it, so it is pruned automatically when the tree changes.
package lock

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	SourceModDB = "moddb"
	SourceURL   = "url"
)

type File struct {
	GameVersion string          `json:"game_version"`
	Mods        map[string]*Mod `json:"mods"` // keyed by lowercase modinfo modid
}

type Mod struct {
	ModID    string `json:"modid"`
	Name     string `json:"name"`
	Explicit bool   `json:"explicit"`

	// Intent (meaningful for explicit mods).
	Pin             string `json:"pin,omitempty"`
	AllowPrerelease bool   `json:"allow_prerelease,omitempty"`
	Source          string `json:"source"`
	SourceURL       string `json:"source_url,omitempty"`

	// Resolved state.
	DBModID      int               `json:"db_modid,omitempty"`
	URLAlias     string            `json:"url_alias,omitempty"`
	Version      string            `json:"version"`
	FileID       int               `json:"fileid,omitempty"`
	Filename     string            `json:"filename"`
	StoreKey     string            `json:"store_key"`
	Download     string            `json:"download"`
	SHA256       string            `json:"sha256"`
	Side         string            `json:"side,omitempty"`
	Dependencies map[string]string `json:"dependencies,omitempty"`
	RequiredBy   []string          `json:"required_by,omitempty"`
	Warnings     []string          `json:"warnings,omitempty"`
}

func New() *File { return &File{Mods: map[string]*Mod{}} }

func Load(path string) (*File, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, err
	}
	f := New()
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, err
	}
	if f.Mods == nil {
		f.Mods = map[string]*Mod{}
	}
	return f, nil
}

// Save writes atomically so a crash never leaves a half-written lock.
func (f *File) Save(path string) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (f *File) Sorted() []*Mod {
	out := make([]*Mod, 0, len(f.Mods))
	for _, m := range f.Mods {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModID < out[j].ModID })
	return out
}

func (f *File) Explicit() []*Mod {
	var out []*Mod
	for _, m := range f.Sorted() {
		if m.Explicit {
			out = append(out, m)
		}
	}
	return out
}

// Find matches a modid, url alias or numeric db id.
func (f *File) Find(ref string) *Mod {
	if m, ok := f.Mods[ref]; ok {
		return m
	}
	for _, m := range f.Mods {
		if m.URLAlias == ref || (m.DBModID != 0 && strconv.Itoa(m.DBModID) == ref) {
			return m
		}
	}
	return nil
}

// Why says why the mod is installed: "explicit" or "dep of a, b", plus a pin.
func (m *Mod) Why() string {
	why := "explicit"
	if !m.Explicit {
		why = "dep of " + strings.Join(m.RequiredBy, ", ")
	}
	if m.Pin != "" {
		why += " (pinned)"
	}
	return why
}
