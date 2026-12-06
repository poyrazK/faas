package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestValidateSandboxBrowserCapture(t *testing.T) {
	for _, tc := range []struct {
		kind string
		c    SandboxBrowserCapture
		want string
	}{
		{kind: SandboxBrowserActionNetwork},
		{kind: SandboxBrowserActionNetwork, c: SandboxBrowserCapture{Limit: 500, After: 9, URLContains: "api/", ErrorsOnly: true}},
		{kind: SandboxBrowserActionNetwork, c: SandboxBrowserCapture{Limit: 501}, want: "limit must be 1-500"},
		{kind: SandboxBrowserActionNetwork, c: SandboxBrowserCapture{After: -1}, want: "after must be"},
		{kind: SandboxBrowserActionNetwork, c: SandboxBrowserCapture{URLContains: strings.Repeat("x", 257)}, want: "url_contains must be at most 256"},
		{kind: SandboxBrowserActionNetwork, c: SandboxBrowserCapture{URLContains: "a\x00b"}, want: "url_contains"},
		{kind: SandboxBrowserActionConsole, c: SandboxBrowserCapture{Level: "error"}},
		{kind: SandboxBrowserActionConsole, c: SandboxBrowserCapture{Level: "loud"}, want: "level must be one of all, warning, error"},
		{kind: SandboxBrowserActionNetworkBody, c: SandboxBrowserCapture{Entry: 3}},
		{kind: SandboxBrowserActionNetworkBody, want: "network_body needs the entry"},
		{kind: SandboxBrowserActionHAR},
		{kind: SandboxBrowserActionHAR, c: SandboxBrowserCapture{Path: "/workspace/out/a.har"}},
		{kind: SandboxBrowserActionHAR, c: SandboxBrowserCapture{Path: "/workspace/a.json"}, want: "path must be"},
		{kind: SandboxBrowserActionHAR, c: SandboxBrowserCapture{Path: "/workspace/../etc/a.har"}, want: "path must be"},
		{kind: SandboxBrowserActionHAR, c: SandboxBrowserCapture{Path: "/workspace/.har"}, want: "path must be"},
		{kind: "snapshot", want: "kind must be one of network, console, network_body, har"},
	} {
		got := ValidateSandboxBrowserCapture(tc.kind, tc.c)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("ValidateSandboxBrowserCapture(%s, %+v) = %q, want %q", tc.kind, tc.c, got, tc.want)
		}
	}
	for _, k := range SandboxBrowserCaptureKinds {
		if !IsSandboxBrowserCaptureKind(k) || !slices.Contains(SandboxBrowserActionKinds, k) {
			t.Errorf("%s is not a browser action kind", k)
		}
	}
	if IsSandboxBrowserCaptureKind("snapshot") {
		t.Error("snapshot is not a capture read")
	}
}

// TestSandboxActionRequestCaptureFields pins the capture fields' JSON
// names on the action body (ADR-20261206083500 §4).
func TestSandboxActionRequestCaptureFields(t *testing.T) {
	var req SandboxActionRequest
	body := `{"kind":"network","limit":5,"after":2,"url_contains":"api","errors_only":true,"level":"error","entry":7,"path":"/workspace/a.har"}`
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	want := SandboxBrowserCapture{Limit: 5, After: 2, URLContains: "api", ErrorsOnly: true, Level: "error", Entry: 7, Path: "/workspace/a.har"}
	if req.SandboxBrowserCapture != want {
		t.Fatalf("decoded %+v, want %+v", req.SandboxBrowserCapture, want)
	}
	out, err := json.Marshal(SandboxActionRequest{Kind: "snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"kind":"snapshot"}` {
		t.Fatalf("an action without capture fields encodes %s", out)
	}
}

// TestGuestCaptureBoundsMatchLimits keeps gregale-browser's capture bounds
// equal to pkg/api's.
func TestGuestCaptureBoundsMatchLimits(t *testing.T) {
	src, err := os.ReadFile("../../images/agent-base/gregale-browser.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("export const CAPTURE_REQUESTS_MAX = %d;", SandboxBrowserCaptureRequestsMax),
		fmt.Sprintf("export const CAPTURE_CONSOLE_MAX = %d;", SandboxBrowserCaptureConsoleMax),
		fmt.Sprintf("const CAPTURE_READ_MAX = %d;", SandboxBrowserCaptureReadMax),
		fmt.Sprintf("const CAPTURE_READ_DEFAULT = %d;", SandboxBrowserCaptureReadDefault),
		fmt.Sprintf("export const CAPTURE_BODY_MAX = %d << 20;", SandboxBrowserCaptureBodyMaxBytes>>20),
		fmt.Sprintf("const CAPTURE_REQUEST_BODY_MAX = %d << 10;", SandboxBrowserCaptureRequestBodyMaxBytes>>10),
		fmt.Sprintf("export const CAPTURE_BODY_READ_MAX = %d << 10;", SandboxBrowserCaptureBodyReadMaxBytes>>10),
		fmt.Sprintf("export const CAPTURE_OUTPUT_MAX = (%d << 10) - (8 << 10);", SandboxTaskOutputMaxBytes>>10),
		fmt.Sprintf("const CAPTURE_BODIES_MAX_MB = %d;", SandboxBrowserCaptureBodiesMaxBytes[len(SandboxBrowserCaptureBodiesMaxBytes)-1]>>20),
		fmt.Sprintf("const CAPTURE_BODIES_DEFAULT_MB = %d;", SandboxBrowserCaptureBodiesMaxBytes[PlanHobby.PlanIndex()]>>20),
		fmt.Sprintf("const CAPTURE_HEADER_MAX = %d;", SandboxBrowserCaptureHeaderMaxChars),
		fmt.Sprintf("const CAPTURE_URL_MAX = %d;", SandboxBrowserCaptureURLMaxChars),
		fmt.Sprintf("const CAPTURE_TEXT_MAX = %d;", SandboxBrowserCaptureTextMaxChars),
		fmt.Sprintf("const CAPTURE_CHILD_BUFFER_DIVISOR = %d;", SandboxBrowserCaptureChildBufferDivisor),
		fmt.Sprintf("const HAR_FREE_RESERVE = %d << 20;", SandboxBrowserCaptureHARFreeReserveBytes>>20),
		fmt.Sprintf("export const CAPTURE_KINDS = ['%s'];", strings.Join(SandboxBrowserCaptureKinds, "', '")),
		fmt.Sprintf("const CAPTURE_LEVELS = ['%s'];", strings.Join(SandboxBrowserConsoleLevels, "', '")),
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gregale-browser.mjs does not hold %q", want)
		}
	}
}

// TestCaptureBodyReadFitsTheOutputCap keeps a network_body answer, base64
// and act's fields included, under vmmd's output cap (ADR-20261206083500
// amendment 1).
func TestCaptureBodyReadFitsTheOutputCap(t *testing.T) {
	if n := base64.StdEncoding.EncodedLen(SandboxBrowserCaptureBodyReadMaxBytes) + 16<<10; n > SandboxTaskOutputMaxBytes {
		t.Fatalf("a %d-byte body read encodes to about %d bytes, over the %d-byte output cap", SandboxBrowserCaptureBodyReadMaxBytes, n,
			SandboxTaskOutputMaxBytes)
	}
}
