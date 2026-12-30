package agents_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobTrigger(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	for _, name := range []string{"ci", "lint", "docs"} {
		if _, err := s.PutSandboxJobDefinition(ctx, account, name, api.CreateSandboxJobRequest{Command: []string{"make", name}}); err != nil {
			t.Fatal(err)
		}
	}
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main", "release/1.x"}, PushBranches: []string{"main"}, MergeResult: true, SkipFailureEmail: true}
	deploy := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{}, PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true}
	put := func(owner, name string, tr api.SandboxJobTrigger) error {
		return s.PutSandboxJobTrigger(ctx, owner, name, 42, tr, 2)
	}
	wantErr := func(what string, got, want error) {
		t.Helper()
		if !errors.Is(got, want) {
			t.Fatalf("%s: got %v, want %v", what, got, want)
		}
	}

	_, err := s.SandboxJobTrigger(ctx, account, "ci")
	wantErr("read before save", err, agents.ErrSandboxJobTriggerNotFound)
	_, err = s.SandboxJobTrigger(ctx, account, "missing")
	wantErr("read for a missing definition", err, agents.ErrNotFound)
	wantErr("save for a missing definition", put(account, "missing", trigger), agents.ErrNotFound)
	wantErr("save for another account's definition", put(other, "ci", trigger), agents.ErrNotFound)

	if err := put(account, "ci", trigger); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SandboxJobTrigger(ctx, account, "ci"); err != nil || !reflect.DeepEqual(got, trigger) {
		t.Fatalf("read %+v %v, want %+v", got, err, trigger)
	}
	if err := s.PutSandboxJobTrigger(ctx, account, "ci", 0, trigger, 2); err == nil {
		t.Fatal("saved a trigger without GitHub's repository ID")
	}
	_, err = s.SandboxJobTrigger(ctx, other, "ci")
	wantErr("read from another account", err, agents.ErrNotFound)

	if err := put(account, "ci", deploy); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SandboxJobTrigger(ctx, account, "ci"); err != nil || !reflect.DeepEqual(got, deploy) {
		t.Fatalf("read %+v %v, want %+v", got, err, deploy)
	}

	// The cap counts new triggers, not replacements.
	if err := put(account, "lint", api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7}); err != nil {
		t.Fatal(err)
	}
	wantErr("third trigger", put(account, "docs", trigger), agents.ErrSandboxJobTriggerLimit)
	if err := put(account, "ci", api.SandboxJobTrigger{Repository: "acme/web", InstallationID: 7}); err != nil {
		t.Fatalf("replace at the limit: %v", err)
	}
	if got, err := s.SandboxJobTrigger(ctx, account, "ci"); err != nil || got.Repository != "acme/web" || len(got.BaseBranches) != 0 {
		t.Fatalf("replaced trigger %+v %v", got, err)
	}

	// A definition with a trigger stays until the trigger is removed.
	wantErr("delete the definition", s.DeleteSandboxJobDefinition(ctx, account, "ci"), agents.ErrSandboxJobDefinitionInUse)
	wantErr("delete from another account", s.DeleteSandboxJobTrigger(ctx, other, "ci"), agents.ErrSandboxJobTriggerNotFound)
	if err := s.DeleteSandboxJobTrigger(ctx, account, "ci"); err != nil {
		t.Fatal(err)
	}
	wantErr("delete twice", s.DeleteSandboxJobTrigger(ctx, account, "ci"), agents.ErrSandboxJobTriggerNotFound)
	if err := s.DeleteSandboxJobDefinition(ctx, account, "ci"); err != nil {
		t.Fatalf("delete the definition after its trigger: %v", err)
	}
}
