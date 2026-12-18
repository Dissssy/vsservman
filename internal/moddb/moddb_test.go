package moddb

import "testing"

func TestParseRef(t *testing.T) {
	cases := []struct {
		in   string
		want Ref
	}{
		{"CarryOn", Ref{Kind: RefMod, Mod: "carryon"}},
		{"carryon@1.14.3", Ref{Kind: RefMod, Mod: "carryon", Version: "1.14.3"}},
		{"https://mods.vintagestory.at/carryon", Ref{Kind: RefMod, Mod: "carryon"}},
		{"https://mods.vintagestory.at/show/mod/890", Ref{Kind: RefMod, Mod: "890"}},
		{"https://mods.vintagestory.at/download/130071/CarryOn.zip", Ref{Kind: RefFile, FileID: 130071, URL: "https://mods.vintagestory.at/download/130071/CarryOn.zip"}},
		{"https://mods.vintagestory.at/download?fileid=5", Ref{Kind: RefFile, FileID: 5, URL: "https://mods.vintagestory.at/download?fileid=5"}},
		{"https://example.com/x.zip", Ref{Kind: RefURL, URL: "https://example.com/x.zip"}},
	}
	for _, c := range cases {
		got, err := ParseRef(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseRef(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
}

func rel(ver string, tags ...string) Release {
	return Release{ModVersion: ver, Tags: tags, FileID: len(ver)}
}

// Mirrors the real CarryOn situation: an rc newer than the latest stable.
func TestBest(t *testing.T) {
	m := &Mod{Releases: []Release{
		rel("2.0.0-rc.1", "1.22.0", "1.22.7"),
		rel("1.14.3", "1.22.0", "1.22.7"),
		rel("2.0.0-pre.8", "1.22.0"),
		rel("1.13.0", "1.21.5"),
	}}

	c := Best(m, "1.22.7", Policy{})
	if c.Release == nil || c.Release.ModVersion != "1.14.3" || c.Level != Exact {
		t.Fatalf("stable pick: %+v", c)
	}
	if c.BestPrerelease == nil || c.BestPrerelease.ModVersion != "2.0.0-rc.1" {
		t.Fatalf("should report newer prerelease: %+v", c)
	}

	c = Best(m, "1.22.7", Policy{AllowPrerelease: true})
	if c.Release.ModVersion != "2.0.0-rc.1" || c.Level != Prerelease {
		t.Fatalf("prerelease pick: %+v", c)
	}

	c = Best(m, "1.21.9", Policy{})
	if c.Release != nil || c.Level != None {
		t.Fatalf("no exact, no fallback: %+v", c)
	}
	c = Best(m, "1.21.9", Policy{AllowMinorFallback: true})
	if c.Release == nil || c.Release.ModVersion != "1.13.0" || c.Level != Fuzzy {
		t.Fatalf("minor fallback: %+v", c)
	}

	only := &Mod{Releases: []Release{rel("1.0.0-rc.1", "1.23.0")}}
	c = Best(only, "1.23.0", Policy{})
	if c.Release != nil || c.Level != Prerelease {
		t.Fatalf("prerelease-only should be reported, not chosen: %+v", c)
	}
}
