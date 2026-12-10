package bindings

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bindingcheck"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func approveRestoredObjects(policy api.BindingReleasePolicy, probes map[string]api.RestoredObjectProbe, now time.Time) (map[string]objectreadprobe.Spec, error) {
	if len(probes) > len(policy.ObjectStorageRequirements) {
		return nil, restoredObjectProbeMismatch()
	}
	var specs map[string]objectreadprobe.Spec
	if len(probes) > 0 {
		specs = make(map[string]objectreadprobe.Spec, len(probes))
	}
	for prefix, probe := range probes {
		spec, valid := probe.Spec(prefix)
		if !valid || api.RestoredObjectPolicy(spec, probe.ExpiresAt) != policy.ObjectStorageRequirements[prefix] {
			return nil, restoredObjectProbeMismatch()
		}
		_, deadline, _ := api.ParseRestoredObjectPolicy(policy.ObjectStorageRequirements[prefix])
		if !deadline.After(now) {
			return nil, api.NewProblem(http.StatusUnprocessableEntity, "restored_object_policy_expired", "Restore probe expired", "Set the policy from a fresh checked probe file before creating a run.")
		}
		specs[prefix] = spec
	}
	return specs, nil
}

func restoredObjectProbeMismatch() *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, "restored_object_probe_mismatch", "Restore probe does not match the policy", "Use the approved probe file for the exact binding and deployment scope.")
}

func restoredObjectApprovals(policy api.BindingReleasePolicy, specs map[string]objectreadprobe.Spec) (map[string]string, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	approved := make(map[string]string, len(specs))
	for prefix, spec := range specs {
		requirement := policy.ObjectStorageRequirements[prefix]
		fingerprint, _, ok := api.ParseRestoredObjectPolicy(requirement)
		if !ok || spec.Prefix != prefix || spec.Fingerprint() != fingerprint {
			return nil, state.ErrConflict
		}
		approved[prefix] = requirement
	}
	return approved, nil
}

func durableVerificationDigest(i api.AppBindingInventory, p api.BindingReleasePolicy, approved map[string]string) string {
	base := bindingcheck.VerificationReviewDigest(i, p)
	if base == "" || len(approved) == 0 {
		return base
	}
	data, _ := json.Marshal(approved)
	digest := sha256.Sum256(append([]byte(base+"\x00"), data...))
	return hex.EncodeToString(digest[:])
}

func restoredObjectRunStep(step api.BindingVerificationPlanStep) bool {
	return step.Type == api.BindingTypeObjectStorage && step.ProbeMode == api.ObjectStorageRestoredMode
}

func verificationRunStepWritesStorage(step api.BindingVerificationPlanStep) bool {
	return step.Action == "probe" && step.Type == api.BindingTypeObjectStorage && step.ProbeMode != "read" && !restoredObjectRunStep(step)
}

func runStepEvidence(item api.AppBindingInventoryItem, step api.BindingVerificationPlanStep) *api.BindingVerification {
	if restoredObjectRunStep(step) {
		return item.RestoredObjectVerification
	}
	return item.Verification
}
