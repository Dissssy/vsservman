package moddb

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type RefKind int

const (
	RefMod  RefKind = iota // a mod by slug / modid / numeric id
	RefFile                // a specific mod DB file (download link)
	RefURL                 // an arbitrary external zip
)

// Ref is a user-supplied mod reference, parsed from things like:
//
//	carryon
//	carryon@1.14.3
//	https://mods.vintagestory.at/carryon
//	https://mods.vintagestory.at/show/mod/890
//	https://mods.vintagestory.at/download/130071/CarryOn-1.22.0_v2.0.0-rc.1.zip
//	https://github.com/someone/somemod/releases/download/v1.0/somemod.zip
type Ref struct {
	Kind    RefKind
	Mod     string // slug, modid or numeric id (RefMod)
	Version string // optional pin (RefMod)
	FileID  int    // RefFile
	URL     string // RefFile, RefURL
}

func ParseRef(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Ref{}, fmt.Errorf("empty mod reference")
	}
	if !strings.Contains(s, "://") {
		mod, ver, _ := strings.Cut(s, "@")
		return Ref{Kind: RefMod, Mod: strings.ToLower(mod), Version: ver}, nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return Ref{}, fmt.Errorf("bad url %q: %w", s, err)
	}
	if !strings.EqualFold(strings.TrimPrefix(u.Host, "www."), "mods.vintagestory.at") {
		return Ref{Kind: RefURL, URL: s}, nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case len(parts) >= 2 && parts[0] == "download":
		if id, err := strconv.Atoi(parts[1]); err == nil {
			return Ref{Kind: RefFile, FileID: id, URL: s}, nil
		}
	case len(parts) == 1 && parts[0] == "download":
		if id, err := strconv.Atoi(u.Query().Get("fileid")); err == nil {
			return Ref{Kind: RefFile, FileID: id, URL: s}, nil
		}
	case len(parts) == 3 && parts[0] == "show" && parts[1] == "mod":
		return Ref{Kind: RefMod, Mod: parts[2]}, nil
	case len(parts) == 1 && parts[0] != "":
		return Ref{Kind: RefMod, Mod: strings.ToLower(parts[0])}, nil
	}
	return Ref{}, fmt.Errorf("don't know how to read mod db url %q", s)
}
