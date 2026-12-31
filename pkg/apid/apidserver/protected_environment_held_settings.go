// adr: 20261205155648 — a held deploy's gregale.yaml may not change the
// app's settings: they would apply before the approval that covers the
// release.
package apidserver

import (
	"context"
	"maps"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// heldSourceDeployKey marks a source deploy held for approval while its
// gregale.yaml is staged.
type heldSourceDeployKey struct{}

// stageRequest marks r for manifest staging when sched holds the deploy.
func (sched *releaseSchedule) stageRequest(r *http.Request) *http.Request {
	if sched == nil || sched.hold == nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), heldSourceDeployKey{}, sched.hold))
}

// environmentSlug names the environment hold waits in; "" for no hold.
func (hold *heldDeploy) environmentSlug() string {
	if hold == nil {
		return ""
	}
	return hold.environment.Slug
}

func heldSourceDeployFrom(ctx context.Context) (*heldDeploy, bool) {
	hold, ok := ctx.Value(heldSourceDeployKey{}).(*heldDeploy)
	return hold, ok && hold != nil
}

// heldManifestMetadataProblem refuses a held deploy whose gregale.yaml would
// change the app's labels or protection. Both apply untracked, so they are
// checked before anything is written.
func (s *server) heldManifestMetadataProblem(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, hold *heldDeploy) *api.Problem {
	var changed []string
	if len(m.Labels) > 0 && s.capabilityEnabledFor(resourcelabels.Capability, acct, app) {
		store, ok := s.appLabelStore()
		if !ok {
			return errLabelsUnavailable()
		}
		current, err := store.AppLabels(ctx, app.ID)
		if err != nil {
			return api.ErrCapacity("could not read the app's labels")
		}
		merged := maps.Clone(current)
		if merged == nil {
			merged = map[string]string{}
		}
		maps.Copy(merged, m.Labels)
		if !maps.Equal(merged, current) {
			changed = append(changed, "labels")
		}
	}
	if want := m.Protection; want != "" && s.platformFlagFor(platformflags.CapabilityFlagKey(protectionBaselineCapability), appFlagSubject(acct, app)) {
		if store, ok := s.store.(state.AppProtectionStore); ok {
			current, found, err := store.GetAppProtection(ctx, app.ID)
			if err != nil {
				return api.ErrCapacity("could not read app protection")
			}
			if !found || current.State != want {
				changed = append(changed, "protection")
			}
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return api.ErrHeldDeployChangesSettings(app.Slug, hold.environment.Slug, changed)
}

// createsManagedPostgres reports whether binding resolved creates a database.
func createsManagedPostgres(resolved []resolvedManagedPostgresBinding) bool {
	for _, binding := range resolved {
		if binding.create != nil {
			return true
		}
	}
	return false
}

// heldStagedSettings names the app settings staging a held deploy's
// gregale.yaml changed. Release-tied staging (crons and production event
// subscriptions, which cut over with the release) is not a setting.
func heldStagedSettings(staged sourceRefManifestStaged) []string {
	var changed []string
	add := func(on bool, name string) {
		if on {
			changed = append(changed, name)
		}
	}
	add(staged.lifecycleChanged, "lifecycle")
	add(staged.scalingChanged, "scaling policy")
	add(staged.retryPolicyChanged, "retry policy")
	add(staged.volumesChanged, "volumes")
	add(len(staged.bindingIDs) > 0, "database bindings")
	add(len(staged.queueBindingChanges) > 0, "queue bindings")
	add(len(staged.workPolicyChanges) > 0, "work policies")
	add(len(staged.edgeRuleChanges) > 0, "edge rules")
	add(len(staged.cronIDs) > 0, "crons")
	add(len(staged.triggerIDs) > 0 || len(staged.triggerWorkChanges) > 0, "triggers")
	add(len(staged.eventSubscriptionIDs) > 0 || len(staged.eventSubscriptionsEnabled) > 0 ||
		len(staged.eventWorkChanges) > 0 || len(staged.eventRetryChanges) > 0 || len(staged.eventVersionChanges) > 0, "event subscriptions")
	return changed
}
