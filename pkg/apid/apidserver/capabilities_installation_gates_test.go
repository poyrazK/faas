package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// Hunt 34 H34-16/16b: `feature list` showed crash snapshots, production forks
// and on-demand profiling as available on an installation that refused every
// request for them. Each follows its installation gate, as do image runs
// (FAAS_IMAGE_RUNS, whose route answers 501 while it is off).
func TestCapabilitiesFollowInstallationGates(t *testing.T) {
	for _, on := range []bool{true, false} {
		recorder := apidserver.CapabilitiesWithInstallationGates(on, on, on, on)
		var response api.CapabilitiesResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		for _, key := range []string{"crash-snapshots", "production-forks", "profile-captures", "image-runs"} {
			found := false
			for _, capability := range response.Capabilities {
				if capability.Key != key {
					continue
				}
				found = true
				if capability.Enabled != on {
					t.Errorf("gates %t: %s enabled = %t", on, key, capability.Enabled)
				}
				if !on && capability.UnavailableReason != api.CapabilityUnavailableRuntime {
					t.Errorf("%s reason = %q, want runtime", key, capability.UnavailableReason)
				}
			}
			if !found {
				t.Fatalf("capability %q missing", key)
			}
		}
	}
}

// Prod findings 2026-11-15 #25: app tasks, TCP/UDP listeners and the Data
// API were listed as available while their runtime was off.
func TestCapabilitiesFollowRuntimeGates(t *testing.T) {
	for _, tc := range []struct {
		appTasks, tcp, udp bool
	}{{}, {appTasks: true, tcp: true}, {udp: true}} {
		var response api.CapabilitiesResponse
		if err := json.Unmarshal(apidserver.CapabilitiesWithRuntimeGates(tc.appTasks, tc.tcp, tc.udp).Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		// No managed PostgreSQL bindings are configured, so the Data API
		// is never available here.
		want := map[string]bool{"app-tasks": tc.appTasks, "tcp-listeners": tc.tcp, "udp-listeners": tc.udp, "data-api": false}
		for _, capability := range response.Capabilities {
			on, ok := want[capability.Key]
			if !ok {
				continue
			}
			delete(want, capability.Key)
			if capability.Enabled != on {
				t.Errorf("%+v: %s enabled = %t, want %t", tc, capability.Key, capability.Enabled, on)
			}
			if !on && capability.UnavailableReason != api.CapabilityUnavailableRuntime {
				t.Errorf("%s reason = %q, want runtime", capability.Key, capability.UnavailableReason)
			}
			// Agent eval 2026-11-24: "tcp-listeners unavailable" was read
			// as "private TCP is off". The detail names public ports and
			// says private TCP between apps does not depend on them.
			if !on && (capability.Key == "tcp-listeners" || capability.Key == "udp-listeners") &&
				(!strings.Contains(capability.UnavailableDetail, "Public ") || !strings.Contains(capability.UnavailableDetail, "is not about")) {
				t.Errorf("%s detail = %q, want public ports named and private TCP ruled out", capability.Key, capability.UnavailableDetail)
			}
		}
		if len(want) != 0 {
			t.Fatalf("capabilities missing: %v", want)
		}
	}
}

// Prod hunt 2026-11-28: AI access tokens were listed as available and could
// be created, while their documented host answered "No such app".
func TestAIAccessTokensFollowThePublicHost(t *testing.T) {
	for _, on := range []bool{true, false} {
		var response api.CapabilitiesResponse
		if err := json.Unmarshal(apidserver.CapabilitiesWithAIAccessTokenHost(on, api.PlanScale).Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, capability := range response.Capabilities {
			if capability.Key != "ai-access-tokens" {
				continue
			}
			found = true
			// With the host on, the preview's platform flag (off on a bare
			// server) still decides; it is never blamed on the host.
			blamesHost := strings.Contains(capability.UnavailableDetail, "public host")
			if on && blamesHost {
				t.Errorf("host on: detail %q still blames the host", capability.UnavailableDetail)
			}
			if !on && (capability.Enabled || capability.UnavailableReason != api.CapabilityUnavailableRuntime || !blamesHost) {
				t.Errorf("host off: enabled %t reason %q detail %q", capability.Enabled, capability.UnavailableReason, capability.UnavailableDetail)
			}
		}
		if !found {
			t.Fatal("ai-access-tokens missing from the capability list")
		}
	}

	// A plan that excludes the gateway is told so, not that the host is off.
	var free api.CapabilitiesResponse
	if err := json.Unmarshal(apidserver.CapabilitiesWithAIAccessTokenHost(false, api.PlanFree).Body.Bytes(), &free); err != nil {
		t.Fatal(err)
	}
	for _, capability := range free.Capabilities {
		if capability.Key == "ai-access-tokens" && capability.UnavailableReason != api.CapabilityUnavailableRuntime &&
			strings.Contains(capability.UnavailableDetail, "public host") {
			t.Errorf("free plan: reason %q but detail %q blames the host", capability.UnavailableReason, capability.UnavailableDetail)
		}
	}

	// Creating a token is refused while the host is off: it would have
	// nowhere to be used.
	if recorder, reached := apidserver.CreateAIAccessTokenWithHost(false); reached || recorder.Code != http.StatusForbidden ||
		!strings.Contains(recorder.Body.String(), "public host") {
		t.Errorf("host off: create reached %t, status %d, body %s", reached, recorder.Code, recorder.Body.String())
	}
	if _, reached := apidserver.CreateAIAccessTokenWithHost(true); !reached {
		t.Error("host on: create did not reach the handler")
	}
}

// Interactive sessions (exec -it, cp, port-forward, postgres connect) need
// FAAS_INTERACTIVE_APP_TASKS on top of the app-task API; app-tasks alone used
// to advertise them while every session answered 501.
func TestInteractiveAppSessionsCapabilityFollowsItsGate(t *testing.T) {
	read := func(appTasks, interactive bool) (tasks, sessions api.CapabilityStatus) {
		t.Helper()
		recorder := apidserver.CapabilitiesWithAppTaskGates(appTasks, interactive)
		var response api.CapabilitiesResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		for _, capability := range response.Capabilities {
			switch capability.Key {
			case "app-tasks":
				tasks = capability
			case "interactive-app-sessions":
				sessions = capability
			}
		}
		if tasks.Key == "" || sessions.Key == "" {
			t.Fatalf("app-tasks or interactive-app-sessions missing from %d capabilities", len(response.Capabilities))
		}
		return tasks, sessions
	}
	if tasks, sessions := read(false, false); tasks.Enabled || sessions.Enabled {
		t.Fatalf("app task API off: app-tasks=%v sessions=%v, want both off", tasks.Enabled, sessions.Enabled)
	}
	if _, sessions := read(false, true); sessions.Enabled {
		t.Fatal("interactive sessions advertised while the app-task API is off")
	}
	tasks, sessions := read(true, false)
	if sessions.Enabled {
		t.Fatal("interactive sessions advertised while FAAS_INTERACTIVE_APP_TASKS is off")
	}
	tasksOnly := tasks.Enabled
	tasks, sessions = read(true, true)
	if sessions.Enabled != tasks.Enabled || tasks.Enabled != tasksOnly {
		t.Fatalf("both gates on: app-tasks=%v sessions=%v (app-tasks alone %v); want sessions to follow app-tasks", tasks.Enabled, sessions.Enabled, tasksOnly)
	}
}

// ADR-20261209094558: checkpoints and named volumes are hidden while apid's
// switch for them (or for persistent sessions) is off, so the CLI and the
// MCP server do not offer what every request would refuse. Sandbox tools
// (ADR-20261218142233) also need checkpoints.
func TestSandboxCheckpointsAndVolumesFollowTheirSwitches(t *testing.T) {
	for _, tc := range []struct {
		persistent, checkpoints, volumes, tools bool
		hideCheckpoints, hideVolumes, showTools bool
	}{
		{hideCheckpoints: true, hideVolumes: true},
		{checkpoints: true, volumes: true, tools: true, hideCheckpoints: true, hideVolumes: true},
		{persistent: true, hideCheckpoints: true, hideVolumes: true},
		{persistent: true, checkpoints: true, hideVolumes: true},
		{persistent: true, volumes: true, tools: true, hideCheckpoints: true},
		{persistent: true, checkpoints: true, volumes: true},
		{persistent: true, checkpoints: true, tools: true, hideVolumes: true, showTools: true},
	} {
		var response api.CapabilitiesResponse
		recorder := apidserver.CapabilitiesWithSandboxSwitches(tc.persistent, tc.checkpoints, tc.volumes, tc.tools)
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		if got := slices.Contains(response.HiddenCapabilities, "sandbox-checkpoints"); got != tc.hideCheckpoints {
			t.Errorf("%+v: sandbox-checkpoints hidden = %t", tc, got)
		}
		if got := slices.Contains(response.HiddenCapabilities, "sandbox-named-volumes"); got != tc.hideVolumes {
			t.Errorf("%+v: sandbox-named-volumes hidden = %t", tc, got)
		}
		if got := slices.Contains(response.HiddenCapabilities, "sandbox-tools"); got == tc.showTools {
			t.Errorf("%+v: sandbox-tools hidden = %t", tc, got)
		}
	}
}

// ADR-20261027090013 step 14: the code interpreter is hidden until the
// operator names its published image.
func TestCodeInterpreterFollowsItsImage(t *testing.T) {
	for image, hidden := range map[string]bool{"": true, "ghcr.io/onebox-faas/sandbox-code-interpreter@sha256:ab": false} {
		var response api.CapabilitiesResponse
		recorder := apidserver.CapabilitiesWithCodeInterpreterImage(image)
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		if got := slices.Contains(response.HiddenCapabilities, "sandbox-code-interpreter"); got != hidden {
			t.Errorf("image %q: sandbox-code-interpreter hidden = %t, want %t", image, got, hidden)
		}
	}
}

// ADR-20261128180407: Ubuntu is hidden until the operator names its image or
// turns its platform base on.
func TestUbuntuSandboxFollowsItsSwitches(t *testing.T) {
	for _, tc := range []struct {
		image        string
		base, hidden bool
	}{{"", false, true}, {"ghcr.io/onebox-faas/sandbox-ubuntu@sha256:ab", false, false}, {"", true, false}} {
		var response api.CapabilitiesResponse
		recorder := apidserver.CapabilitiesWithUbuntu(tc.image, tc.base)
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		if got := slices.Contains(response.HiddenCapabilities, "sandbox-ubuntu"); got != tc.hidden {
			t.Errorf("%+v: sandbox-ubuntu hidden = %t", tc, got)
		}
	}
}

// ADR-20261225075804 amendment 2: private networking is hidden until one of
// its switches is on.
func TestSandboxPrivateNetworkingFollowsItsSwitches(t *testing.T) {
	for _, tc := range []struct{ apps, callers, groups, hidden bool }{
		{hidden: true}, {apps: true}, {callers: true}, {groups: true},
	} {
		var response api.CapabilitiesResponse
		recorder := apidserver.CapabilitiesWithPrivateNetworking(tc.apps, tc.callers, tc.groups)
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		if got := slices.Contains(response.HiddenCapabilities, "sandbox-private-networking"); got != tc.hidden {
			t.Errorf("%+v: sandbox-private-networking hidden = %t", tc, got)
		}
	}
}

// Desktop runs (ADR-20261215080439 amendment 4) are hidden while apid's
// FAAS_SANDBOX_DESKTOP_RUNS switch is off, so the CLI drops `sandbox-desktop
// run` and the MCP server its start tool, and are listed as unavailable.
func TestDesktopRunsFollowItsSwitch(t *testing.T) {
	for _, on := range []bool{false, true} {
		var response api.CapabilitiesResponse
		recorder := apidserver.CapabilitiesWithDesktopRuns(on)
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("status %d: %v", recorder.Code, err)
		}
		if got := slices.Contains(response.HiddenCapabilities, "desktop-runs"); got == on {
			t.Errorf("switch on = %t: desktop-runs hidden = %t", on, got)
		}
		i := slices.IndexFunc(response.Capabilities, func(c api.CapabilityStatus) bool { return c.Key == "desktop-runs" })
		if i < 0 {
			t.Fatal("desktop-runs is not listed")
		}
		if got := response.Capabilities[i].Enabled; got != on {
			t.Errorf("switch on = %t: desktop-runs enabled = %t", on, got)
		}
	}
}

// ADR-20261223230500 §6: one-call browser runs are a capability of their
// own, so desktop runs being offered shows no browser run command or tool.
func TestBrowserRunsFollowTheirSwitch(t *testing.T) {
	for name, tc := range map[string]struct {
		recorder *httptest.ResponseRecorder
		hidden   bool
	}{
		"on": {apidserver.CapabilitiesWithBrowserRuns(true), false}, "off": {apidserver.CapabilitiesWithBrowserRuns(false), true},
		"desktop runs only": {apidserver.CapabilitiesWithDesktopRuns(true), true},
	} {
		var response api.CapabilitiesResponse
		if err := json.Unmarshal(tc.recorder.Body.Bytes(), &response); err != nil {
			t.Fatalf("%s: status %d: %v", name, tc.recorder.Code, err)
		}
		if got := slices.Contains(response.HiddenCapabilities, "browser-runs"); got != tc.hidden {
			t.Errorf("%s: browser-runs hidden = %t, want %t", name, got, tc.hidden)
		}
	}
}
