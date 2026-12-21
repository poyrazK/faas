package previewrepro

import (
	"strings"
	"testing"
)

func TestIncidentRepairTrackingLinkPinsSource(t *testing.T) {
	const base = "https://api.gregale.dev"
	target := ProductionFixTarget{App: "catalog", IncidentID: "regression-2d8c2bb4-8193-45e9-8a71-e18b76e9ef31",
		PRNumber: 43, CommitSHA: strings.Repeat("a", 40)}
	link := target.TrackingURL(base)
	if parsed, err := ParseProductionFixLink(link, base); err != nil || parsed != target {
		t.Fatalf("incident link lost the approved repair: %+v (%v)", parsed, err)
	}
	promotion := strings.Repeat("b", 32)
	if _, err := ParseProductionFixLink(link+"&promotion_attempt="+promotion, base); err == nil {
		t.Fatal("accepted a link for both an incident and a promotion")
	}
	if _, err := ParseProductionFixLink(strings.Replace(link, "gregale.dev", "other.example", 1), base); err == nil {
		t.Fatal("accepted a repair link from another host")
	}
	target.IncidentID, target.PromotionAttemptID = "", promotion
	if parsed, err := ParseProductionFixLink(target.TrackingURL(base), base); err != nil || parsed != target {
		t.Fatalf("promotion link lost its existing identity: %+v (%v)", parsed, err)
	}
}
