// Package desktopscale scales a sandbox desktop's screenshots and tree down
// to the size computer-use models are trained at, and maps points on a
// scaled screenshot back to the screen (ADR-20261124075005 amendments 16
// and 17), and crops a zoom's region at the screen's pixels (amendment 19).
// The MCP desktop tools and the hosted gregale_desktop tool share
// it, so a point means the same pixel through either.
package desktopscale

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Fit is the size a w x h screen is answered at, within
// api.SandboxDesktopScaleWidth x api.SandboxDesktopScaleHeight, and the
// screen pixels per screenshot pixel: 1 for a screen that fits.
func Fit(w, h int) (int, int, float64) {
	return FitWithin(w, h, api.SandboxDesktopScaleWidth, api.SandboxDesktopScaleHeight)
}

// FitWithin is Fit within a maxW x maxH box.
func FitWithin(w, h, maxW, maxH int) (int, int, float64) {
	if w <= 0 || h <= 0 || maxW <= 0 || maxH <= 0 {
		return w, h, 1
	}
	f := math.Max(float64(w)/float64(maxW), float64(h)/float64(maxH))
	if f <= 1 {
		return w, h, 1
	}
	return max(int(math.Round(float64(w)/f)), 1), max(int(math.Round(float64(h)/f)), 1), f
}

// ParseSize reads WIDTHxHEIGHT, such as a desktop's resolution.
func ParseSize(s string) (int, int, bool) {
	ws, hs, ok := strings.Cut(strings.TrimSpace(s), "x")
	w, werr := strconv.Atoi(ws)
	h, herr := strconv.Atoi(hs)
	if !ok || werr != nil || herr != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

// ScreenPoint maps x, y on the scaled screenshot of a w x h screen to the
// screen's pixel at its centre. ok is false for a point off the screenshot.
// A screen that fits is not scaled: its points pass as they are, for the
// screen's own checks.
func ScreenPoint(x, y, w, h int) (int, int, bool) {
	iw, ih, f := Fit(w, h)
	if f == 1 {
		return x, y, true
	}
	if x < 0 || y < 0 || x >= iw || y >= ih {
		return 0, 0, false
	}
	return min(int(math.Round((float64(x)+0.5)*f-0.5)), w-1), min(int(math.Round((float64(y)+0.5)*f-0.5)), h-1), true
}

// Region is a zoom's region on the screen, in screen pixels.
type Region struct {
	X, Y, Width, Height int
}

// String is the region as the screenshot endpoint's crop takes it,
// X,Y,WIDTH,HEIGHT.
func (r Region) String() string {
	return fmt.Sprintf("%d,%d,%d,%d", r.X, r.Y, r.Width, r.Height)
}

// Within says r is non-empty and wholly on a w x h image. It compares
// without adding to r's fields, so huge ones cannot wrap past the check.
func (r Region) Within(w, h int) bool {
	return r.X >= 0 && r.Y >= 0 && r.Width >= 1 && r.Height >= 1 && r.Width <= w && r.Height <= h &&
		r.X <= w-r.Width && r.Y <= h-r.Height
}

// ScreenRegion maps a zoom's region, x, y, w and h in the pixels of a
// screenshot of the sw x sh screen (scaled when scaled says so), to the
// screen's pixels it covers. ok is false for a region that is empty or not
// wholly on the screenshot (ADR-20261124075005 amendment 19).
func ScreenRegion(x, y, w, h, sw, sh int, scaled bool) (Region, bool) {
	iw, ih, f := Fit(sw, sh)
	if !scaled {
		iw, ih, f = sw, sh, 1
	}
	if !(Region{X: x, Y: y, Width: w, Height: h}).Within(iw, ih) {
		return Region{}, false
	}
	x0, y0 := int(math.Floor(float64(x)*f)), int(math.Floor(float64(y)*f))
	x1, y1 := min(int(math.Ceil(float64(x+w)*f)), sw), min(int(math.Ceil(float64(y+h)*f)), sh)
	return Region{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}, true
}

// ParseRegion reads X,Y,WIDTH,HEIGHT.
func ParseRegion(s string) (Region, bool) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return Region{}, false
	}
	var v [4]int
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return Region{}, false
		}
		v[i] = n
	}
	r := Region{X: v[0], Y: v[1], Width: v[2], Height: v[3]}
	if r.X < 0 || r.Y < 0 || r.Width < 1 || r.Height < 1 {
		return Region{}, false
	}
	return r, true
}

