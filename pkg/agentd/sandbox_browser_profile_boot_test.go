// adr: 20261128180713 §2 — every new VM of a browser session loads its
// profile, a cold resume too; a restored or reattached one keeps its own.
package agentd

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestBootsNewBrowser(t *testing.T) {
	capture := &agentstore.SandboxCapture{StorageKey: "c"}
	for _, tc := range []struct {
		name  string
		claim agentstore.SandboxClaim
		want  bool
	}{
		{"fresh boot", agentstore.SandboxClaim{}, true},
		{"cold resume", agentstore.SandboxClaim{Resuming: true}, true},
		{"resume from capture", agentstore.SandboxClaim{Resuming: true, Resume: capture}, false},
		{"fork", agentstore.SandboxClaim{ForkOf: "src", Resume: capture}, false},
		{"reattach", agentstore.SandboxClaim{Reattach: &agentstore.SandboxPlacement{}}, false},
	} {
		if got := bootsNewBrowser(tc.claim); got != tc.want {
			t.Errorf("%s: bootsNewBrowser = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type protectedProfileBootStore struct {
	SandboxStore
	browserProfileStore
}

func (protectedProfileBootStore) SessionBrowserProfile(context.Context, string) (agentstore.SessionBrowserProfile, error) {
	return agentstore.SessionBrowserProfile{Mode: agentstore.BrowserProfileReadOnly, RestoreDenied: true}, nil
}

func TestExistingSandboxRecoversWithoutNewlyProtectedProfile(t *testing.T) {
	s := &Sandboxes{store: protectedProfileBootStore{}, log: slog.Default()}
	for _, tc := range []struct {
		name  string
		claim agentstore.SandboxClaim
		want  error
	}{
		{"first boot", agentstore.SandboxClaim{}, agentstore.ErrSandboxAppReadRequired},
		{"cold resume", agentstore.SandboxClaim{Resuming: true}, nil},
		{"capture resume", agentstore.SandboxClaim{Resuming: true, Resume: &agentstore.SandboxCapture{}}, nil},
		{"reattach", agentstore.SandboxClaim{Reattach: &agentstore.SandboxPlacement{}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.claim.DesktopResolution = "1024x768"
			profile, frame, err := s.sessionBrowserProfile(t.Context(), tc.claim)
			if profile != nil || frame != nil || !errors.Is(err, tc.want) {
				t.Fatalf("profile = %+v, frame = %v, err = %v; want nil profile and frame with error %v", profile, frame, err, tc.want)
			}
		})
	}
}
