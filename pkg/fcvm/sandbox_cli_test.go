package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type sandboxCLITestStore struct {
	app     agentstore.SandboxCLIApp
	revoked bool
}

func (s *sandboxCLITestStore) SandboxCLIBinding(_ context.Context, accountID, sandboxID, nodeID, instance string) (agentstore.SandboxCLIApp, error) {
	if s.revoked || accountID != "account" || sandboxID != "sandbox" || nodeID != "node" || instance != "instance" {
		return agentstore.SandboxCLIApp{}, agentstore.ErrNotFound
	}
	return s.app, nil
}

func (s *sandboxCLITestStore) LiveDeployment(_ context.Context, id string) (state.Deployment, error) {
	if id != s.app.ID {
		return state.Deployment{}, errors.New("unexpected app")
	}
	return state.Deployment{ID: "live", Status: state.DeployLive}, nil
}

func (s *sandboxCLITestStore) ListDeploymentsForApp(_ context.Context, id string, limit, offset int) ([]state.Deployment, error) {
	if id != s.app.ID || limit != 1 || offset != 0 {
		return nil, errors.New("unexpected deployment lookup")
	}
	return []state.Deployment{{ID: "latest", Status: state.DeployLive}}, nil
}

func (s *sandboxCLITestStore) ListDeploymentLogs(_ context.Context, id string, before int64, limit int) ([]state.LogEntry, bool, error) {
	if id != "latest" || before != 0 || limit != 1 {
		return nil, false, errors.New("unexpected logs lookup")
	}
	return []state.LogEntry{{Stream: "stdout", Line: "specific to linked app"}}, false, nil
}

func TestSandboxCLIReadsOnlyItsLiveBinding(t *testing.T) {
	lease := Lease{Instance: "instance", AccountID: "account", Slot: 1, processGeneration: 7}
	m := &Manager{live: map[string]*Instance{lease.Instance: {Lease: lease, SandboxID: "sandbox"}}}
	v := &JailerVMM{}
	store := &sandboxCLITestStore{}
	if err := m.RegisterSandboxCLIReceiver(v, "node", store, store); err != nil {
		t.Fatal(err)
	}
	handler := v.guestVsockLeaseHandlers[sandboxproto.CLIHostPort]
	call := func(leased Lease, input string) sandboxproto.CLIReply {
		t.Helper()
		guest, host := net.Pipe()
		sent := make(chan error, 1)
		go func() {
			defer host.Close()
			_, err := handler(leased, host)
			sent <- err
		}()
		defer guest.Close()
		if _, err := io.WriteString(guest, input+"\n"); err != nil {
			t.Fatal(err)
		}
		var reply sandboxproto.CLIReply
		if err := json.NewDecoder(guest).Decode(&reply); err != nil {
			if <-sent == nil || !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			return sandboxproto.CLIReply{Error: "protocol"}
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if got := call(lease, `{"command":"whoami"}`); got.SandboxID != "sandbox" || got.App != nil || got.Error != "" {
		t.Fatalf("unlinked identity: %+v", got)
	}
	if got := call(lease, `{"command":"status"}`); got.Error == "" {
		t.Fatalf("unlinked session read status: %+v", got)
	}
	store.app = agentstore.SandboxCLIApp{ID: "app-id", Slug: "app", Status: "active"}
	if got := call(lease, `{"command":"status"}`); got.App == nil || got.App.LiveDeployment == nil || got.App.LiveDeployment.ID != "live" {
		t.Fatalf("status: %+v", got)
	}
	if got := call(lease, `{"command":"deployments","limit":1}`); len(got.Recent) != 1 || got.Recent[0].ID != "latest" {
		t.Fatalf("deployments: %+v", got)
	}
	if got := call(lease, `{"command":"logs","limit":1}`); len(got.Logs) != 1 || got.Logs[0].Line != "specific to linked app" {
		t.Fatalf("logs: %+v", got)
	}
	for _, bad := range []string{
		`{"command":"status","app_id":"other"}`,
		`{"command":"logs","deployment_id":"other","limit":1}`,
		`{"command":"deploy"}`,
		`{"command":"logs","limit":101}`,
	} {
		if got := call(lease, bad); got.Error != "protocol" {
			t.Fatalf("accepted %s: %+v", bad, got)
		}
	}
	stale := lease
	stale.processGeneration--
	if got := call(stale, `{"command":"whoami"}`); got.Error == "" {
		t.Fatalf("accepted old Firecracker process: %+v", got)
	}
	store.revoked = true
	if got := call(lease, `{"command":"status"}`); got.Error == "" {
		t.Fatalf("accepted revoked binding: %+v", got)
	}
}
