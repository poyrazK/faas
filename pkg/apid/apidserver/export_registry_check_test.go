package apidserver

import "github.com/onebox-faas/faas/pkg/apid/registrycreds"

// SetRegistryChecker stands in for secretd's registry image check
// (ADR-20261205140000).
func SetRegistryChecker(e TestEnv, c registrycreds.Checker) { e.s.registryChecker = c }
