package desktopscale

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// TextMatch is one place gregale-desktop find-text or click-text found a
// text on the screen (ADR-20261124075005 amendment 25): its box and middle
// in pixels from the top left, the words it read there, their mean OCR
// confidence (0-100) and whether they are the whole label the text names.
type TextMatch struct {
	Text       string `json:"text"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	CenterX    int    `json:"center_x"`
	CenterY    int    `json:"center_y"`
	Confidence int    `json:"confidence"`
	Exact      bool   `json:"exact"`
}

// TextAnswer is find-text's or click-text's JSON line: the text asked for,
// the screen it was read from, and the matches or the one place clicked.
type TextAnswer struct {
	Query   string      `json:"query"`
	Screen  string      `json:"screen,omitempty"`
	Matches []TextMatch `json:"matches,omitempty"`
	More    int         `json:"more,omitempty"`
	Clicked *TextMatch  `json:"clicked,omitempty"`
}

// ParseTextAnswer reads a find-text or click-text line, or false.
func ParseTextAnswer(out string) (TextAnswer, bool) {
	var a TextAnswer
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &a) != nil || a.Query == "" {
		return TextAnswer{}, false
	}
	return a, true
}

// TextOutput rewrites a find-text or click-text answer's boxes from screen
// pixels to the scaled screenshot's, so an agent clicks them as it clicks
// the screenshot. The answer's own "screen" is the size it is scaled for,
// else w x h. Output that is not such an answer comes back unchanged.
func TextOutput(out string, w, h int) string {
	a, ok := ParseTextAnswer(out)
	if !ok {
		return out
	}
	if sw, sh, ok := ParseSize(a.Screen); ok {
		w, h = sw, sh
	}
	iw, ih, f := Fit(w, h)
	if f == 1 {
		return out
	}
	one := func(m TextMatch) TextMatch {
		m.X, m.Y = scaled(m.X, f), scaled(m.Y, f)
		m.Width, m.Height = max(scaled(m.Width, f), 1), max(scaled(m.Height, f), 1)
		m.CenterX, m.CenterY = scaled(m.CenterX, f), scaled(m.CenterY, f)
		return m
	}
	for i, m := range a.Matches {
		a.Matches[i] = one(m)
	}
	if a.Clicked != nil {
		c := one(*a.Clicked)
		a.Clicked = &c
	}
	a.Screen = strconv.Itoa(iw) + "x" + strconv.Itoa(ih)
	b, err := json.Marshal(a)
	if err != nil {
		return out
	}
	return string(b)
}

func scaled(v int, f float64) int { return int(math.Round(float64(v) / f)) }

// textPlace is a place a click-text refusal names, after the quoted text
// found there: 'Save' at (X, Y).
var textPlace = regexp.MustCompile(`(['"]) at \((\d+), (\d+)\)`)

// TextError rewrites the places a click-text refusal names from the
// w x h screen's pixels to its scaled screenshot's.
func TextError(text string, w, h int) string {
	_, _, f := Fit(w, h)
	if f == 1 {
		return text
	}
	return textPlace.ReplaceAllStringFunc(text, func(m string) string {
		p := textPlace.FindStringSubmatch(m)
		x, _ := strconv.Atoi(p[2])
		y, _ := strconv.Atoi(p[3])
		return p[1] + " at (" + strconv.Itoa(scaled(x, f)) + ", " + strconv.Itoa(scaled(y, f)) + ")"
	})
}
