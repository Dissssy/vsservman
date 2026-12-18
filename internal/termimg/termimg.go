// Package termimg draws images in a terminal with half-block characters:
// each cell shows two vertically stacked pixels, the upper one as the
// foreground of ▀ and the lower one as its background.
package termimg

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"strings"

	// Decoders for the formats mod logos and screenshots come in.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"

	"golang.org/x/image/draw"
)

// Decode reads a PNG, JPEG, GIF or WebP image.
func Decode(b []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(b))
	return img, err
}

// Render scales img to fit cols×rows cells, keeping its aspect ratio, and
// centers it. Transparent pixels are blended over bg. Lines are exactly
// cols wide and there are exactly rows of them.
func Render(img image.Image, cols, rows int, bg color.Color) string {
	if cols <= 0 || rows <= 0 {
		return ""
	}
	// Half blocks make pixels roughly square, so the pixel box is cols×2rows.
	sb := img.Bounds()
	w, h := cols, rows*2
	if sb.Dx()*h > sb.Dy()*w {
		h = max(1, sb.Dy()*w/max(sb.Dx(), 1))
	} else {
		w = max(1, sb.Dx()*h/max(sb.Dy(), 1))
	}
	dst := image.NewRGBA(image.Rect(0, 0, cols, rows*2))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	x0, y0 := (cols-w)/2, (rows*2-h)/2
	// Keep the image on whole cells vertically so it doesn't start mid-cell.
	y0 -= y0 % 2
	draw.CatmullRom.Scale(dst, image.Rect(x0, y0, x0+w, y0+h), img, sb, draw.Over, nil)

	var b strings.Builder
	for y := 0; y < rows*2; y += 2 {
		if y > 0 {
			b.WriteByte('\n')
		}
		for x := range cols {
			t, u := dst.RGBAAt(x, y), dst.RGBAAt(x, y+1)
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀", t.R, t.G, t.B, u.R, u.G, u.B)
		}
		b.WriteString("\x1b[0m")
	}
	return b.String()
}
