package tui

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Dissssy/vsservman/internal/config"
	"github.com/Dissssy/vsservman/internal/lock"
	"github.com/Dissssy/vsservman/internal/moddb"
)

// fakeDB serves the parts of the mod DB API vsm uses, with zips built on
// the fly so the resolver can read their modinfo.json.
type fakeDB struct {
	mu   sync.Mutex
	srv  *httptest.Server
	mods map[string]*moddb.Mod // by url alias and by numeric id
	zips map[string][]byte     // by file name
}

func newFakeDB(t *testing.T) *fakeDB {
	f := &fakeDB{mods: map[string]*moddb.Mod{}, zips: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDB) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/gameversions":
		json.NewEncoder(w).Encode(map[string]any{"gameversions": fakeGames})
	case r.URL.Path == "/api/mods":
		// Only the game version filter is implemented: gv is a tag id.
		var game string
		for _, g := range fakeGames {
			if fmt.Sprint(g.TagID) == r.URL.Query().Get("gv") {
				game = g.Name
			}
		}
		list := []moddb.Listing{}
		for key, mod := range f.mods {
			if key != mod.URLAlias {
				continue // each mod is stored under two keys
			}
			if game != "" && !slices.ContainsFunc(mod.Releases, func(r moddb.Release) bool { return r.HasTag(game) }) {
				continue
			}
			list = append(list, moddb.Listing{ModID: mod.ModID, Name: mod.Name, Summary: "the " + mod.Name + " mod", URLAlias: mod.URLAlias, ModIDStrs: []string{mod.URLAlias}, Logo: mod.Logo, Downloads: mod.Downloads})
		}
		json.NewEncoder(w).Encode(map[string]any{"statuscode": "200", "mods": list})
	case r.URL.Path == "/logo.png":
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))
		draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{200, 10, 10, 255}), image.Point{}, draw.Src)
		png.Encode(w, img)
	case strings.HasPrefix(r.URL.Path, "/api/mod/"):
		mod := f.mods[strings.TrimPrefix(r.URL.Path, "/api/mod/")]
		if mod == nil {
			json.NewEncoder(w).Encode(map[string]any{"statuscode": "404"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"statuscode": "200", "mod": mod})
	case strings.HasPrefix(r.URL.Path, "/files/"):
		w.Write(f.zips[strings.TrimPrefix(r.URL.Path, "/files/")])
	default:
		http.NotFound(w, r)
	}
}

// fakePanel serves the Pelican startup variables of server "vs", whose
// RELEASE_VERSION is game.
func fakePanel(t *testing.T, game string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/client/servers/vs/startup" || r.Header.Get("Authorization") != "Bearer key" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"object":"list","data":[{"object":"egg_variable","attributes":{"env_variable":"RELEASE_VERSION","default_value":"latest","server_value":%q}}],"meta":{}}`, game)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// testConfig is a complete config in dir for a server running game.
func testConfig(t *testing.T, dir, game string) config.Config {
	cfg := config.Default()
	cfg.ModsDir, cfg.StoreDir, cfg.LockFile = filepath.Join(dir, "Mods"), filepath.Join(dir, "store"), filepath.Join(dir, "lock.json")
	cfg.PelicanURL, cfg.PelicanKey, cfg.PelicanServer = fakePanel(t, game), "key", "vs"
	return cfg
}

var fakeGames = []moddb.GameVersion{{TagID: -1, Name: "1.21.6"}, {TagID: -2, Name: "1.22.0"}}

// release publishes version of a mod for game, depending on deps.
func (f *fakeDB) release(t *testing.T, dbID int, modID, version, game string, deps map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mod := f.mods[modID]
	if mod == nil {
		mod = &moddb.Mod{ModID: dbID, Name: modID, URLAlias: modID, Side: "both", Downloads: 1000 * dbID,
			Logo: f.srv.URL + "/logo.png", Text: "<p>All about <b>" + modID + "</b>.</p>"}
		f.mods[modID], f.mods[fmt.Sprint(dbID)] = mod, mod
	}
	name := fmt.Sprintf("%s-%s.zip", modID, version)
	info, _ := json.Marshal(map[string]any{"type": "code", "modid": modID, "name": modID, "version": version, "dependencies": deps})
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("modinfo.json")
	w.Write(info)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.zips[name] = buf.Bytes()
	mod.Releases = append([]moddb.Release{{
		FileID: dbID*100 + len(mod.Releases), Filename: name, MainFile: f.srv.URL + "/files/" + name,
		Tags: []string{game}, ModIDStr: modID, ModVersion: version,
	}}, mod.Releases...)
}

// harness drives a Model the way tea.Program would, synchronously.
type harness struct {
	t    *testing.T
	m    *Model
	quit bool
}

func newHarness(t *testing.T, m *Model) *harness {
	h := &harness{t: t, m: m}
	h.run(m.Init())
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	return h
}

func (h *harness) send(msg tea.Msg) {
	_, cmd := h.m.Update(msg)
	h.run(cmd)
}

// run executes cmd and everything it leads to. Commands that don't finish
// quickly are timers (cursor blink, spinner frames) and are dropped.
func (h *harness) run(cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 2000 {
			h.t.Fatal("commands did not settle")
		}
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- c() }()
		var msg tea.Msg
		select {
		case msg = <-done:
		case <-time.After(100 * time.Millisecond):
			continue
		}
		switch msg := msg.(type) {
		case nil, spinner.TickMsg:
			continue
		case tea.QuitMsg:
			h.quit = true
			continue
		case tea.BatchMsg:
			queue = append(queue, msg...)
			continue
		}
		if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			for i := range v.Len() {
				queue = append(queue, v.Index(i).Interface().(tea.Cmd))
			}
			continue
		}
		_, next := h.m.Update(msg)
		queue = append(queue, next)
	}
}

