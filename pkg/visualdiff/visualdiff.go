// Package visualdiff compares two pictures of one page (ADR-20261229210000).
// It works on the average color of 8 by 8 pixel blocks, the unit JPEG itself
// uses, so a picture saved at another quality is not a difference.
package visualdiff

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
)

const (
	block = 8
	// How far the averages of two blocks may be apart, of 255.
	tolerance = 5
	// overlayScale is how many source pixels one overlay pixel covers.
	overlayScale = 2
)

// ErrTooLarge is a picture with more pixels than the caller allows.
var ErrTooLarge = errors.New("the picture is too large to compare")

// Grid is a picture reduced to its blocks' average colors.
type Grid struct {
	w, h   int // In blocks.
	blocks [][3]uint8
}

// Read reduces a JPEG of at most maxPixels.
func Read(raw []byte, maxPixels int64) (Grid, error) {
	img, err := decode(raw, maxPixels)
	if err != nil {
		return Grid{}, err
	}
	return reduce(img), nil
}

// decode checks the header's size first: decoding allocates for every pixel
// the header claims.
func decode(raw []byte, maxPixels int64) (image.Image, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("read picture size: %w", err)
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxPixels {
		return nil, ErrTooLarge
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode picture: %w", err)
	}
	return img, nil
}

func reduce(img image.Image) Grid {
	b := img.Bounds()
	g := Grid{w: (b.Dx() + block - 1) / block, h: (b.Dy() + block - 1) / block}
	g.blocks = make([][3]uint8, g.w*g.h)
	ycc, isYCC := img.(*image.YCbCr)
	for by := range g.h {
		for bx := range g.w {
			var sum [3]int
			n := 0
			for y := b.Min.Y + by*block; y < min(b.Min.Y+(by+1)*block, b.Max.Y); y++ {
				for x := b.Min.X + bx*block; x < min(b.Min.X+(bx+1)*block, b.Max.X); x++ {
					var c color.YCbCr
					if isYCC {
						c = ycc.YCbCrAt(x, y)
					} else {
						c = color.YCbCrModel.Convert(img.At(x, y)).(color.YCbCr)
					}
					sum[0], sum[1], sum[2] = sum[0]+int(c.Y), sum[1]+int(c.Cb), sum[2]+int(c.Cr)
					n++
				}
			}
			for i := range sum {
				g.blocks[by*g.w+bx][i] = uint8(sum[i] / n)
			}
		}
	}
	return g
}

// differs reports whether the block at x, y is not the same in both. A block
// only one of them has differs.
func differs(a, b Grid, x, y int) bool {
	inA, inB := x < a.w && y < a.h, x < b.w && y < b.h
	if !inA || !inB {
		return inA != inB
	}
	p, q := a.blocks[y*a.w+x], b.blocks[y*b.w+x]
	for i := range p {
		if d := int(p[i]) - int(q[i]); d > tolerance || d < -tolerance {
			return true
		}
	}
	return false
}

// Result is where two pictures differ.
type Result struct {
	Changed, Total int // Blocks.
	w, h           int
	mask           []bool
}

// Percent is the share of the page that changed.
func (r Result) Percent() float64 {
	if r.Total == 0 {
		return 0
	}
	return 100 * float64(r.Changed) / float64(r.Total)
}

// Over reports whether more than limit hundredths of a percent changed.
func (r Result) Over(limit int) bool {
	return int64(r.Changed)*10_000 > int64(limit)*int64(r.Total)
}

// Compare finds what changed from before to after. again is a second picture
// of the page in after: what differs between those two moves by itself, and
// is left out with the blocks around it.
func Compare(before, after, again Grid) Result {
	r := Result{w: max(before.w, after.w), h: max(before.h, after.h)}
	r.Total = r.w * r.h
	r.mask = make([]bool, r.Total)
	moving := make([]bool, r.Total)
	for y := range r.h {
		for x := range r.w {
			if differs(after, again, x, y) {
				for ny := max(0, y-1); ny <= min(r.h-1, y+1); ny++ {
					for nx := max(0, x-1); nx <= min(r.w-1, x+1); nx++ {
						moving[ny*r.w+nx] = true
					}
				}
			}
		}
	}
	for y := range r.h {
		for x := range r.w {
			if i := y*r.w + x; !moving[i] && differs(before, after, x, y) {
				r.mask[i] = true
				r.Changed++
			}
		}
	}
	return r
}

// Overlay is the after picture at half size, faded, with what changed in red.
func Overlay(after []byte, r Result, maxPixels int64) ([]byte, error) {
	img, err := decode(after, maxPixels)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, r.w*block/overlayScale, r.h*block/overlayScale))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	for y := range out.Rect.Dy() {
		for x := range out.Rect.Dx() {
			sx, sy := x*overlayScale, y*overlayScale
			c := color.RGBA{R: 255, G: 255, B: 255, A: 255}
			if sx < b.Dx() && sy < b.Dy() {
				c = color.RGBAModel.Convert(img.At(b.Min.X+sx, b.Min.Y+sy)).(color.RGBA)
			}
			if r.mask[(sy/block)*r.w+sx/block] {
				c = color.RGBA{R: 255 - (255-c.R)/3, G: c.G / 3, B: c.B / 3, A: 255}
			} else {
				c = color.RGBA{R: 255 - (255-c.R)/3, G: 255 - (255-c.G)/3, B: 255 - (255-c.B)/3, A: 255}
			}
			out.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 70}); err != nil {
		return nil, fmt.Errorf("encode picture: %w", err)
	}
	return buf.Bytes(), nil
}
