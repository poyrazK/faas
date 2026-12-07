package mcpmanagement

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"sync"

	"github.com/onebox-faas/faas/pkg/desktopscale"
)

// Scaled screenshots (ADR-20261124075005 amendment 16). A desktop larger than
// SandboxDesktopScaleWidth x SandboxDesktopScaleHeight is answered
// scaled down to fit it, as computer-use models are trained at about that
// size and the model API would shrink a larger image itself, leaving the
// model's coordinates off the screen's. Act calls give x and y in the
// screenshot's pixels and the tools map them back to the screen's. scale
// false answers the screen as it is and takes screen pixels.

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
	if _, _, f := desktopscale.Fit(w, h); scale && f != 1 {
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
		value["tree"] = desktopscale.Tree(tree, w, h)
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
	w, h, ok := desktopscale.ParseSize(out)
	if !ok {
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
	sx, sy, ok := desktopscale.ScreenPoint(*x, *y, w, h)
	if !ok {
		return nil, nil, invalid("invalid_argument", desktopscale.OffScreenshot(what, w, h))
	}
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
	iw, ih, f := desktopscale.Fit(b.Dx(), b.Dy())
	if f == 1 {
		return nil
	}
	dst := desktopscale.Downscale(src, iw, ih)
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
