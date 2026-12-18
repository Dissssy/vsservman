// Package moddb is a small client for the Vintage Story mod database API
// (https://mods.vintagestory.at/api).
package moddb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Dissssy/vsservman/internal/vsver"
)

const DefaultBaseURL = "https://mods.vintagestory.at"

var ErrNotFound = errors.New("mod not found on the mod database")

type Client struct {
	BaseURL   string
	HTTP      *http.Client
	UserAgent string
}

func New() *Client {
	return &Client{
		BaseURL:   DefaultBaseURL,
		HTTP:      &http.Client{Timeout: 30 * time.Second},
		UserAgent: "vsm/0.1 (vintage story server manager)",
	}
}

type Mod struct {
	ModID           int          `json:"modid"` // numeric database id
	AssetID         int          `json:"assetid"`
	Name            string       `json:"name"`
	Text            string       `json:"text"` // the mod page's description, as HTML
	Author          string       `json:"author"`
	URLAlias        string       `json:"urlalias"`
	Logo            string       `json:"logofile"`
	HomepageURL     string       `json:"homepageurl"`
	SourceCodeURL   string       `json:"sourcecodeurl"`
	IssueTrackerURL string       `json:"issuetrackerurl"`
	WikiURL         string       `json:"wikiurl"`
	Downloads       int          `json:"downloads"`
	Follows         int          `json:"follows"`
	Side            string       `json:"side"` // "server", "client" or "both"
	Type            string       `json:"type"`
	Created         string       `json:"created"`
	LastReleased    string       `json:"lastreleased"`
	Tags            []string     `json:"tags"`
	Releases        []Release    `json:"releases"`
	Screenshots     []Screenshot `json:"screenshots"`
}

type Screenshot struct {
	MainFile string `json:"mainfile"`
}

// Listing is a mod as the mod list returns it: no releases, but a summary.
type Listing struct {
	ModID          int      `json:"modid"`
	Name           string   `json:"name"`
	Summary        string   `json:"summary"`
	ModIDStrs      []string `json:"modidstrs"`
	Author         string   `json:"author"`
	URLAlias       string   `json:"urlalias"`
	Side           string   `json:"side"`
	Type           string   `json:"type"`
	Logo           string   `json:"logo"` // empty if the mod has none
	Tags           []string `json:"tags"`
	Downloads      int      `json:"downloads"`
	Follows        int      `json:"follows"`
	TrendingPoints int      `json:"trendingpoints"`
	LastReleased   string   `json:"lastreleased"`
}

// PageURL is the mod's page on the mod DB.
func PageURL(base string, id int, alias string) string {
	if alias != "" {
		return base + "/" + alias
	}
	return fmt.Sprintf("%s/show/mod/%d", base, id)
}

type Release struct {
	ReleaseID  int      `json:"releaseid"`
	MainFile   string   `json:"mainfile"`
	Filename   string   `json:"filename"`
	FileID     int      `json:"fileid"`
	Downloads  int      `json:"downloads"`
	Tags       []string `json:"tags"` // game versions this release is marked for
	ModIDStr   string   `json:"modidstr"`
	ModVersion string   `json:"modversion"`
	Created    string   `json:"created"`
}

func (r *Release) IsPrerelease() bool { return vsver.IsPrerelease(r.ModVersion) }

func (r *Release) HasTag(game string) bool {
	for _, t := range r.Tags {
		if vsver.Compare(t, game) == 0 {
			return true
		}
	}
	return false
}

func (r *Release) HasMinor(minor string) bool {
	for _, t := range r.Tags {
		if vsver.Parse(t).MinorKey() == minor {
			return true
		}
	}
	return false
}

// GetMod looks up a mod by numeric id, url alias ("carryon") or mod id string.
func (c *Client) GetMod(ctx context.Context, ref string) (*Mod, error) {
	var resp struct {
		StatusCode string `json:"statuscode"`
		Mod        *Mod   `json:"mod"`
	}
	if err := c.get(ctx, "/api/mod/"+url.PathEscape(strings.ToLower(ref)), &resp); err != nil {
		return nil, err
	}
	if resp.StatusCode == "404" || resp.Mod == nil {
		return nil, fmt.Errorf("%q: %w", ref, ErrNotFound)
	}
	if resp.StatusCode != "200" {
		return nil, fmt.Errorf("mod db returned status %s for %q", resp.StatusCode, ref)
	}
	return resp.Mod, nil
}

// GameVersion is a game version tag. Filters take its TagID.
type GameVersion struct {
	TagID int64  `json:"tagid"`
	Name  string `json:"name"`
}

// GameVersions returns every game version known to the mod DB, sorted ascending.
func (c *Client) GameVersions(ctx context.Context) ([]GameVersion, error) {
	var resp struct {
		GameVersions []GameVersion `json:"gameversions"`
	}
	if err := c.get(ctx, "/api/gameversions", &resp); err != nil {
		return nil, err
	}
	out := resp.GameVersions
	sort.Slice(out, func(i, j int) bool { return vsver.Compare(out[i].Name, out[j].Name) < 0 })
	return out, nil
}

