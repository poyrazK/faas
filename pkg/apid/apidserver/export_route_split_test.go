package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/routesplit"
)

// RouteSplitServiceForTest is the split service acting through s's handlers.
func RouteSplitServiceForTest(t *testing.T, s *Server) *routesplit.Service {
	t.Helper()
	svc, ok := s.routeSplitService()
	if !ok {
		t.Fatal("the store keeps no route splits")
	}
	return svc
}
