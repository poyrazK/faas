package mcpmanagement

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
)

// Scaled screenshots (ADR-20261124075005 amendment 16). A desktop larger than
// SandboxDesktopMCPScaleWidth x SandboxDesktopMCPScaleHeight is answered
// scaled down to fit it, as computer-use models are trained at about that
// size and the model API would shrink a larger image itself, leaving the
// model's coordinates off the screen's. Act calls give x and y in the
// screenshot's pixels and the tools map them back to the screen's. scale
// false answers the screen as it is and takes screen pixels.

// desktopFit is the size a w x h screen is answered at, and the screen
// pixels per screenshot pixel.
func desktopFit(w, h int) (int, int, float64) {
	f := math.Max(float64(w)/api.SandboxDesktopMCPScaleWidth, float64(h)/api.SandboxDesktopMCPScaleHeight)
	if f <= 1 {
		return w, h, 1
	}
	return int(math.Round(float64(w) / f)), int(math.Round(float64(h) / f)), f
}

// desktopScaled is a screenshot call's scale field: true unless it says
// false.
func desktopScaled(scale *bool) bool { return scale == nil || *scale }

// desktopActScaled is an act call's scale field. Unset, it follows the
// desktop's last screenshot, so an agent that asked for full-size
// screenshots gives points in screen pixels without saying so again.
func (m *management) desktopActScaled(id string, scale *bool) bool {
	if scale != nil {
		return *scale
	}
	if s, ok := m.desktopScreens.get(id); ok && s.answered {
		return s.scaled
	}
	return true
}

// desktopAnswerScreen remembers shot's screen size and whether it was
// answered scaled and, with scale, scales shot down to the fit size. It
// returns the screen size.
func (m *management) desktopAnswerScreen(id string, shot *desktopShot, scale bool, quality int) (int, int, error) {
	s, _ := shot.value["screenshot"].(map[string]any)
	w, _ := s["width"].(int)
	h, _ := s["height"].(int)
	if w > 0 && h > 0 {
		m.desktopScreens.put(id, desktopScreenInfo{w: w, h: h, answered: true, scaled: scale})
	}
	// A screen that fits is answered as it came, without decoding it.
	if _, _, f := desktopFit(w, h); scale && f != 1 {
		if err := scaleDesktopShot(shot, quality); err != nil {
			return 0, 0, err
		}
	}
	return w, h, nil
}

// desktopScaleActPoints maps an act call's points from the scaled
// screenshot's pixels to the screen's (amendment 16).
func (m *management) desktopScaleActPoints(ctx context.Context, a *actSandboxDesktopArgs) error {
	if !m.desktopActScaled(a.SandboxID, a.Scale) || (a.X == nil && a.ToX == nil) {
		return nil
	}
	w, h, err := m.desktopScreen(ctx, a.SandboxID)
	if err != nil {
		return err
	}
	if a.X, a.Y, err = desktopScalePoint(a.X, a.Y, w, h, "x and y"); err != nil {
		return err
	}
	a.ToX, a.ToY, err = desktopScalePoint(a.ToX, a.ToY, w, h, "to_x and to_y")
	return err
}

// scaleDesktopTreeValue rewrites value's tree, if it has one, for a scaled
// screenshot of the w x h screen.
func scaleDesktopTreeValue(value map[string]any, w, h int) {
	if tree, ok := value["tree"].(string); ok {
		value["tree"] = scaleDesktopTree(tree, w, h)
	}
}

// desktopScreenCacheMax bounds the remembered screens; past it the cache
// starts over, and a desktop's next act asks its screen size again.
const desktopScreenCacheMax = 4096

// desktopScreenCache remembers each desktop's screen size (a desktop's
// resolution is fixed when it starts) and whether its last screenshot was
// answered scaled.
type desktopScreenCache struct {
	mu      sync.Mutex
	screens map[string]desktopScreenInfo
}

// desktopScreenInfo is one desktop's screen; answered says a screenshot
// was answered, and scaled whether it was asked for scaled.
type desktopScreenInfo struct {
	w, h             int
	answered, scaled bool
}

func (c *desktopScreenCache) get(id string) (desktopScreenInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.screens[id]
	return s, ok
}

func (c *desktopScreenCache) put(id string, s desktopScreenInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.screens == nil || len(c.screens) >= desktopScreenCacheMax {
		c.screens = map[string]desktopScreenInfo{}
	}
	if !s.answered {
		old := c.screens[id]
		s.answered, s.scaled = old.answered, old.scaled
	}
	c.screens[id] = s
}

