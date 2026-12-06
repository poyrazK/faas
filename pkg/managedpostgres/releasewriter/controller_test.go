package releasewriter

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

type testJournal struct{ record Record }

func (j *testJournal) Reserve(_ context.Context, i Intent) (Record, error) {
	j.record = Record{Intent: i, Phase: Reserved}
	return j.record, nil
}
func (j *testJournal) Read(context.Context, string) (Record, error) { return j.record, nil }
func (j *testJournal) Advance(_ context.Context, before, after Record) (Record, error) {
	if j.record != before || !validTransition(before, after) {
		return Record{}, ErrConflict
	}
	j.record = after
	return after, nil
}

type testRuntime struct {
	fenceOK              bool
	delivered, published int
}

func (r *testRuntime) Fence(context.Context, Intent) (string, error) { return "retained-fence", nil }
func (r *testRuntime) ValidateFence(context.Context, Intent, string) error {
	if !r.fenceOK {
		return ErrConflict
	}
	return nil
}
func (r *testRuntime) Deliver(context.Context, Intent, string, managedpostgres.CredentialMaterial) (string, error) {
	r.delivered++
	return "retained-delivery", nil
}
func (r *testRuntime) Publish(context.Context, Intent, string, string) (string, error) {
	r.published++
	return "retained-promotion", nil
}

type testWriter struct {
	retired, admitted int
	unresolved        bool
}

func (p *testWriter) RetireReleaseWriter(context.Context, managedpostgres.CredentialRequest) (managedpostgres.SessionObservation, error) {
	p.retired++
	if p.unresolved {
		return managedpostgres.SessionObservation{PreparedTransactions: 1}, nil
	}
	return managedpostgres.SessionObservation{}, nil
}
func (p *testWriter) AdmitReleaseWriter(context.Context, managedpostgres.CredentialRequest, managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error) {
	p.admitted++
	return managedpostgres.CredentialMaterial{}, nil
}

func TestStepDoesNotAdmitWithoutOriginalFenceAndRetirement(t *testing.T) {
	j, r, p := &testJournal{}, &testRuntime{}, &testWriter{unresolved: true}
	c := Controller{Journal: j, Runtime: r, Writer: p}
	i := Intent{ID: uuid.NewString(), Account: uuid.NewString(), App: uuid.NewString(), Scope: "default", Database: uuid.NewString(), Binding: uuid.NewString(),
		Backend: "native", Fingerprint: "fingerprint", ProviderResource: "resource", BackendGeneration: 1, BindingGeneration: 1,
		SourceDeployment: uuid.NewString(), TargetDeployment: uuid.NewString(), SourceIdentity: "current"}
	i.TargetIdentity = "release-writer/" + i.TargetDeployment
	if _, err := c.Begin(t.Context(), i); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Step(t.Context(), i.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Step(t.Context(), i.ID); !errors.Is(err, ErrConflict) || p.retired != 0 {
		t.Fatalf("invalid fence allowed provider call: %v, %d", err, p.retired)
	}
	r.fenceOK = true
	if _, err := c.Step(t.Context(), i.ID); !errors.Is(err, ErrPending) || j.record.Phase != Fenced || p.admitted != 0 {
		t.Fatalf("unresolved work advanced: %v, %+v", err, j.record)
	}
	p.unresolved = false
	if _, err := c.Step(t.Context(), i.ID); err != nil {
		t.Fatal(err)
	}
	r.fenceOK = false
	if _, err := c.Step(t.Context(), i.ID); !errors.Is(err, ErrConflict) || p.admitted != 0 || r.delivered != 0 || r.published != 0 {
		t.Fatalf("lost fence allowed a successor effect: %v", err)
	}
}