// keys presses single keys and named keys, and pastes longer text.
func (h *harness) keys(ks ...string) {
	for _, k := range ks {
		switch k {
		case "enter":
			h.send(tea.KeyPressMsg{Code: tea.KeyEnter})
		case "esc":
			h.send(tea.KeyPressMsg{Code: tea.KeyEscape})
		case "ctrl+u":
			h.send(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
		case "tab":
			h.send(tea.KeyPressMsg{Code: tea.KeyTab})
		case "space":
			h.send(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		default:
			if r := []rune(k); len(r) == 1 {
				h.send(tea.KeyPressMsg{Code: r[0], Text: k})
			} else {
				h.send(tea.PasteMsg{Content: k})
			}
		}
	}
}

// screen is what the TUI shows, without colors.
func (h *harness) screen() string { return ansi.Strip(h.m.View().Content) }

func (h *harness) expect(s string) {
	h.t.Helper()
	if !strings.Contains(h.screen(), s) {
		h.t.Fatalf("screen does not contain %q:\n%s", s, h.screen())
	}
}

func modsIn(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestFirstRunSetupWritesConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "etc", "vsm.toml")
	m, err := New(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, m)
	h.expect("Mods folder")

	h.keys(filepath.Join(dir, "Mods"), "enter",
		"ctrl+u", filepath.Join(dir, "store"), "enter",
		"ctrl+u", filepath.Join(dir, "lock.json"), "enter")
	panel := fakePanel(t, "1.21.6")
	h.expect("Pelican panel URL")
	h.keys("nope", "enter")
	h.expect("must be a URL")
	h.keys("ctrl+u", panel+"/", "enter", "key", "enter", "vs", "enter")
	h.keys("enter", "enter") // keep both confirm defaults
	h.expect("Owner uid")
	h.keys("enter", "enter")

	h.expect("No mods installed yet")
	h.expect("game 1.21.6")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModsDir != filepath.Join(dir, "Mods") || cfg.PelicanURL != panel || cfg.PelicanKey != "key" || cfg.FileUID != -1 || !cfg.AllowMinorFallback {
		t.Fatalf("saved config: %+v", cfg)
	}
	if fi, err := os.Stat(cfgPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config file mode: %v %v", fi.Mode(), err)
	}
}

func TestLatestReleaseVersionIsRefused(t *testing.T) {
	db := newFakeDB(t)
	db.release(t, 1, "carryon", "1.0.0", "1.21.6", nil)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "vsm.toml")
	if err := config.Save(cfgPath, testConfig(t, dir, "latest")); err != nil {
		t.Fatal(err)
	}
	m, err := New(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	m.mgr.DB.BaseURL = db.srv.URL
	h := newHarness(t, m)
	h.expect(`RELEASE_VERSION is "latest"`)
	h.keys("a")
	h.expect(`RELEASE_VERSION is "latest"`)
}

func TestLeavingFirstRunSetupQuits(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), "vsm.toml"))
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, m)
	h.keys("esc")
	if !h.quit {
		t.Fatal("esc on first-run setup should quit")
	}
}

