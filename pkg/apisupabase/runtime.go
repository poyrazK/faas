package apisupabase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

const productionKey = "SUPABASE_URL"

var (
	ErrProductionUnproven = errors.New("cannot prove the serving Supabase production project")
	ErrStaleBinding       = errors.New("Supabase preview binding no longer matches production; rebind the preview")
)

type RuntimeReader interface {
	state.RuntimeAppValuesStore
	AppBySlug(context.Context, string) (state.App, error)
	LiveDeployments(context.Context, string) ([]state.Deployment, error)
	DeploymentByID(context.Context, string) (state.Deployment, error)
}

func Parent(ctx context.Context, store RuntimeReader, preview state.App) (state.App, error) {
	parent, err := store.AppBySlug(ctx, preview.PreviewOfSlug)
	if err != nil || parent.ID == "" || parent.Status == state.AppDeleted || parent.OrgID != "" ||
		parent.AccountID != preview.AccountID || parent.PreviewOfSlug != "" || parent.ProjectID != preview.ProjectID {
		return state.App{}, ErrProductionUnproven
	}
	return parent, nil
}

// ProductionRef follows the actual serving deployment, using the same
// owned/pinned value projection as the scheduler. Split traffic is supported
// only if every traffic-bearing release has the same proven project.
func ProductionRef(ctx context.Context, store RuntimeReader, parent state.App) (string, error) {
	selected, err := state.ResolveProductionDeployment(ctx, store, parent.ID)
	if err != nil {
		return "", ErrProductionUnproven
	}
	ref, err := deploymentRef(ctx, store, parent, selected)
	if err != nil {
		return "", err
	}
	live, err := store.LiveDeployments(ctx, parent.ID)
	if err != nil {
		return "", ErrProductionUnproven
	}
	for _, dep := range state.ProductionRoutingDeployments(live) {
		if dep.ID == selected.ID || dep.TrafficPercent <= 0 || dep.Status != state.DeployLive {
			continue
		}
		other, err := deploymentRef(ctx, store, parent, dep)
		if err != nil || other != ref {
			return "", ErrProductionUnproven
		}
	}
	// A cutover between the reads cannot authorize a stale project.
	current, err := state.ResolveProductionDeployment(ctx, store, parent.ID)
	if err != nil || current.ID != selected.ID {
		return "", ErrProductionUnproven
	}
	rechecked, err := deploymentRef(ctx, store, parent, current)
	if err != nil || rechecked != ref {
		return "", ErrProductionUnproven
	}
	return ref, nil
}

func deploymentRef(ctx context.Context, store RuntimeReader, parent state.App, dep state.Deployment) (string, error) {
	values, err := store.RuntimeAppValuesForDeployment(ctx, parent.AccountID, parent.ID, dep.ID)
	if err != nil || values.AppID != parent.ID || values.AccountID != parent.AccountID || values.DeploymentID != dep.ID {
		return "", ErrProductionUnproven
	}
	// An opaque source that can supply SUPABASE_URL is not evidence that
	// the separately readable URL is authoritative. Never decrypt it here.
	if opaqueKey(values, productionKey) {
		return "", ErrProductionUnproven
	}
	raw, _ := plainValue(values, productionKey)
	if ref := CloudProjectRef(raw); ref != "" {
		return ref, nil
	}
	return "", ErrProductionUnproven
}

func plainValue(values state.RuntimeAppValuesSnapshot, key string) (string, bool) {
	for _, row := range values.Values {
		if row.Key == key {
			return row.Value, true
		}
	}
	for _, row := range values.Inherited {
		if row.Key == key {
			return row.Value, true
		}
	}
	return "", false
}

func opaqueKey(values state.RuntimeAppValuesSnapshot, key string) bool {
	for _, row := range values.Secrets {
		if row.Key == key {
			return true
		}
	}
	for _, row := range values.InheritedSecrets {
		if row.Key == key {
			return true
		}
	}
	if len(values.SecretGrants.OverrideEnvSecrets) != 0 {
		var refs map[string]string
		if err := json.Unmarshal(values.SecretGrants.OverrideEnvSecrets, &refs); err != nil {
			return true
		}
		_, present := refs[key]
		return present
	}
	return false
}

func HasBinding(values state.RuntimeAppValuesSnapshot) bool {
	_, present := plainValue(values, BindingKey)
	return present || opaqueKey(values, BindingKey)
}

func CheckBinding(ctx context.Context, store RuntimeReader, preview state.App, values state.RuntimeAppValuesSnapshot) error {
	if !HasBinding(values) {
		return nil
	}
	raw, _ := plainValue(values, BindingKey)
	target, valid := ReadTarget(raw)
	if !valid || opaqueKey(values, BindingKey) || !state.IsPRPreviewApp(preview) || preview.OrgID != "" ||
		preview.PreviewPrState != state.PreviewPrStateOpen || preview.PreviewExpiresAt == nil ||
		!preview.PreviewExpiresAt.After(time.Now()) || target.PRNumber != preview.PreviewPrNumber {
		return ErrStaleBinding
	}
	parent, err := Parent(ctx, store, preview)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStaleBinding, err)
	}
	ref, err := ProductionRef(ctx, store, parent)
	if err != nil || ref != target.ProductionRef || ref == target.ProjectRef {
		return ErrStaleBinding
	}
	return nil
}
