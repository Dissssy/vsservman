package termimg

import (
	"image"
	"image/color"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

func TestRenderSize(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 100))
	for x := range 300 {
		for y := range 100 {
			img.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	out := Render(img, 12, 5, color.Black)
	lines := strings.Split(out, "\n")
	if len(lines) != 5 {
		t.Fatalf("got %d lines", len(lines))
	}
	for _, l := range lines {
		if w := lipgloss.Width(l); w != 12 {
			t.Fatalf("line width %d", w)
		}
	}
	// A 3:1 image in a 12×10 pixel box is 12×4, centered: rows 2 and 3
	// are red, the rest background.
	if !strings.Contains(lines[2], "38;2;255;0;0m") || strings.Contains(lines[0], "255;0;0") {
		t.Fatalf("unexpected placement:\n%q", out)
	}
}
