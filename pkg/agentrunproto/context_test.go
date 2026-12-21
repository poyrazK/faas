package agentrunproto_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

func TestValidContextImageKey(t *testing.T) {
	const acct = "11111111-1111-1111-1111-111111111111"
	digest := strings.Repeat("ab", 32)
	src := agentrunproto.ContextImageKey(acct, agentrunproto.ContextImageSource, digest)
	cases := []struct {
		name          string
		key, acc, kin string
		want          bool
	}{
		{"source image", src, acct, agentrunproto.ContextImageSource, true},
		{"deps image", agentrunproto.ContextImageKey(acct, agentrunproto.ContextImageDeps, digest), acct, agentrunproto.ContextImageDeps, true},
		{"package image", agentrunproto.ContextImageKey(acct, agentrunproto.ContextImagePackages, digest), acct, agentrunproto.ContextImagePackages, true},
		{"another account", src, "22222222-2222-2222-2222-222222222222", agentrunproto.ContextImageSource, false},
		{"another kind", src, acct, agentrunproto.ContextImageDeps, false},
		{"unknown kind", "agent-contexts/" + acct + "/images/x/" + digest + ".ext4", acct, "x", false},
		{"an archive", "agent-contexts/" + acct + "/archives/" + digest + ".tar.gz", acct, agentrunproto.ContextImageSource, false},
		{"path escape", "agent-contexts/" + acct + "/images/src/../../x.ext4", acct, agentrunproto.ContextImageSource, false},
		{"upper-case digest", agentrunproto.ContextImageKey(acct, agentrunproto.ContextImageSource, strings.ToUpper(digest)), acct, agentrunproto.ContextImageSource, false},
		{"input image", agentrunproto.InputImageKey(acct, digest), acct, agentrunproto.ContextImageSource, false},
		{"empty", "", acct, agentrunproto.ContextImageSource, false},
		{"no account", src, "", agentrunproto.ContextImageSource, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentrunproto.ValidContextImageKey(tc.key, tc.acc, tc.kin); got != tc.want {
				t.Fatalf("ValidContextImageKey(%q) = %v, want %v", tc.key, got, tc.want)
			}
		})
	}
}

func TestRequestTakesAContextOrACheckout(t *testing.T) {
	req := agentrunproto.Request{Version: agentrunproto.Version, RunID: "r1", Command: []string{"/bin/true"}, TimeoutSec: 60,
		Context: &agentrunproto.Context{Deps: true}}
	if err := req.Validate(); err != nil {
		t.Fatalf("a context alone: %v", err)
	}
	req.Checkout = &agentrunproto.Checkout{SHA256: strings.Repeat("a", 64), Bytes: 1, MaxExtractedBytes: 1, MaxEntries: 1}
	if err := req.Validate(); !errors.Is(err, agentrunproto.ErrInvalidRequest) {
		t.Fatalf("a context with a checkout: %v", err)
	}
}

// The package image follows the context drives that are attached.
func TestContextPackagesDrive(t *testing.T) {
	if got := (agentrunproto.Context{Packages: true}).PackagesDrive(); got != agentrunproto.ContextDepsDrive {
		t.Fatalf("without deps the package image is drive %d", got)
	}
	if got := (agentrunproto.Context{Deps: true, Packages: true}).PackagesDrive(); got != agentrunproto.ContextDepsDrive+1 {
		t.Fatalf("with deps the package image is drive %d", got)
	}
}
