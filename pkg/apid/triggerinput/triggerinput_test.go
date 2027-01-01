// adr: 20261231100000
package triggerinput_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/triggerinput"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSlug(t *testing.T) {
	for slug, valid := range map[string]bool{
		"orders": true, "a": true, "orders-2": true, "a" + strings.Repeat("b", 62): true,
		"": false, "Orders": false, "2orders": false, "-a": false, "Bad Slug/../x": false, "a_b": false, "a\n": false,
		"a" + strings.Repeat("b", 63): false,
	} {
		if got := triggerinput.Slug(slug) == nil; got != valid {
			t.Errorf("Slug(%q) valid = %v, want %v", slug, got, valid)
		}
	}
}

func TestSettingsValidate(t *testing.T) {
	n := func(v int) *int { return &v }
	text := func(v string) *string { return &v }
	for _, c := range []struct {
		name     string
		settings triggerinput.Settings
		want     string // the field refused, empty when valid
	}{
		{"nothing set", triggerinput.Settings{}, ""},
		{"lowest", triggerinput.Settings{BatchSizeMax: n(1), BatchWindowMs: n(10), MaxAttempts: n(1), PayloadMaxBytes: n(1024), BrokerPoisonStrategy: text("commit")}, ""},
		{"highest", triggerinput.Settings{BatchSizeMax: n(5000), BatchWindowMs: n(600000), MaxAttempts: n(25), PayloadMaxBytes: n(67108864), BrokerPoisonStrategy: text("seek-to-offset")}, ""},
		{"zero batch", triggerinput.Settings{BatchSizeMax: n(0)}, "batch_size_max"},
		{"short window", triggerinput.Settings{BatchWindowMs: n(9)}, "batch_window_ms"},
		{"attempts past int32", triggerinput.Settings{MaxAttempts: n(4294967297)}, "max_attempts"},
		{"small payload", triggerinput.Settings{PayloadMaxBytes: n(5)}, "payload_max_bytes"},
		{"strategy", triggerinput.Settings{BrokerPoisonStrategy: text("skip")}, "broker_poison_strategy"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := c.settings.Validate()
			if c.want == "" && p != nil {
				t.Fatalf("Validate() = %v, want nil", p)
			}
			if c.want != "" && (p == nil || p.Status != http.StatusBadRequest || !strings.Contains(p.Detail, c.want)) {
				t.Fatalf("Validate() = %v, want a 400 naming %s", p, c.want)
			}
		})
	}
}

func TestFilter(t *testing.T) {
	exists := &api.FilterCriteria{AND: []api.FilterCriteriaClause{{Op: api.FilterCriteriaOpExists, Field: "x"}}}
	if raw, p := triggerinput.Filter(api.TriggerKindQueue, exists); p != nil || string(raw) != `{"$and":[{"op":"exists","field":"x"}]}` {
		t.Fatalf("Filter = %s, %v", raw, p)
	}
	if raw, p := triggerinput.Filter(api.TriggerKindQueue, &api.FilterCriteria{}); p != nil || raw != nil {
		t.Fatalf("empty filter = %s, %v, want none", raw, p)
	}
	broken := &api.FilterCriteria{AND: []api.FilterCriteriaClause{{Op: "regex"}}}
	if _, p := triggerinput.FilterPatch(api.TriggerKindQueue, broken); p == nil || p.Status != http.StatusUnprocessableEntity {
		t.Fatalf("broken filter = %v, want a 422", p)
	}
	if _, p := triggerinput.Filter(api.TriggerKindCron, exists); p == nil {
		t.Fatal("a cron trigger took a filter")
	}
	if patch, p := triggerinput.FilterPatch(api.TriggerKindQueue, nil); p != nil || patch != nil {
		t.Fatalf("absent patch = %v, %v, want the filter unchanged", patch, p)
	}
	patch, p := triggerinput.FilterPatch(api.TriggerKindQueue, &api.FilterCriteria{})
	if p != nil || patch == nil || string(*patch) != "{}" {
		t.Fatalf("empty patch = %v, %v, want {}", patch, p)
	}
	if triggerinput.StoredFilter(*patch) != nil || triggerinput.StoredFilter(nil) != nil {
		t.Fatal("a cleared filter is shown")
	}
	if got := triggerinput.StoredFilter([]byte(`{"$and":[{"op":"exists","field":"x"}]}`)); got == nil || got.AND[0].Field != "x" {
		t.Fatalf("StoredFilter = %+v", got)
	}
}

func TestRecordStateAndStoreProblem(t *testing.T) {
	if triggerinput.RecordState("") != nil || triggerinput.RecordState("dead_letter") != nil || triggerinput.RecordState("bogus") == nil {
		t.Fatal("RecordState accepts the wrong states")
	}
	if p := triggerinput.StoreProblem(fmt.Errorf("create: %w", state.ErrConflict)); p == nil || p.Status != http.StatusConflict {
		t.Fatalf("conflict = %v, want a 409", p)
	}
	if p := triggerinput.StoreProblem(state.ErrInvalidArgument); p == nil || p.Status != http.StatusBadRequest {
		t.Fatalf("invalid argument = %v, want a 400", p)
	}
	if p := triggerinput.StoreProblem(errors.New("connection reset")); p != nil {
		t.Fatalf("other error = %v, want nil", p)
	}
}
