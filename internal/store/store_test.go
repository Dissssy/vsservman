package store

import (
	"os"
	"path/filepath"
	"testing"
)

// Re-linking a file that is already in place must not leave the temporary
// link behind (rename between two links of one file is a no-op).
func TestLinkTwice(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "store.zip")
	if err := os.WriteFile(src, []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	mods := filepath.Join(dir, "Mods")
	if err := os.Mkdir(mods, 0o755); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(dir, "store"))
	for range 2 {
		if err := s.Link(src, mods, "mod.zip"); err != nil {
			t.Fatal(err)
		}
	}
	ents, err := os.ReadDir(mods)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "mod.zip" {
		t.Fatalf("Mods folder: %v", ents)
	}
}
