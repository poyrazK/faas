package envconfig_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestLimit(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		problem bool
	}{
		{raw: "", want: envconfig.DefaultLimit},
		{raw: "1", want: 1},
		{raw: "100", want: api.ConfigRevisionsListMax},
		{raw: "0", problem: true},
		{raw: "101", problem: true},
		{raw: "-3", problem: true},
		{raw: "ten", problem: true},
	}
	for _, tt := range tests {
		got, problem := envconfig.Limit(tt.raw)
		if (problem != nil) != tt.problem {
			t.Fatalf("Limit(%q) problem = %v, want problem %v", tt.raw, problem, tt.problem)
		}
		if problem != nil && problem.Status != http.StatusBadRequest {
			t.Fatalf("Limit(%q) status = %d", tt.raw, problem.Status)
		}
		if problem == nil && got != tt.want {
			t.Fatalf("Limit(%q) = %d, want %d", tt.raw, got, tt.want)
		}
	}
}

func TestHistory(t *testing.T) {
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	version := func(n int64, values string) state.ProjectEnvironmentConfig {
		return state.ProjectEnvironmentConfig{Version: n, ConfigHash: "h", Values: json.RawMessage(values), CreatedAt: at.Add(time.Duration(n) * time.Hour)}
	}
	// Newest first: v3 removes A and changes B, v2 adds B, v1 adds A.
	versions := []state.ProjectEnvironmentConfig{
		version(3, `{"B":"2","C":"x"}`),
		version(2, `{"A":"1","B":"1","C":"x"}`),
		version(1, `{"A":"1","C":"x"}`),
	}
	tests := []struct {
		name     string
		versions []state.ProjectEnvironmentConfig
		shown    int
		want     map[int64][]string // version -> "kind key" changes
	}{
		{name: "all, oldest from empty", versions: versions, shown: 3,
			want: map[int64][]string{3: {"removed A", "changed B"}, 2: {"added B"}, 1: {"added A", "added C"}}},
		{name: "extra version is only a base", versions: versions, shown: 2,
			want: map[int64][]string{3: {"removed A", "changed B"}, 2: {"added B"}}},
		{name: "none", shown: 20, want: map[int64][]string{}},
		{name: "unchanged document", versions: []state.ProjectEnvironmentConfig{version(2, `{"A":"1"}`), version(1, `{"A":"1"}`)}, shown: 1,
			want: map[int64][]string{2: nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := envconfig.History(tt.versions, tt.shown)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d versions, want %d", len(got), len(tt.want))
			}
			for i, v := range got {
				if i > 0 && v.Version >= got[i-1].Version {
					t.Fatalf("not newest first: %+v", got)
				}
				var changes []string
				for _, c := range v.Changes {
					changes = append(changes, c.Kind+" "+c.Key)
				}
				want := tt.want[v.Version]
				if len(changes) != len(want) {
					t.Fatalf("v%d changes = %v, want %v", v.Version, changes, want)
				}
				for j := range want {
					if changes[j] != want[j] {
						t.Fatalf("v%d changes = %v, want %v", v.Version, changes, want)
					}
				}
				if v.CreatedAt == "" {
					t.Fatalf("v%d has no created_at", v.Version)
				}
			}
		})
	}
}

func TestHistoryRejectsBadDocument(t *testing.T) {
	_, err := envconfig.History([]state.ProjectEnvironmentConfig{{Version: 1, Values: json.RawMessage(`[1]`)}}, 1)
	if err == nil {
		t.Fatal("non-object document accepted")
	}
}
