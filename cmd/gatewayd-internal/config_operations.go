package main

import (
	"fmt"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/operations/generaladmission"
)

func configureOperationRoutes(handler *gateway.Handler, deps runDeps) error {
	path := ""
	if deps.config != nil {
		path = deps.config.OperationsPreviewPolicyPath
	}
	gate, err := operations.NewPreviewAdmission(path)
	if err != nil {
		return err
	}
	if deps.pgStore == nil {
		if path != "" {
			return fmt.Errorf("operations preview configuration requires durable storage")
		}
		return nil
	}
	// General admission (ADR-20261017102231 amendment 2) decides the account
	// that owns the app with its plan, as apid does at definition admission.
	gate.General = generaladmission.New(generaladmission.Source{Switch: deps.operationsGeneralAdmission, Kinds: deps.operationsGeneralAdmissionKinds,
		Store: deps.pgStore, Enabled: deps.capabilitySubject, Log: slog.Default()}).Decide
	// Install the resolver even when closed: deleting configuration must not
	// turn an existing operation route into an ordinary handler invocation.
	handler.WithOperationRoutes(gateway.DurableOperationRoutes{Store: deps.pgStore, Admission: gate})
	return nil
}
