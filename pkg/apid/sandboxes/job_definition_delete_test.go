package sandboxes_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeleteSandboxJobDefinition(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	c := f.client
	conflict := func(err error, code string) {
		t.Helper()
		var remote *api.APIError
		if !errors.As(err, &remote) || remote.Problem.Status != 409 || remote.Problem.Code != code {
			t.Fatalf("want a %s conflict, got %v", code, err)
		}
	}
	if _, err := c.PutSandboxJobDefinitionProtection(ctx, "ci", api.SandboxJobDefinitionProtection{RequireDraft: true}); err != nil {
		t.Fatal(err)
	}
	conflict(c.DeleteSandboxJobDefinition(ctx, "ci"), api.CodeSandboxJobDefinitionProtected)
	if err := c.DeleteSandboxJobDefinitionProtection(ctx, "ci"); err != nil {
		t.Fatal(err)
	}
	s.inUse = true
	inUse := c.DeleteSandboxJobDefinition(ctx, "ci")
	conflict(inUse, api.CodeSandboxJobDefinitionInUse)
	var refused *api.APIError
	if errors.As(inUse, &refused); !strings.Contains(refused.Problem.Detail, "pull-request-trigger") {
		t.Fatalf("the refusal does not name the trigger: %q", refused.Problem.Detail)
	}
	s.inUse = false
	if err := c.DeleteSandboxJobDefinition(ctx, "ci"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var remote *api.APIError
	if _, err := c.GetSandboxJobDefinition(ctx, "ci", 0); !errors.As(err, &remote) || remote.Problem.Code != api.CodeSandboxJobDefinitionNotFound {
		t.Fatalf("read after delete: %v", err)
	}
	if err := c.DeleteSandboxJobDefinition(ctx, "ci"); !errors.As(err, &remote) || remote.Problem.Status != 404 {
		t.Fatalf("delete again: %v", err)
	}
	if err := c.DeleteSandboxJobDefinition(ctx, "Bad_Name"); err == nil {
		t.Fatal("deleted an invalid name")
	}
}
