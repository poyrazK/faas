package managedpostgres

import (
	"context"
	"errors"
	"testing"
)

type releaseWriterRoleCatalog struct {
	Store
	CustomRoleStore
	roles []CustomRole
	err   error
}

func (f releaseWriterRoleCatalog) ListCustomRoles(context.Context, string, string) ([]CustomRole, error) {
	return f.roles, f.err
}

type releaseWriterTimeoutCatalog struct {
	BindingStore
	bindingTimeoutStore
	status BindingTimeoutStatus
	err    error
}

func (f releaseWriterTimeoutCatalog) bindingTimeouts(context.Context, string) (BindingTimeoutStatus, error) {
	return f.status, f.err
}

func TestReleaseWriterBindingPoliciesFailClosed(t *testing.T) {
	unavailable := errors.New("catalog read unavailable")
	for _, tc := range []struct {
		name    string
		roles   []CustomRole
		policy  BindingTimeoutPolicy
		roleErr error
		timeErr error
		want    error
	}{
		{name: "plain binding"},
		{name: "role membership", roles: []CustomRole{{Name: "writer", GrantedTo: []CredentialAccess{CredentialReadWrite}}}, want: ErrConflict},
		{name: "default role", roles: []CustomRole{{Name: "writer", DefaultFor: []CredentialAccess{CredentialReadWrite}}}, want: ErrConflict},
		{name: "role deletion in progress", roles: []CustomRole{{Name: "writer", State: CustomRoleDeleting}}, want: ErrConflict},
		{name: "statement timeout", policy: BindingTimeoutPolicy{BindingTimeoutDefaults: BindingTimeoutDefaults{StatementMS: 2000}, Revision: 1}, want: ErrConflict},
		{name: "explicit all-zero reset", policy: BindingTimeoutPolicy{Revision: 2}, want: ErrConflict},
		{name: "invalid policy with nonzero settings", policy: BindingTimeoutPolicy{BindingTimeoutDefaults: BindingTimeoutDefaults{LockMS: 30}}, want: ErrConflict},
		{name: "role lookup failed", roleErr: unavailable, want: unavailable},
		{name: "timeout lookup failed", timeErr: unavailable, want: unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := BindingService{
				databases: releaseWriterRoleCatalog{roles: tc.roles, err: tc.roleErr},
				bindings:  releaseWriterTimeoutCatalog{status: BindingTimeoutStatus{BindingTimeoutPolicy: tc.policy}, err: tc.timeErr},
			}
			if err := s.validateReleaseWriterBindingPolicies(t.Context(), Binding{ID: "binding"}, Database{ID: "database", AccountID: "account"}); !errors.Is(err, tc.want) {
				t.Fatalf("policy validation: got %v, want %v", err, tc.want)
			}
		})
	}
	t.Run("missing store support", func(t *testing.T) {
		s := BindingService{}
		if err := s.validateReleaseWriterBindingPolicies(t.Context(), Binding{}, Database{}); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("policy validation: got %v, want unsupported", err)
		}
	})
}
