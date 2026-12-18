package vsver

import "testing"

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.14.3", "2.0.0-rc.1", -1},
		{"2.0.0-rc.1", "2.0.0-pre.8", 1},
		{"2.0.0-pre.8", "2.0.0-pre.10", -1},
		{"2.0.0-dev.3", "2.0.0-pre.1", -1},
		{"2.0.0", "2.0.0-rc.9", 1},
		{"1.0", "1.0.0", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.22.10", "1.22.9", 1},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPrereleaseAndMinor(t *testing.T) {
	if !IsPrerelease("2.0.0-rc.1") || IsPrerelease("1.14.3") {
		t.Fatal("prerelease detection wrong")
	}
	if k := Parse("1.22.7").MinorKey(); k != "1.22" {
		t.Fatalf("MinorKey=%q", k)
	}
}
