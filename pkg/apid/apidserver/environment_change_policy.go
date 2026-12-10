// adr: 20261205155648 — a protected environment's own expiry for held
// changes and the channels told about them (slice 1b).
package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// environmentChangeChannelIDs resolves the notify channel names of an
// environment update; nil when the update leaves the channels alone.
func (s *server) environmentChangeChannelIDs(ctx context.Context, accountID string, names *[]string) (*[]string, *api.Problem) {
	if names == nil {
		return nil, nil
	}
	ids, problem := s.releaseApprovalChannelIDs(ctx, accountID, *names)
	if problem != nil {
		return nil, problem
	}
	return &ids, nil
}

// updateEnvironmentChangePolicy applies an update's expiry and channels to
// environment's policy and returns the policy it then has.
func (s *server) updateEnvironmentChangePolicy(ctx context.Context, acct state.Account, project state.Project, environment state.ProjectEnvironment, expiryMinutes *int, channelIDs *[]string) (state.EnvironmentChangePolicy, *api.Problem) {
	store, ok := s.environmentChanges()
	if !ok {
		if expiryMinutes == nil && channelIDs == nil {
			return state.EnvironmentChangePolicy{}, nil
		}
		return state.EnvironmentChangePolicy{}, api.ErrCapacity("held change settings are unavailable")
	}
	policy, err := store.EnvironmentChangePolicy(ctx, environment.ID)
	if expiryMinutes == nil && channelIDs == nil {
		// Only shown in the response: a protection change already applied
		// does not fail on it.
		if err != nil {
			logCustomerFailure(s.log, "read held change policy", err)
		}
		return policy, nil
	}
	if err != nil {
		logCustomerFailure(s.log, "read held change policy", err)
		return policy, api.ErrCapacity("could not read the environment's held change settings")
	}
	if expiryMinutes != nil {
		policy.TTL = time.Duration(*expiryMinutes) * time.Minute
	}
	if channelIDs != nil {
		policy.NotifyChannelIDs = *channelIDs
	}
	saved, err := store.SetEnvironmentChangePolicy(ctx, acct.ID, project.ID, environment.Slug, policy)
	if err != nil {
		logCustomerFailure(s.log, "save held change policy", err)
		return policy, api.ErrCapacity("could not save the environment's held change settings")
	}
	return saved, nil
}

// projectEnvironmentPolicyResponse is environment with its held change
// policy.
func (s *server) projectEnvironmentPolicyResponse(ctx context.Context, accountID string, environment state.ProjectEnvironment, policy state.EnvironmentChangePolicy) api.ProjectEnvironmentResponse {
	response := projectEnvironmentResponse(environment)
	response.ChangeExpiryMinutes = int(policy.TTL / time.Minute)
	if names := s.releaseApprovalChannelNames(ctx, accountID, policy.NotifyChannelIDs); len(names) > 0 {
		response.NotifyChannels = names
	}
	return response
}

// heldChangePolicy reads env's policy for a change about to be held. Without
// a store, or for an environment it does not know, the defaults apply.
func (s *server) heldChangePolicy(ctx context.Context, env state.ProjectEnvironment) (state.EnvironmentChangePolicy, *api.Problem) {
	store, ok := s.environmentChanges()
	if !ok {
		return state.EnvironmentChangePolicy{}, nil
	}
	policy, err := store.EnvironmentChangePolicy(ctx, env.ID)
	if errors.Is(err, state.ErrNotFound) {
		return state.EnvironmentChangePolicy{}, nil
	}
	if err != nil {
		logCustomerFailure(s.log, "read held change policy", err)
		return policy, api.ErrCapacity("could not read the environment's held change settings")
	}
	return policy, nil
}