// setup writes a config for game 1.21.6 against db and opens the TUI.
func setup(t *testing.T, db *fakeDB) (*harness, config.Config) {
	dir := t.TempDir()
	cfg := testConfig(t, dir, "1.21.6")
	cfgPath := filepath.Join(dir, "vsm.toml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	m, err := New(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	m.mgr.DB.BaseURL = db.srv.URL
	return newHarness(t, m), cfg
}

func TestBrowseInstallUpdateRemove(t *testing.T) {
	db := newFakeDB(t)
	db.release(t, 2, "lib", "1.0.0", "1.21.6", nil)
	db.release(t, 1, "carryon", "1.0.0", "1.21.6", map[string]string{"game": "", "lib": "1.0.0"})
	db.release(t, 3, "newonly", "1.0.0", "1.22.0", nil)

	h, cfg := setup(t, db)
	h.expect("No mods installed yet")

	// The browser lists only mods for our game version, and search narrows it.
	h.keys("a")
	h.expect("2 mods for game 1.21.6")
	h.expect("the carryon mod")
	if strings.Contains(h.screen(), "newonly") {
		t.Fatal("browser lists a mod without a release for 1.21.6")
	}
	h.keys("/", "c", "a", "r", "r", "y", "enter")
	h.expect("1 mod for game 1.21.6")

	// Queue it and install the queue; the dependency comes along.
	h.keys("space")
	h.expect("queued: carryon")
	h.keys("i")
	h.expect("Apply these changes?")
	h.expect("+ carryon")
	h.expect("+ lib")
	h.keys("y")
	h.expect("2 changes applied")
	h.expect("[installed]")
	if strings.Contains(h.screen(), "queued:") {
		t.Fatal("queue not cleared after installing it")
	}
	if got := modsIn(t, cfg.ModsDir); !reflect.DeepEqual(got, []string{"carryon-1.0.0.zip", "lib-1.0.0.zip"}) {
		t.Fatalf("Mods folder: %v", got)
	}

	// Every version lists the other mod too.
	h.keys("/", "esc", "v")
	h.expect("3 mods for every game version")

	h.keys("tab")
	h.expect("2 mods installed")
	h.expect("dep of carryon")

	// A new release shows up on the card and update installs it.
	db.release(t, 1, "carryon", "1.1.0", "1.21.6", map[string]string{"lib": "1.0.0"})
	h.keys("r")
	h.expect("1.1.0 available")
	h.keys("u")
	h.expect("~ carryon")
	h.keys("y")
	if got := modsIn(t, cfg.ModsDir); !reflect.DeepEqual(got, []string{"carryon-1.1.0.zip", "lib-1.0.0.zip"}) {
		t.Fatalf("Mods folder after update: %v", got)
	}

	// Only explicit mods can be removed, and the orphaned dependency goes too.
	h.keys("j", "d") // cursor down to lib
	h.expect("lib is only a dependency")
	h.keys("k", "d")
	h.expect("- carryon")
	h.expect("- lib")
	h.keys("y")
	if got := modsIn(t, cfg.ModsDir); len(got) != 0 {
		t.Fatalf("Mods folder after remove: %v", got)
	}
	l, err := lock.Load(cfg.LockFile)
	if err != nil || len(l.Mods) != 0 {
		t.Fatalf("lock after remove: %v %v", l, err)
	}
}

func TestModPageAndLogos(t *testing.T) {
	db := newFakeDB(t)
	db.release(t, 1, "carryon", "1.0.0", "1.21.6", nil)
	h, _ := setup(t, db)

	h.keys("a")
	h.expect("the carryon mod")
	// The logo is drawn in half blocks in its own colors.
	if !strings.Contains(h.m.View().Content, "38;2;200;10;10m") {
		t.Fatal("logo not drawn")
	}

	h.keys("enter")
	h.expect("✓ 1.0.0 for game 1.21.6")
	h.expect("Releases")
	h.expect("All about")
	h.keys("space")
	h.expect("queued for install")
	h.keys("esc")
	h.expect("queued: carryon")
}

func TestAddByReference(t *testing.T) {
	db := newFakeDB(t)
	db.release(t, 1, "carryon", "1.0.0", "1.21.6", nil)
	h, cfg := setup(t, db)
	h.keys("a", "+", "carryon@1.0.0", "enter", "enter")
	h.expect("+ carryon")
	h.keys("y")
	h.expect("1 change applied")
	if got := modsIn(t, cfg.ModsDir); !reflect.DeepEqual(got, []string{"carryon-1.0.0.zip"}) {
		t.Fatalf("Mods folder: %v", got)
	}
}

func TestCheckGameVersion(t *testing.T) {
	db := newFakeDB(t)
	db.release(t, 1, "carryon", "1.0.0", "1.21.6", nil)
	h, _ := setup(t, db)
	h.keys("a", "space", "i", "y")
	h.expect("1 change applied")

	h.keys("tab", "g", "enter") // empty means the latest stable game version
	h.expect("Game 1.22.0")
	h.expect("Some mods have no acceptable release for 1.22.0")
	h.keys("esc")

	db.release(t, 1, "carryon", "1.0.1", "1.22.0", nil)
	h.keys("g", "1.22.0", "enter")
	h.expect("Every mod has a release for 1.22.0")
}
