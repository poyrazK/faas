package gpuendpoints

import (
	"errors"
	"testing"
)

type capabilitiesOnly struct {
	Provider
	capabilities Capabilities
}

func (c capabilitiesOnly) Capabilities() Capabilities { return c.capabilities }

func factoryFor(change func(*Capabilities)) map[string]Factory {
	return map[string]Factory{"fake": func(BackendConfig, func(string) string) (Provider, error) {
		capabilities := goodCapabilities()
		change(&capabilities)
		return capabilitiesOnly{capabilities: capabilities}, nil
	}}
}

func TestRegistryRefusesBackendsThatCannotServeOrBill(t *testing.T) {
	for name, change := range map[string]func(*Capabilities){
		"queue only":             func(c *Capabilities) { c.HTTPIngress = false },
		"usage lost on deletion": func(c *Capabilities) { c.UsageAfterDelete = false },
		"no classes":             func(c *Capabilities) { c.GPUClasses = nil },
		"unknown class":          func(c *Capabilities) { c.GPUClasses = []GPUClass{"a100"} },
	} {
		if _, err := NewRegistry(testConfig(), noEnv, factoryFor(change)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPlacementOrderAndFailClosed(t *testing.T) {
	config := testConfig()
	second := config.Backends[0]
	second.ID = "backend-b"
	config.Backends = append(config.Backends, second)
	config.Placement[testRegion] = []string{"backend-b", "backend-a"}
	registry, err := NewRegistry(config, noEnv, factoryFor(func(*Capabilities) {}))
	if err != nil {
		t.Fatal(err)
	}
	for want, usable := range map[string]func(Backend) bool{
		"backend-b": func(Backend) bool { return true },
		"backend-a": func(b Backend) bool { return b.ID != "backend-b" },
	} {
		if backend, err := registry.Place(testSpec(), usable); err != nil || backend.ID != want {
			t.Errorf("placed on %q (%v), want %s", backend.ID, err, want)
		}
	}

	placed := registry.backends["backend-a"].Fingerprint
	config.Backends[0].SecretEnv = map[string]string{"api-key": "GPU_KEY_2"}
	rotated, err := NewRegistry(config, noEnv, factoryFor(func(*Capabilities) {}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rotated.Resolve("backend-a", placed); err != nil {
		t.Errorf("key rotation changed placement: %v", err)
	}
	config.Backends[0].Namespace = "another-team"
	repurposed, err := NewRegistry(config, noEnv, factoryFor(func(*Capabilities) {}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repurposed.Resolve("backend-a", placed); !errors.Is(err, ErrUnavailable) {
		t.Errorf("repurposed backend: %v", err)
	}
}

func TestSpecValidate(t *testing.T) {
	if err := testSpec().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Spec){
		"tag instead of digest": func(s *Spec) { s.Image = "registry.example/model:latest" },
		"no spend cap":          func(s *Spec) { s.MonthlySpendCapMillicents = 0 },
		"card name as class":    func(s *Spec) { s.GPUClass = "l4" },
		"no workers":            func(s *Spec) { s.MaxWorkers = 0 },
		"too many workers":      func(s *Spec) { s.MaxWorkers = MaxWorkersCeiling + 1 },
		"relative health path":  func(s *Spec) { s.HealthPath = "healthz" },
		"port":                  func(s *Spec) { s.Port = 70000 },
	} {
		spec := testSpec()
		change(&spec)
		if err := spec.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMoneyRoundsUp(t *testing.T) {
	for _, test := range []struct{ got, want int64 }{
		{CustomerRate(100_000), 105_000}, {CustomerRate(1), 2}, {CustomerRate(22_201), 23_312},
		{Charge(3_600_000, 105_000), 105_000}, {Charge(1, 105_000), 1}, {Charge(0, 105_000), 0},
	} {
		if test.got != test.want {
			t.Errorf("got %d, want %d", test.got, test.want)
		}
	}
}
