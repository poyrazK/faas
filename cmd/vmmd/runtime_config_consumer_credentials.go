package main

import (
	"context"
	"net"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

// runtimeConsumerCredentialKind redeems a fetch-mode consumer credential
// ticket (ADR-20261206150000 §5): the guest names the ticket its request
// carried and one field; vmmd checks the ticket was issued to this instance
// for that field and opens the value through secretd only then.
const runtimeConsumerCredentialKind = "consumer_credential"

// consumerCredentialRedeemer is what the receiver needs to answer a
// redemption. It is set once vmmd's secretd client is up, after the
// receiver already serves, so it lives behind an atomic pointer.
type consumerCredentialRedeemer struct {
	tickets *vmmdgrpc.ConsumerCredentialTickets
	opener  vmmdgrpc.ConsumerCredentialOpener
}

type consumerCredentialRedeemerSlot struct {
	p atomic.Pointer[consumerCredentialRedeemer]
}

// WithConsumerCredentials arms ticket redemption. Without it the guest gets
// consumer_credentials_unavailable.
func (r *runtimeConfigReceiver) WithConsumerCredentials(tickets *vmmdgrpc.ConsumerCredentialTickets, opener vmmdgrpc.ConsumerCredentialOpener) {
	if r == nil || tickets == nil || opener == nil {
		return
	}
	r.consumerCredentials.p.Store(&consumerCredentialRedeemer{tickets: tickets, opener: opener})
}

// validConsumerCredentialRequest accepts only the ticket and the field.
func validConsumerCredentialRequest(req runtimeConfigRequest) bool {
	return req.Scope == "" && req.Ticket != "" && len(req.Ticket) <= 64 && api.ValidConsumerCredentialName(req.CredentialName) &&
		req.WorkloadName == "" && req.Revision == "" && req.Projection == "" && req.Signal == "" && req.ErrorCode == "" &&
		req.ApplicationAck == "" && req.ApplicationAckErrorCode == "" && req.Generation == "" && req.PreviousGeneration == ""
}

func (r *runtimeConfigReceiver) handleConsumerCredential(instance string, req runtimeConfigRequest, conn net.Conn) (string, error) {
	redeemer := r.consumerCredentials.p.Load()
	if redeemer == nil {
		return responseRuntimeConfig(r.log, conn, runtimeConfigResponse{Error: "consumer_credentials_unavailable"})
	}
	consumerID, ok := redeemer.tickets.Redeem(instance, req.Ticket, req.CredentialName)
	if !ok {
		return responseRuntimeConfig(r.log, conn, runtimeConfigResponse{Error: "ticket_invalid"})
	}
	ctx, cancel := context.WithTimeout(r.ctx, 4*time.Second)
	defer cancel()
	value, err := redeemer.opener.OpenConsumerCredential(ctx, instance, consumerID, req.CredentialName)
	if err != nil || value == "" {
		r.log.Warn("vmmd: consumer credential fetch failed", "instance", instance,
			"consumer_id", logsanitize.Field(consumerID), "name", req.CredentialName, "err", err)
		return responseRuntimeConfig(r.log, conn, runtimeConfigResponse{Error: "consumer_credential_unavailable"})
	}
	return responseRuntimeConfig(r.log, conn, runtimeConfigResponse{Credential: &value})
}
