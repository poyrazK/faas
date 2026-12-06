package apidserver

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres/releasewriter"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSingleWriterPromotionEvidence(t *testing.T) {
	i := releasewriter.Intent{App: "app", Scope: "default", SourceDeployment: "source", TargetDeployment: "target"}
	r := api.DeploymentPromotionReceipt{AttemptID: "attempt", RequestHash: "hash", AppID: i.App, Scope: i.Scope,
		DeploymentID: i.TargetDeployment, ExpectedServingDeploymentID: i.SourceDeployment, AcceptedAt: time.Now()}
	if !matchesSingleWriterPromotion(r, i, "attempt", "hash") {
		t.Fatal("exact receipt refused")
	}
	for name, change := range map[string]func(*api.DeploymentPromotionReceipt){
		"attempt":  func(r *api.DeploymentPromotionReceipt) { r.AttemptID = "other" },
		"request":  func(r *api.DeploymentPromotionReceipt) { r.RequestHash = "other" },
		"source":   func(r *api.DeploymentPromotionReceipt) { r.ExpectedServingDeploymentID = "other" },
		"target":   func(r *api.DeploymentPromotionReceipt) { r.DeploymentID = "other" },
		"scope":    func(r *api.DeploymentPromotionReceipt) { r.Scope = "other" },
		"project":  func(r *api.DeploymentPromotionReceipt) { r.ProjectID = "other" },
		"accepted": func(r *api.DeploymentPromotionReceipt) { r.AcceptedAt = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			wrong := r
			change(&wrong)
			if matchesSingleWriterPromotion(wrong, i, "attempt", "hash") {
				t.Fatal("mismatched receipt accepted")
			}
		})
	}
}

func TestSingleWriterNeedsSoleLiveTargetAfterPreparation(t *testing.T) {
	i := releasewriter.Intent{Scope: "default", SourceDeployment: "source", TargetDeployment: "target"}
	old := state.Deployment{ID: i.SourceDeployment, Scope: i.Scope, TrafficPercent: 0}
	target := state.Deployment{ID: i.TargetDeployment, Scope: i.Scope, TrafficPercent: 100}
	if !soleWriterTraffic([]state.Deployment{old, target}, i) {
		t.Fatal("sole target refused")
	}
	old.TrafficPercent = 1
	if soleWriterTraffic([]state.Deployment{target, old}, i) {
		t.Fatal("traffic still reaches old deployment")
	}
	if soleWriterTraffic([]state.Deployment{old}, i) {
		t.Fatal("absent target accepted")
	}
	target.Scope = "other"
	if soleWriterTraffic([]state.Deployment{target}, i) {
		t.Fatal("foreign scope accepted")
	}
}
