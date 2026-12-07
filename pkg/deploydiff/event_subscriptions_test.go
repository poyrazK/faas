package deploydiff

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEventSubscriptionDiffReportsReplacement(t *testing.T) {
	spec := func(eventType, filter string) api.EventSubscriptionSpec {
		return api.EventSubscriptionSpec{Source: "orders", Type: eventType, Filter: json.RawMessage(filter)}
	}
	baseline := Baseline{EventSubscriptions: []api.EventSubscriptionSpec{
		spec("order.cancelled", `{}`), spec("order.paid", `{"data":{"region":"old"}}`),
	}}
	desired := []api.EventSubscriptionSpec{spec("order.paid", `{"data":{"region":"new"}}`), spec("order.shipped", `{}`)}
	result := Compute("orders", api.PlanPro, baseline, Pending{EventSubscriptions: &desired})
	if len(result.Changes) != 3 ||
		result.Changes[0].Kind != ChangeRemove ||
		result.Changes[1].Kind != ChangeModify ||
		result.Changes[2].Kind != ChangeAdd {
		t.Fatalf("unexpected changes: %+v", result.Changes)
	}
	if diff := Compute("orders", api.PlanPro, baseline, Pending{}); len(diff.Changes) != 0 {
		t.Fatalf("omitted declaration changed subscriptions: %+v", diff.Changes)
	}
	empty := []api.EventSubscriptionSpec{}
	if diff := Compute("orders", api.PlanPro, baseline, Pending{EventSubscriptions: &empty}); len(diff.Changes) != 2 {
		t.Fatalf("empty declaration should clear subscriptions: %+v", diff.Changes)
	}
}
