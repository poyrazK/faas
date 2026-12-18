// adr: 20261214153100. Recheck permission after starting a queued transfer.
package agentd

import (
	"context"
	"errors"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type artifactDispatchStore struct {
	SandboxStore
	SandboxActionStore
	started, checked, ended string
	allow                   bool
	err                     error
}

func (s *artifactDispatchStore) StartSandboxAction(_ context.Context, id, _ string) (bool, error) {
	s.started = id
	return true, nil
}

func (s *artifactDispatchStore) CanTransferAgentArtifact(_ context.Context, id string) (bool, error) {
	s.checked = id
	return s.allow && id == s.started, s.err
}

func (s *artifactDispatchStore) FinishSandboxAction(_ context.Context, id, _ string, code *int, output []byte, _ agentstore.SandboxActionKept) error {
	if code == nil && len(output) > 0 {
		s.ended = id
	}
	return nil
}

func TestAgentArtifactDispatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		allow bool
		err   error
	}{
		{"expired", false, nil},
		{"lookup failed", true, errors.New("database unavailable")},
		{"active", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &artifactDispatchStore{allow: tc.allow, err: tc.err}
			s := &Sandboxes{store: st, now: time.Now}
			var sent *scheddpb.SandboxRunAction
			as := &actionSession{ss: &session{claim: agentstore.SandboxClaim{Plan: string(api.PlanFree), Exec: true}},
				send: func(r *scheddpb.SandboxRunRequest) error {
					sent = r.GetAction()
					return nil
				}}
			a := agentstore.SandboxAction{ID: "transfer", Kind: api.SandboxExecActionArtifactImport,
				Args: agentstore.SandboxActionArgs{Exec: &api.SandboxExecAction{Path: "report.bin"}, Key: "artifact", Text: "digest"}}
			s.startAction(t.Context(), st, as, a)
			if st.started != a.ID || st.checked != a.ID {
				t.Fatal("transfer dispatched without checking the started action")
			}
			if !tc.allow || tc.err != nil {
				if sent != nil || as.running != "" || st.ended != a.ID {
					t.Fatal("denied action must end without reaching the VM")
				}
				return
			}
			if sent.GetActionId() != a.ID || sent.GetKey() != a.Args.Key || sent.GetText() != a.Args.Text ||
				sent.GetExec().GetPath() != a.Args.Exec.Path || sent.GetTimeoutMs() != api.AgentArtifactTransferSeconds*1000 {
				t.Fatalf("import frame %v", sent)
			}
		})
	}
}
