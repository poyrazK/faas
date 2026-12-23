package receivers

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeUpgradeLinks struct {
	url     string
	expires time.Time
	err     error
}

func (f fakeUpgradeLinks) UpgradeLink(context.Context, string, string, string) (string, time.Time, error) {
	return f.url, f.expires, f.err
}

// ADR-20261124094745: the Auth service mints a consumer's upgrade link for
// a gateway; an app without upgrades answers an empty url.
func TestAuthReceiver_ConsumerUpgradeLink(t *testing.T) {
	req := &apidpb.ConsumerUpgradeLinkRequest{AccountId: "acct", AppId: "app", ConsumerId: "c1"}
	if _, err := newAuthReceiver(nil, nil, nil).ConsumerUpgradeLink(t.Context(), req); status.Code(err) != codes.Unavailable {
		t.Fatalf("without links = %v; want Unavailable", err)
	}
	expires := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	r := newAuthReceiver(nil, nil, nil, WithUpgradeLinks(fakeUpgradeLinks{url: "https://x/upgrade?token=t", expires: expires}))
	if _, err := r.ConsumerUpgradeLink(t.Context(), &apidpb.ConsumerUpgradeLinkRequest{AccountId: "acct"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing fields = %v; want InvalidArgument", err)
	}
	resp, err := r.ConsumerUpgradeLink(t.Context(), req)
	if err != nil || resp.GetUrl() != "https://x/upgrade?token=t" || resp.GetExpiresAtUnixMs() != expires.UnixMilli() {
		t.Fatalf("link = %+v %v", resp, err)
	}
	none := newAuthReceiver(nil, nil, nil, WithUpgradeLinks(fakeUpgradeLinks{}))
	if resp, err := none.ConsumerUpgradeLink(t.Context(), req); err != nil || resp.GetUrl() != "" || resp.GetExpiresAtUnixMs() != 0 {
		t.Fatalf("no upgrade = %+v %v", resp, err)
	}
	for cause, want := range map[error]codes.Code{state.ErrNotFound: codes.NotFound, errors.New("db down"): codes.Unavailable} {
		r := newAuthReceiver(nil, nil, nil, WithUpgradeLinks(fakeUpgradeLinks{err: cause}))
		if _, err := r.ConsumerUpgradeLink(t.Context(), req); status.Code(err) != want {
			t.Errorf("%v = %v; want %v", cause, err, want)
		}
	}
}

type fakeTenantUpgradeLinks struct {
	url     string
	expires time.Time
	err     error
}

func (f fakeTenantUpgradeLinks) UpgradeLink(context.Context, string, string, []string) (string, time.Time, error) {
	return f.url, f.expires, f.err
}

// ADR-20261219084814 §5: the Auth service mints a platform tenant's plan
// page link for a gateway or outboundd; no bigger plan answers an empty url.
func TestAuthReceiver_PlatformTenantUpgradeLink(t *testing.T) {
	req := &apidpb.PlatformTenantUpgradeLinkRequest{AccountId: "acct", TenantId: "tenant"}
	if _, err := newAuthReceiver(nil, nil, nil).PlatformTenantUpgradeLink(t.Context(), req); status.Code(err) != codes.Unavailable {
		t.Fatalf("without links = %v; want Unavailable", err)
	}
	expires := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	r := newAuthReceiver(nil, nil, nil, WithTenantUpgradeLinks(fakeTenantUpgradeLinks{url: "https://x/plans?token=t", expires: expires}))
	if _, err := r.PlatformTenantUpgradeLink(t.Context(), &apidpb.PlatformTenantUpgradeLinkRequest{AccountId: "acct"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing tenant = %v; want InvalidArgument", err)
	}
	resp, err := r.PlatformTenantUpgradeLink(t.Context(), req)
	if err != nil || resp.GetUrl() != "https://x/plans?token=t" || resp.GetExpiresAtUnixMs() != expires.UnixMilli() {
		t.Fatalf("link = %+v %v", resp, err)
	}
	none := newAuthReceiver(nil, nil, nil, WithTenantUpgradeLinks(fakeTenantUpgradeLinks{}))
	if resp, err := none.PlatformTenantUpgradeLink(t.Context(), req); err != nil || resp.GetUrl() != "" || resp.GetExpiresAtUnixMs() != 0 {
		t.Fatalf("no bigger plan = %+v %v", resp, err)
	}
	failing := newAuthReceiver(nil, nil, nil, WithTenantUpgradeLinks(fakeTenantUpgradeLinks{err: errors.New("db down")}))
	if _, err := failing.PlatformTenantUpgradeLink(t.Context(), req); status.Code(err) != codes.Unavailable {
		t.Fatalf("failure = %v; want Unavailable", err)
	}
}

// adr: 20261221215854 — the answer echoes the features it checked, so a
// gateway can tell it from an apid that ignores the field.
func TestAuthReceiver_PlatformTenantUpgradeLinkFeatures(t *testing.T) {
	r := newAuthReceiver(nil, nil, nil, WithTenantUpgradeLinks(fakeTenantUpgradeLinks{url: "https://x/plans?token=t", expires: time.Now().Add(time.Hour)}))
	req := &apidpb.PlatformTenantUpgradeLinkRequest{AccountId: "acct", TenantId: "tenant", Features: []string{"exports", "sso"}}
	resp, err := r.PlatformTenantUpgradeLink(t.Context(), req)
	if err != nil || resp.GetUrl() == "" || !slices.Equal(resp.GetCheckedFeatures(), req.Features) {
		t.Fatalf("resp = %v, err = %v", resp, err)
	}
	req.Features = make([]string, api.PlatformTenantFeaturesMax+1)
	if _, err := r.PlatformTenantUpgradeLink(t.Context(), req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("too many features err = %v", err)
	}
}
