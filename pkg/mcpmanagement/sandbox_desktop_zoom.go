package mcpmanagement

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktopscale"
)

// Zoom (ADR-20261124075005 amendment 19): a screenshot call with zoom
// answers a region of the screen at the screen's own pixels, scaled down
// only to fit api.SandboxDesktopScaleWidth x api.SandboxDesktopScaleHeight,
// so an agent working on a scaled screenshot can read small text. The
// region is in the pixels of the last screenshot, scaled or not as the act
// tool's points are. The crop is made here, from a fresh screenshot, so it
// works with every desktop image.

// desktopZoomArgs is a zoom's region.
type desktopZoomArgs struct {
	X      int `json:"x" jsonschema:"The region's left, in pixels of the last screenshot"`
	Y      int `json:"y" jsonschema:"The region's top, in pixels of the last screenshot"`
	Width  int `json:"width" jsonschema:"The region's width, at least 1"`
	Height int `json:"height" jsonschema:"The region's height, at least 1"`
}

// desktopZoomSourceQuality is the JPEG quality of the screenshot a zoom
// crops: high, as it is cropped and re-encoded, and JPEG, so a busy large
// screen stays within desktopScreenshotMax; desktopZoomQualityDef is a
// zoom's own default.
const (
	desktopZoomSourceQuality = 95
	desktopZoomQualityDef    = 90
)

// zoomSandboxDesktop answers a screenshot call with zoom.
func (m *management) zoomSandboxDesktop(ctx context.Context, a screenshotSandboxDesktopArgs) (any, error) {
	if a.Windows || a.Tree != nil && *a.Tree || a.TreeScope != "" || a.TreeApp != "" {
		return nil, invalid("invalid_argument", "zoom answers a region of the screen only; ask for windows or the tree without it")
	}
	if _, _, err := desktopScreenshotArgv(a.Format, a.Quality); err != nil {
		return nil, err
	}
	argv := []string{"screenshot", "--format", "jpeg", "--quality", fmt.Sprint(desktopZoomSourceQuality), "--base64"}
	shot, err := m.desktopScreenshot(ctx, a.SandboxID, argv, "image/jpeg")
	if err != nil {
		return nil, err
	}
	src, _, err := image.Decode(bytes.NewReader(shot.image.Data))
	if err != nil {
		return nil, invalid("invalid_response", "the desktop answered an unreadable screenshot")
	}
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	// The screen's size only: zoom leaves the last screenshot's scale as it
	// was, for the act tool's points.
	m.desktopScreens.put(a.SandboxID, desktopScreenInfo{w: sw, h: sh})
	z := a.Zoom
	scaled := m.desktopActScaled(a.SandboxID, a.Scale)
	region, ok := desktopscale.ScreenRegion(z.X, z.Y, z.Width, z.Height, sw, sh, scaled)
	if !ok {
		iw, ih := sw, sh
		if scaled {
			iw, ih, _ = desktopscale.Fit(sw, sh)
		}
		return nil, invalid("invalid_argument", fmt.Sprintf("zoom must be a region wholly on the %dx%d screenshot, from 0,0 at its top left", iw, ih))
	}
	img, ok := desktopscale.Crop(src, region, api.SandboxDesktopScaleWidth, api.SandboxDesktopScaleHeight)
	if !ok {
		return nil, invalid("invalid_response", "the desktop's screen changed size; take a screenshot")
	}
	var buf bytes.Buffer
	mime := "image/jpeg"
	if a.Format == "png" {
		mime, err = "image/png", (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img)
	} else {
		quality := a.Quality
		if quality == 0 {
			quality = desktopZoomQualityDef
		}
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	}
	if err != nil {
		return nil, fmt.Errorf("encode the desktop zoom: %w", err)
	}
	return &toolImage{
		// The crop is answered under zoom, not screenshot: the act tool's
		// points stay on the last screenshot, which a zoom does not replace.
		value: map[string]any{"sandbox_id": a.SandboxID,
			"zoom": map[string]any{"x": region.X, "y": region.Y, "width": region.Width, "height": region.Height,
				"image_width": img.Bounds().Dx(), "image_height": img.Bounds().Dy(), "mime_type": mime, "bytes": buf.Len(),
				"screen_width": sw, "screen_height": sh,
				"note": "x, y, width and height are screen pixels; act tool points stay on the last screenshot, not on this image"}},
		image: &mcp.ImageContent{Data: buf.Bytes(), MIMEType: mime},
	}, nil
}