// LatestStableGame returns the newest non-prerelease game version.
func (c *Client) LatestStableGame(ctx context.Context) (string, error) {
	vs, err := c.GameVersions(ctx)
	if err != nil {
		return "", err
	}
	for i := len(vs) - 1; i >= 0; i-- {
		if !vsver.IsPrerelease(vs[i].Name) {
			return vs[i].Name, nil
		}
	}
	return "", errors.New("no stable game version found")
}

// Mods lists every mod on the mod DB, most downloaded first. With a game
// version, only mods with a release tagged exactly for it are listed.
func (c *Client) Mods(ctx context.Context, game string) ([]Listing, error) {
	q := url.Values{"orderby": {"downloads"}}
	if game != "" {
		vs, err := c.GameVersions(ctx)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(vs, func(g GameVersion) bool { return vsver.Compare(g.Name, game) == 0 })
		if i < 0 {
			return nil, fmt.Errorf("the mod db doesn't know game version %s", game)
		}
		q.Set("gv", strconv.FormatInt(vs[i].TagID, 10))
	}
	var resp struct {
		Mods []Listing `json:"mods"`
	}
	if err := c.get(ctx, "/api/mods?"+q.Encode(), &resp); err != nil {
		return nil, err
	}
	return resp.Mods, nil
}

// Fetch downloads a file the API linked to, such as a logo, up to limit bytes.
func (c *Client) Fetch(ctx context.Context, link string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", link, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("GET %s: larger than %d bytes", link, limit)
	}
	return b, err
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNotFound {
		return fmt.Errorf("GET %s: %s", path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// ---- release selection -------------------------------------------------

// Level describes how well a chosen release fits the target game version.
type Level int

const (
	None       Level = iota // nothing usable
	Fuzzy                   // only tagged for another patch of the same minor (e.g. 1.22.5 for 1.22.7)
	Prerelease              // exact tag, but only a dev/pre/rc release
	Exact                   // exact tag, stable release
)

func (l Level) String() string {
	return [...]string{"none", "same-minor only", "prerelease only", "ok"}[l]
}

type Policy struct {
	AllowPrerelease    bool // accept dev/pre/rc releases when choosing
	AllowMinorFallback bool // accept releases tagged only for a sibling patch version
}

type Choice struct {
	Release *Release
	Level   Level
	// Best release ignoring the policy, so reports can say
	// "a prerelease exists" even when it wasn't chosen.
	BestPrerelease *Release
}

// Best picks the highest-versioned release for game under policy.
// Newest by version, not by date: CarryOn shipped stable 1.14.3 after 2.0.0-rc.1.
func Best(m *Mod, game string, p Policy) Choice {
	minor := vsver.Parse(game).MinorKey()
	var exactStable, exactPre, fuzzyStable, fuzzyPre *Release
	for i := range m.Releases {
		r := &m.Releases[i]
		exact := r.HasTag(game)
		fuzzy := !exact && minor != "" && r.HasMinor(minor)
		switch {
		case exact && !r.IsPrerelease():
			exactStable = higher(exactStable, r)
		case exact:
			exactPre = higher(exactPre, r)
		case fuzzy && !r.IsPrerelease():
			fuzzyStable = higher(fuzzyStable, r)
		case fuzzy:
			fuzzyPre = higher(fuzzyPre, r)
		}
	}
	c := Choice{}
	if exactPre != nil && (exactStable == nil || vsver.Compare(exactPre.ModVersion, exactStable.ModVersion) > 0) {
		c.BestPrerelease = exactPre
	}
	switch {
	case p.AllowPrerelease && c.BestPrerelease != nil:
		c.Release, c.Level = c.BestPrerelease, Prerelease
	case exactStable != nil:
		c.Release, c.Level = exactStable, Exact
	case p.AllowMinorFallback && fuzzyStable != nil:
		c.Release, c.Level = fuzzyStable, Fuzzy
	case p.AllowMinorFallback && p.AllowPrerelease && fuzzyPre != nil:
		c.Release, c.Level = fuzzyPre, Fuzzy
	case exactPre != nil:
		// Only a prerelease exists and policy forbids it: Release stays nil,
		// Level tells the caller why.
		c.Level = Prerelease
	}
	return c
}

// FindRelease returns the release with the given mod version or file id.
func FindRelease(m *Mod, version string, fileID int) *Release {
	for i := range m.Releases {
		r := &m.Releases[i]
		if (version != "" && vsver.Compare(r.ModVersion, version) == 0) || (fileID != 0 && r.FileID == fileID) {
			return r
		}
	}
	return nil
}

func higher(cur, r *Release) *Release {
	if cur == nil || vsver.Compare(r.ModVersion, cur.ModVersion) > 0 {
		return r
	}
	return cur
}
