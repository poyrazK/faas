package api_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobTestGateValidation(t *testing.T) {
	zero, negative, high := 0, -1, api.CIJUnitMaxCases+1
	exception := api.SandboxJobQuarantine{Suite: "unit", Class: "db", Name: "race", Reason: "under review", ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	spec := api.CreateSandboxJobRequest{Command: []string{"tests"}, JUnitFile: "junit.xml", TestGate: &api.SandboxJobTestGate{
		Mode: "fail", MaxFailures: &zero, Quarantine: []api.SandboxJobQuarantine{exception},
	}}
	if p := spec.ValidateDefinition(); p != nil {
		t.Fatal(p)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var saved api.CreateSandboxJobRequest
	if err = json.Unmarshal(raw, &saved); err != nil || !spec.SamePlan(saved) {
		t.Fatalf("zero threshold or expiry lost on round trip %s %v", raw, err)
	}
	saved.TestGate.Quarantine[0].ExpiresAt = exception.ExpiresAt.Add(time.Hour)
	if spec.SamePlan(saved) {
		t.Fatal("an extended exception must create a new revision")
	}
	for name, change := range map[string]func(*api.SandboxJobTestGate){
		"bad mode":     func(g *api.SandboxJobTestGate) { g.Mode = "ignore" },
		"no checks":    func(g *api.SandboxJobTestGate) { g.MaxFailures = nil },
		"negative":     func(g *api.SandboxJobTestGate) { g.MaxFailures = &negative },
		"too many":     func(g *api.SandboxJobTestGate) { g.MaxErrors = &high },
		"min zero":     func(g *api.SandboxJobTestGate) { g.MinTests = &zero },
		"min too high": func(g *api.SandboxJobTestGate) { g.MinTests = &high },
		"duplicate":    func(g *api.SandboxJobTestGate) { g.Quarantine = append(g.Quarantine, exception) },
		"blank name":   func(g *api.SandboxJobTestGate) { g.Quarantine[0].Name = " " },
		"long class": func(g *api.SandboxJobTestGate) {
			g.Quarantine[0].Class = strings.Repeat("x", api.CIJUnitNameMaxBytes+1)
		},
		"control":      func(g *api.SandboxJobTestGate) { g.Quarantine[0].Suite = "a\nb" },
		"blank reason": func(g *api.SandboxJobTestGate) { g.Quarantine[0].Reason = " " },
		"long reason": func(g *api.SandboxJobTestGate) {
			g.Quarantine[0].Reason = strings.Repeat("x", api.SandboxJobQuarantineReasonMaxBytes+1)
		},
		"no expiry": func(g *api.SandboxJobTestGate) { g.Quarantine[0].ExpiresAt = time.Time{} },
		"too many rules": func(g *api.SandboxJobTestGate) {
			for i := range api.SandboxJobQuarantineMax {
				next := exception
				next.Name = string(rune('a' + i))
				g.Quarantine = append(g.Quarantine, next)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var req api.CreateSandboxJobRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Fatal(err)
			}
			change(req.TestGate)
			if req.ValidateDefinition() == nil {
				t.Fatal("accepted invalid test gate")
			}
		})
	}
	spec.TestGate = &api.SandboxJobTestGate{Mode: "warn", RequireReport: true}
	if p := spec.ValidateDefinition(); p != nil {
		t.Fatal(p)
	}
	spec.JUnitFile = ""
	if spec.ValidateDefinition() == nil {
		t.Fatal("accepted test gate without junit_file")
	}
}