// Crop is src's region r, scaled down to fit maxW x maxH when larger: a
// zoom shows the screen's pixels, never enlarged. ok is false when r is
// not wholly on src.
func Crop(src image.Image, r Region, maxW, maxH int) (image.Image, bool) {
	b := src.Bounds()
	if !r.Within(b.Dx(), b.Dy()) {
		return nil, false
	}
	rect := image.Rect(b.Min.X+r.X, b.Min.Y+r.Y, b.Min.X+r.X+r.Width, b.Min.Y+r.Y+r.Height)
	sub := image.NewRGBA(image.Rect(0, 0, r.Width, r.Height))
	draw.Draw(sub, sub.Bounds(), src, rect.Min, draw.Src)
	iw, ih, f := FitWithin(r.Width, r.Height, maxW, maxH)
	if f == 1 {
		return sub, true
	}
	return Downscale(sub, iw, ih), true
}

// OffScreenshot is the refusal for a point off the scaled screenshot of a
// w x h screen; what names the fields, such as "x and y".
func OffScreenshot(what string, w, h int) string {
	iw, ih, _ := Fit(w, h)
	return fmt.Sprintf("%s must be pixels on the %dx%d screenshot, from 0,0 at its top left", what, iw, ih)
}

// Downscale scales src down to w x h, averaging each destination pixel's
// area of it.
func Downscale(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	rgba, ok := src.(*image.RGBA)
	if !ok || b.Min != (image.Point{}) {
		rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	}
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for dy := range h {
		y0, y1 := dy*sh/h, max((dy+1)*sh/h, dy*sh/h+1)
		for dx := range w {
			x0, x1 := dx*sw/w, max((dx+1)*sw/w, dx*sw/w+1)
			var r, g, bl, a, n uint32
			for y := y0; y < y1; y++ {
				row := rgba.Pix[y*rgba.Stride+x0*4 : y*rgba.Stride+x1*4]
				for i := 0; i < len(row); i += 4 {
					r, g, bl, a = r+uint32(row[i]), g+uint32(row[i+1]), bl+uint32(row[i+2]), a+uint32(row[i+3])
					n++
				}
			}
			o := dy*dst.Stride + dx*4
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), uint8(a/n) //nolint:gosec // G115: averages of bytes.
		}
	}
	return dst
}

// elementPoint is a point gregale-desktop's element command reports: the
// pixel its mouse click went to, or the element's centre off the screen.
var elementPoint = regexp.MustCompile(`(clicked at|centre) (-?\d+),(-?\d+)`)

// ElementOutput rewrites the points in an element command's output or
// error from the w x h screen's pixels to its scaled screenshot's.
func ElementOutput(text string, w, h int) string {
	_, _, f := Fit(w, h)
	if f == 1 {
		return text
	}
	scale := func(s string) string {
		v, _ := strconv.Atoi(s)
		return strconv.Itoa(int(math.Round(float64(v) / f)))
	}
	return elementPoint.ReplaceAllStringFunc(text, func(m string) string {
		p := elementPoint.FindStringSubmatch(m)
		return p[1] + " " + scale(p[2]) + "," + scale(p[3])
	})
}

var (
	// treeBox is a tree line's box: after its indent, [ref], role and
	// JSON-quoted name (gregale-desktop's tree_line), so text in a name or
	// value is never taken for one. A box may start off the screen's left
	// or top.
	treeBox    = regexp.MustCompile(`(?m)^( *\[\d+\] [^"\n]*"(?:[^"\\\n]|\\.)*") @(-?\d+),(-?\d+) (\d+)x(\d+)`)
	treeScreen = regexp.MustCompile(`^screen (\d+)x(\d+)`)
)

// Tree rewrites a gregale-desktop tree's positions and sizes from the
// w x h screen's pixels to its scaled screenshot's, so an agent can click
// by them. A tree that starts with its own "screen WxH" line is scaled for
// that screen, the one it was read from.
func Tree(tree string, w, h int) string {
	if m := treeScreen.FindStringSubmatch(tree); m != nil {
		w, _ = strconv.Atoi(m[1])
		h, _ = strconv.Atoi(m[2])
	}
	iw, ih, f := Fit(w, h)
	if f == 1 {
		return tree
	}
	scale := func(s string) string {
		v, _ := strconv.Atoi(s)
		return strconv.Itoa(int(math.Round(float64(v) / f)))
	}
	tree = treeScreen.ReplaceAllString(tree, fmt.Sprintf("screen %dx%d", iw, ih))
	return treeBox.ReplaceAllStringFunc(tree, func(m string) string {
		p := treeBox.FindStringSubmatch(m)
		return p[1] + " @" + scale(p[2]) + "," + scale(p[3]) + " " + scale(p[4]) + "x" + scale(p[5])
	})
}
