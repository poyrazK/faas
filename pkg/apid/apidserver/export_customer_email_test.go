package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/customeremail"
	"github.com/onebox-faas/faas/pkg/state"
)

// WithCustomerEmailSocket points customer email at a maild tenant socket.
func (s *server) WithCustomerEmailSocket(socket, token string) {
	s.customerEmailClient = customeremail.New(socket, token)
}

// CustomerEmailBound reports whether app holds an email binding in
// environment.
func (s *server) CustomerEmailBound(t *testing.T, appID, environment string) bool {
	t.Helper()
	store, ok := s.store.(state.CustomerEmailBindingStore)
	if !ok {
		t.Fatal("the store keeps no email bindings")
	}
	bound, err := store.CustomerEmailBound(t.Context(), appID, environment)
	if err != nil {
		t.Fatal(err)
	}
	return bound
}
