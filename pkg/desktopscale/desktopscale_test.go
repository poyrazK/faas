// adr: 20261124075005
package desktopscale

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func TestFit(t *testing.T) {
	for _, c := range []struct{ w, h, iw, ih int }{
		{1024, 768, 1024, 768}, {1280, 800, 1280, 800}, {1920, 1080, 1280, 720},
		{1440, 900, 1280, 800}, {1280, 1024, 1000, 800}, {1600, 1200, 1067, 800},
	} {
		if iw, ih, _ := Fit(c.w, c.h); iw != c.iw || ih != c.ih {
			t.Errorf("Fit(%d, %d) = %dx%d, want %dx%d", c.w, c.h, iw, ih, c.iw, c.ih)
		}
	}
	if iw, ih, _ := FitWithin(1920, 1080, 640, 640); iw != 640 || ih != 360 {
		t.Errorf("FitWithin = %dx%d", iw, ih)
	}
}

func TestScreenPoint(t *testing.T) {
	for _, c := range []struct{ x, y, sx, sy int }{{0, 0, 0, 0}, {640, 360, 960, 540}, {1279, 719, 1919, 1079}} {
		if sx, sy, ok := ScreenPoint(c.x, c.y, 1920, 1080); !ok || sx != c.sx || sy != c.sy {
			t.Errorf("(%d,%d) -> (%d,%d) %v, want (%d,%d)", c.x, c.y, sx, sy, ok, c.sx, c.sy)
		}
	}
	if _, _, ok := ScreenPoint(1280, 5, 1920, 1080); ok {
		t.Fatal("a point off the screenshot mapped")
	}
	// A screen that fits is not scaled: points are screen pixels.
	if x, y, ok := ScreenPoint(1000, 700, 1024, 768); !ok || x != 1000 || y != 700 {
		t.Fatalf("unscaled = %d %d %v", x, y, ok)
	}
}

func TestScreenRegion(t *testing.T) {
	// On a 1920x1080 screen's 1280x720 screenshot, a region covers 1.5x
	// its pixels, rounded outward.
	if r, ok := ScreenRegion(100, 50, 101, 21, 1920, 1080, true); !ok || r != (Region{150, 75, 152, 32}) {
		t.Fatalf("scaled = %+v %v", r, ok)
	}
	if r, ok := ScreenRegion(1000, 700, 280, 20, 1920, 1080, true); !ok || r != (Region{1500, 1050, 420, 30}) {
		t.Fatalf("bottom right = %+v %v", r, ok)
	}
	if r, ok := ScreenRegion(1800, 1000, 120, 80, 1920, 1080, false); !ok || r != (Region{1800, 1000, 120, 80}) {
		t.Fatalf("unscaled = %+v %v", r, ok)
	}
	for _, c := range [][4]int{{1200, 0, 100, 10}, {0, 0, 0, 10}, {-1, 0, 5, 5}, {0, 700, 10, 30}, {math.MaxInt, 0, 1, 1}, {0, 0, math.MaxInt, 1}} {
		if _, ok := ScreenRegion(c[0], c[1], c[2], c[3], 1920, 1080, true); ok {
			t.Errorf("region %v accepted", c)
		}
	}
}

func TestParseRegionAndCrop(t *testing.T) {
	r, ok := ParseRegion("10,20,30,40")
	if !ok || r != (Region{10, 20, 30, 40}) || r.String() != "10,20,30,40" {
		t.Fatalf("ParseRegion = %+v %v", r, ok)
	}
	for _, s := range []string{"", "1,2,3", "1,2,0,4", "-1,2,3,4", "a,b,c,d"} {
		if _, ok := ParseRegion(s); ok {
			t.Errorf("ParseRegion(%q) ok", s)
		}
	}
	src := image.NewRGBA(image.Rect(0, 0, 100, 50))
	src.Set(10, 20, color.RGBA{255, 0, 0, 255})
	img, ok := Crop(src, Region{10, 20, 30, 10}, 1280, 800)
	if !ok || img.Bounds().Dx() != 30 || img.Bounds().Dy() != 10 {
		t.Fatalf("crop = %v %v", img.Bounds(), ok)
	}
	if got := color.RGBAModel.Convert(img.At(0, 0)); got != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("crop's top left = %v", got)
	}
	// Larger than the cap: scaled down to fit it, never enlarged.
	if img, ok := Crop(src, Region{0, 0, 100, 50}, 50, 50); !ok || img.Bounds().Dx() != 50 || img.Bounds().Dy() != 25 {
		t.Fatalf("capped crop = %v %v", img.Bounds(), ok)
	}
	if _, ok := Crop(src, Region{math.MaxInt, 0, 1, 1}, 1280, 800); ok {
		t.Fatal("a huge region was cropped")
	}
	if _, ok := Crop(src, Region{90, 0, 20, 10}, 1280, 800); ok {
		t.Fatal("a region off the image was cropped")
	}
}

