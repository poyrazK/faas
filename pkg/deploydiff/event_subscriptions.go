package deploydiff

import (
	"bytes"
	"cmp"
	"encoding/json"
	"reflect"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

func diffEventSubscriptions(out *Diff, current []api.EventSubscriptionSpec, desired *[]api.EventSubscriptionSpec) {
	if desired == nil {
		return
	}
	type identity struct{ source, typ string }
	groups := func(specs []api.EventSubscriptionSpec) map[identity][]api.EventSubscriptionSpec {
		out := make(map[identity][]api.EventSubscriptionSpec)
		for _, spec := range specs {
			if spec.WorkAction == "" {
				spec.WorkAction = "invoke"
			}
			if len(spec.Filter) == 0 {
				spec.Filter = json.RawMessage(`{}`)
			}
			var filter any
			decoder := json.NewDecoder(bytes.NewReader(spec.Filter))
			decoder.UseNumber()
			if decoder.Decode(&filter) == nil {
				spec.Filter, _ = json.Marshal(filter)
			}
			spec.SchemaVersions, _ = api.NormalizeEventSchemaVersions(spec.SchemaVersions)
			id := identity{spec.Source, spec.Type}
			out[id] = append(out[id], spec)
		}
		for _, specs := range out {
			slices.SortFunc(specs, func(a, b api.EventSubscriptionSpec) int { return bytes.Compare(a.Filter, b.Filter) })
		}
		return out
	}
	before, after := groups(current), groups(*desired)
	keys := make([]identity, 0, len(before)+len(after))
	for id := range before {
		keys = append(keys, id)
	}
	for id := range after {
		if _, ok := before[id]; !ok {
			keys = append(keys, id)
		}
	}
	slices.SortFunc(keys, func(a, b identity) int {
		return cmp.Or(cmp.Compare(a.source, b.source), cmp.Compare(a.typ, b.typ))
	})
	for _, id := range keys {
		prev, next := before[id], after[id]
		if reflect.DeepEqual(prev, next) {
			continue
		}
		change := Change{Field: "event_subscription[" + id.source + " / " + id.typ + "]", Kind: ChangeModify}
		if len(prev) == 0 {
			change.Kind, change.After = ChangeAdd, AsAny(next)
		} else if len(next) == 0 {
			change.Kind, change.Before = ChangeRemove, AsAny(prev)
		} else {
			change.Before, change.After = AsAny(prev), AsAny(next)
		}
		out.Changes = append(out.Changes, change)
	}
}

// EventSubscriptionSpecFromResponse projects an active subscription into a deploy diff.
func EventSubscriptionSpecFromResponse(s api.EventSubscriptionResponse) api.EventSubscriptionSpec {
	return api.EventSubscriptionSpec{Source: s.Source, Type: s.Type, Filter: s.Filter, SchemaVersions: s.SchemaVersions,
		RoutingRetryPolicy: s.RoutingRetryPolicy, WorkPolicy: s.WorkPolicy, WorkKey: s.WorkKey,
		WorkFairnessKey: s.WorkFairnessKey, WorkAction: s.WorkAction, Ordered: s.Ordered}
}