// desktopScreen is a desktop's screen size, remembered or asked for with
// gregale-desktop size.
func (m *management) desktopScreen(ctx context.Context, id string) (int, int, error) {
	if s, ok := m.desktopScreens.get(id); ok {
		return s.w, s.h, nil
	}
	out, err := m.desktopRun(ctx, id, []string{"size"}, desktopTextOutputMax)
	if err != nil {
		return 0, 0, err
	}
	ws, hs, ok := strings.Cut(strings.TrimSpace(out), "x")
	w, werr := strconv.Atoi(ws)
	h, herr := strconv.Atoi(hs)
	if !ok || werr != nil || herr != nil || w <= 0 || h <= 0 {
		return 0, 0, invalid("invalid_response", "the desktop answered an unreadable screen size")
	}
	m.desktopScreens.put(id, desktopScreenInfo{w: w, h: h})
	return w, h, nil
}

// desktopScalePoint maps an act call's x and y from screenshot pixels to
// the w x h screen's.
func desktopScalePoint(x, y *int, w, h int, what string) (*int, *int, error) {
	if x == nil || y == nil {
		return x, y, nil
	}
	iw, ih, f := desktopFit(w, h)
	if f == 1 {
		return x, y, nil
	}
	if *x < 0 || *y < 0 || *x >= iw || *y >= ih {
		return nil, nil, invalid("invalid_argument", fmt.Sprintf("%s must be pixels on the %dx%d screenshot, from 0,0 at its top left", what, iw, ih))
	}
	sx := min(int(math.Round((float64(*x)+0.5)*f-0.5)), w-1)
	sy := min(int(math.Round((float64(*y)+0.5)*f-0.5)), h-1)
	return &sx, &sy, nil
}

// scaleDesktopShot scales a screenshot of a screen larger than the fit
// size down to it, re-encoded as it came (JPEG at quality, or PNG), and
// records both sizes in its answer.
func scaleDesktopShot(shot *desktopShot, quality int) error {
	src, _, err := image.Decode(bytes.NewReader(shot.image.Data))
	if err != nil {
		return invalid("invalid_response", "the desktop answered an unreadable screenshot")
	}
	b := src.Bounds()
	iw, ih, f := desktopFit(b.Dx(), b.Dy())
	if f == 1 {
		return nil
	}
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	dst := boxDownscale(rgba, iw, ih)
	var buf bytes.Buffer
	if shot.image.MIMEType == "image/png" {
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, dst)
	} else {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality})
	}
	if err != nil {
		return fmt.Errorf("scale the desktop screenshot: %w", err)
	}
	shot.image.Data = buf.Bytes()
	if s, ok := shot.value["screenshot"].(map[string]any); ok {
		s["width"], s["height"], s["bytes"] = iw, ih, buf.Len()
		s["screen_width"], s["screen_height"] = b.Dx(), b.Dy()
	}
	return nil
}

// boxDownscale averages each destination pixel's area of src.
func boxDownscale(src *image.RGBA, w, h int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for dy := range h {
		y0, y1 := dy*sh/h, max((dy+1)*sh/h, dy*sh/h+1)
		for dx := range w {
			x0, x1 := dx*sw/w, max((dx+1)*sw/w, dx*sw/w+1)
			var r, g, bl, a, n uint32
			for y := y0; y < y1; y++ {
				row := src.Pix[y*src.Stride+x0*4 : y*src.Stride+x1*4]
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

var (
	// desktopTreeBox is a tree line's box: after its indent, [ref], role and
	// JSON-quoted name (gregale-desktop's tree_line), so text in a name or
	// value is never taken for one. A box may start off the screen's left or
	// top.
	desktopTreeBox    = regexp.MustCompile(`(?m)^( *\[\d+\] [^"\n]*"(?:[^"\\\n]|\\.)*") @(-?\d+),(-?\d+) (\d+)x(\d+)`)
	desktopTreeScreen = regexp.MustCompile(`^screen (\d+)x(\d+)`)
)

// scaleDesktopTree rewrites a tree's positions and sizes from the w x h
// screen's pixels to the scaled screenshot's, so an agent can click by them.
func scaleDesktopTree(tree string, w, h int) string {
	iw, ih, f := desktopFit(w, h)
	if f == 1 {
		return tree
	}
	scale := func(s string) string {
		v, _ := strconv.Atoi(s)
		return strconv.Itoa(int(math.Round(float64(v) / f)))
	}
	tree = desktopTreeScreen.ReplaceAllString(tree, fmt.Sprintf("screen %dx%d", iw, ih))
	return desktopTreeBox.ReplaceAllStringFunc(tree, func(m string) string {
		p := desktopTreeBox.FindStringSubmatch(m)
		return p[1] + " @" + scale(p[2]) + "," + scale(p[3]) + " " + scale(p[4]) + "x" + scale(p[5])
	})
}