func TestParseSize(t *testing.T) {
	if w, h, ok := ParseSize(" 1920x1080\n"); !ok || w != 1920 || h != 1080 {
		t.Fatalf("ParseSize = %d %d %v", w, h, ok)
	}
	for _, s := range []string{"", "1920", "0x5", "axb", "-1x5"} {
		if _, _, ok := ParseSize(s); ok {
			t.Errorf("ParseSize(%q) ok", s)
		}
	}
}

func TestDownscaleAverages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := range 4 {
		for y := range 2 {
			v := uint8(0)
			if x%2 == 1 {
				v = 200
			}
			src.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	if got := Downscale(src, 2, 1).RGBAAt(0, 0); got != (color.RGBA{100, 100, 100, 255}) {
		t.Fatalf("pixel = %v", got)
	}
	// A non-RGBA image, such as a decoded JPEG, is converted first.
	gray := image.NewGray(image.Rect(0, 0, 4, 4))
	for i := range gray.Pix {
		gray.Pix[i] = 80
	}
	if got := Downscale(gray, 2, 2).RGBAAt(1, 1); got != (color.RGBA{80, 80, 80, 255}) {
		t.Fatalf("gray pixel = %v", got)
	}
}

func TestTree(t *testing.T) {
	tree := "screen 1920x1080, 2 elements\n[1] frame \"Page\" @0,0 1920x1080\n  [2] button \"Go\" @960,540 90x30 actions=press\n"
	want := "screen 1280x720, 2 elements\n[1] frame \"Page\" @0,0 1280x720\n  [2] button \"Go\" @640,360 60x20 actions=press\n"
	if got := Tree(tree, 1920, 1080); got != want {
		t.Fatalf("tree =\n%s\nwant\n%s", got, want)
	}
	// A box partly off the screen's left is scaled too; text in a name or
	// value that looks like a box is not.
	tree = "    [3] push button \"Save @300,150 90x30\" @-12,40 300x21 value=\"meet @300,150 1200x900\" focused\n" +
		"  [4] text \"say \\\"hi\\\" @3,3 3x3\"\n"
	want = "    [3] push button \"Save @300,150 90x30\" @-8,27 200x14 value=\"meet @300,150 1200x900\" focused\n" +
		"  [4] text \"say \\\"hi\\\" @3,3 3x3\"\n"
	if got := Tree(tree, 1920, 1080); got != want {
		t.Fatalf("tree =\n%s\nwant\n%s", got, want)
	}
	// A tree read from another screen than the one given is scaled for its
	// own.
	tree = "screen 1024x768, 1 elements\n[1] button \"Go\" @960,540 90x30\n"
	if got := Tree(tree, 1920, 1080); got != tree {
		t.Fatalf("a fitting tree was scaled: %s", got)
	}
}

func TestElementOutput(t *testing.T) {
	for in, want := range map[string]string{
		"push button \"Save\": clicked at 1500,900":       "push button \"Save\": clicked at 1000,600",
		"the element's centre 2100,-30 is off the screen": "the element's centre 1400,-20 is off the screen",
		"done": "done",
	} {
		if got := ElementOutput(in, 1920, 1080); got != want {
			t.Errorf("ElementOutput(%q) = %q, want %q", in, got, want)
		}
	}
	if got := ElementOutput("clicked at 1000,700", 1024, 768); got != "clicked at 1000,700" {
		t.Fatalf("a fitting screen's output = %q", got)
	}
}
