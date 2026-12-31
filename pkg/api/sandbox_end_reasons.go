package api

// SandboxEndReason is one outcome code a sandbox session can end with
// (ADR-20261223210000 §2). State is the state it ends in: failed is the only
// one Sandbox.EndedInError reports as an error.
type SandboxEndReason struct {
	Code, State, Meaning string
}

// The states a session ends in.
const (
	SandboxStateClosed  = "closed"
	SandboxStateExpired = "expired"
	SandboxStateFailed  = "failed"
)

// SandboxEndReasons are the codes, listed for customers in
// docs/sandbox-migration.md. Clients must take a code they do not know: read
// ended_in_error for whether the session broke. New codes are added here;
// one that has shipped keeps its name and its state.
var SandboxEndReasons = []SandboxEndReason{
	{"closed", SandboxStateClosed, "You closed it, or the job, tool or template build that owned it did."},
	{"task_done", SandboxStateClosed, "Its one-shot command finished, whatever the exit code."},
	{"run_ended", SandboxStateClosed, "The agent run that opened it ended."},
	{"key_revoked", SandboxStateClosed, "The API key that created it was revoked or expired."},
	{"budget_exhausted", SandboxStateClosed, "The API key that created it used up its monthly budget."},
	{"allowance_exhausted", SandboxStateClosed, "The account used up its Free plan's monthly allowance."},
	{"operator_closed", SandboxStateClosed, "Gregale closed it; the message says why."},
	{"account_suspended", SandboxStateClosed, "The account was suspended."},
	{"account_abuse_hold", SandboxStateClosed, "The account was put on hold for review; contact support."},
	{"account_deleted", SandboxStateClosed, "The account is being deleted."},
	{"egress_fanout", SandboxStateClosed, "It connected to more new addresses in a minute than the plan allows."},
	{"egress_flood", SandboxStateClosed, "It flooded a destination with new connections."},
	{"idle", SandboxStateExpired, "It had no calls for its idle timeout."},
	{"lifetime", SandboxStateExpired, "It reached its lifetime, or never started within it."},
	{"retention", SandboxStateExpired, "It stayed paused past its retention."},
	{"vm_lost", SandboxStateFailed, "Its VM ended unexpectedly."},
	{"lease_lost", SandboxStateFailed, "The platform lost track of its VM."},
	{"node_evacuated", SandboxStateFailed, "Its node stopped serving sessions."},
	{"unsupported_node", SandboxStateFailed, "Its node could not start it from the checkpoint's disk alone."},
	{"base_unsupported", SandboxStateFailed, "Its node could not boot its base."},
	{"rejected", SandboxStateFailed, "It is outside the account's plan."},
	{"plan_has_no_sessions", SandboxStateFailed, "The account's plan has no sandbox sessions."},
	{"image_unavailable", SandboxStateFailed, "Its image could not be pulled, or was deleted before it started."},
	{"sandbox_template_build_unavailable", SandboxStateFailed, "Its template has no usable build."},
	{"workspace_unavailable", SandboxStateFailed, "The snapshot it starts from is gone or could not be unpacked."},
	{"fork_source_ended", SandboxStateFailed, "The session it was forked from ended before the fork started."},
	{"fork_volume_unavailable", SandboxStateFailed, "Its own copy of a volume its source was writing could not be made. Fork again."},
	{"browser_profile_unavailable", SandboxStateFailed, "Its browser profile could not be read."},
	{"docker_unavailable", SandboxStateFailed, "It asked for Docker, and Docker did not start."},
	{"private_unavailable", SandboxStateFailed, "It asked for private access, and its node or guest could not give it."},
	{"bucket_unavailable", SandboxStateFailed, "One of its buckets could not be shown as a folder on its node or in its guest."},
	{CodeSandboxCredentialBrokerUnsupported, SandboxStateFailed, "Its node could not keep its credentials outside the VM."},
	{"egress_policy_unsupported", SandboxStateFailed, "Its node could not enforce its network rules."},
	{"egress_proxy_unavailable", SandboxStateFailed, "Its egress proxy was deleted or could not be used."},
	{"network_update_failed", SandboxStateFailed, "A change to its network could not be applied."},
	{"task_failed", SandboxStateFailed, "Its one-shot command could not run or timed out."},
}

// SandboxEndedInError reports whether a session in state ended in an error;
// nil while it has not ended.
func SandboxEndedInError(state string) *bool {
	switch state {
	case SandboxStateClosed, SandboxStateExpired:
		return new(bool)
	case SandboxStateFailed:
		failed := true
		return &failed
	}
	return nil
}
