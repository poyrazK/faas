package visualdiff_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"

	"github.com/onebox-faas/faas/pkg/visualdiff"
)

const maxPixels = 1 << 20

// page draws a white page with a text-like pattern and the given red boxes.
func page(t *testing.T, w, h, quality int, boxes ...image.Rectangle) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for y := 20; y < h-20; y += 24 {
		for x := 20; x < w-20; x += 7 {
			draw.Draw(img, image.Rect(x, y, x+3, y+11), image.NewUniform(color.Gray{Y: uint8(x % 90)}), image.Point{}, draw.Src)
		}
	}
	for _, b := range boxes {
		draw.Draw(img, b, image.NewUniform(color.RGBA{R: 200, A: 255}), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCompare(t *testing.T) {
	button, clock := image.Rect(80, 80, 160, 120), image.Rect(240, 0, 320, 16)
	for _, tc := range []struct {
		name                 string
		before, after, again []byte
		changed              bool
		min, max             float64
	}{
		{"the same page", page(t, 320, 400, 70), page(t, 320, 400, 70), page(t, 320, 400, 70), false, 0, 0},
		{"saved at a lower quality", page(t, 320, 400, 70), page(t, 320, 400, 40), page(t, 320, 400, 70), false, 0, 0},
		{"a button changed", page(t, 320, 400, 70), page(t, 320, 400, 70, button), page(t, 320, 400, 70, button), true, 2, 5},
		{"a clock moves by itself", page(t, 320, 400, 70), page(t, 320, 400, 70, clock), page(t, 320, 400, 70), false, 0, 0},
		{"a clock and a button", page(t, 320, 400, 70), page(t, 320, 400, 70, clock, button), page(t, 320, 400, 70, button), true, 2, 5},
		{"the page grew", page(t, 320, 200, 70), page(t, 320, 400, 70), page(t, 320, 400, 70), true, 45, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grids := make([]visualdiff.Grid, 3)
			for i, raw := range [][]byte{tc.before, tc.after, tc.again} {
				var err error
				if grids[i], err = visualdiff.Read(raw, maxPixels); err != nil {
					t.Fatal(err)
				}
			}
			r := visualdiff.Compare(grids[0], grids[1], grids[2])
			if r.Over(2) != tc.changed || r.Percent() < tc.min || r.Percent() > tc.max {
				t.Fatalf("changed %d of %d blocks (%.2f%%)", r.Changed, r.Total, r.Percent())
			}
			overlay, err := visualdiff.Overlay(tc.after, r, maxPixels)
			if err != nil {
				t.Fatal(err)
			}
			if cfg, err := jpeg.DecodeConfig(bytes.NewReader(overlay)); err != nil || cfg.Width != 160 {
				t.Fatalf("overlay = %+v, %v; want half the page's width", cfg, err)
			}
		})
	}
}

func TestReadRefuses(t *testing.T) {
	if _, err := visualdiff.Read(page(t, 320, 400, 70), 1000); !errors.Is(err, visualdiff.ErrTooLarge) {
		t.Fatalf("a large picture: %v", err)
	}
	if _, err := visualdiff.Read([]byte("not a picture"), maxPixels); err == nil {
		t.Fatal("read text as a picture")
	}
}
