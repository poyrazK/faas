package sandboxtransfer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestRunDirect: the gateway makes the transfer; when it does not, the caller
// does, with the same outcome.
func TestRunDirect(t *testing.T) {
	limits := Options{MaxEntries: api.SandboxTransferEntriesMax, MaxBytes: api.SandboxTransferBytesMax}
	problem := func(status int, code string) func(*fakeSandboxes, http.ResponseWriter, api.SandboxTransferRequest) {
		return func(_ *fakeSandboxes, w http.ResponseWriter, _ api.SandboxTransferRequest) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(api.NewProblem(status, code, "No", "no"))
		}
	}
	gateway := func(f *fakeSandboxes, w http.ResponseWriter, r api.SandboxTransferRequest) {
		o := limits
		o.From, o.To = End{r.From.SandboxID, r.From.Token, "app"}, End{"b", "token-b", "app"}
		res, err := Run(context.Background(), f.client, o)
		if err != nil {
			f.t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(res.Capped(1))
	}
	for _, c := range []struct {
		name   string
		answer func(*fakeSandboxes, http.ResponseWriter, api.SandboxTransferRequest)
		change func(*Options)
		// asked counts calls of the route, listed the changes in the result.
		asked, listed int
	}{
		{name: "direct", answer: gateway, asked: 1, listed: 1},
		{name: "a gateway without the route", answer: func(_ *fakeSandboxes, w http.ResponseWriter, _ api.SandboxTransferRequest) {
			http.Error(w, "404 page not found", http.StatusNotFound)
		}, asked: 1, listed: 2},
		{name: "over the gateway's limits", answer: problem(http.StatusBadRequest, "validation_error"), asked: 1, listed: 2},
		{name: "busy", answer: problem(http.StatusServiceUnavailable, api.CodeCapacity), asked: 1, listed: 2},
		{name: "out of time", answer: problem(http.StatusGatewayTimeout, api.CodeInternal), asked: 1, listed: 2},
		{name: "done, but the answer was lost", answer: func(f *fakeSandboxes, w http.ResponseWriter, r api.SandboxTransferRequest) {
			gateway(f, &dropped{}, r)
			w.WriteHeader(http.StatusBadGateway)
		}, asked: 1, listed: 0},
		{name: "a caller's smaller limit", change: func(o *Options) { o.MaxBytes = 1 << 20 }, listed: 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _ := setup(t)
			f.put("a", map[string]string{"app/x": "one", "app/y": "two"})
			asked := 0
			f.transfer = func(w http.ResponseWriter, r api.SandboxTransferRequest) {
				asked++
				if r.From != (api.SandboxTransferSource{SandboxID: "a", Token: "token-a", Path: "/workspace/app"}) || r.Path != "/workspace/app" {
					t.Errorf("request %+v", r)
				}
				c.answer(f, w, r)
			}
			o := limits
			o.From, o.To = End{"a", "token-a", "app"}, End{"b", "token-b", "app"}
			if c.change != nil {
				c.change(&o)
			}
			res, err := RunDirect(context.Background(), f.client, o)
			applied(t, res, err)
			if asked != c.asked || len(res.Changes) != c.listed || f.get("b", "app/x") != "one" || f.get("b", "app/y") != "two" {
				t.Fatalf("asked %d, %+v", asked, res)
			}
			if c.listed == 1 && (res.Total("changes", 1) != 2 || res.Capped(1).Total("changes", 1) != 2) {
				t.Fatalf("a cut list lost its length: %+v", res.Totals)
			}
		})
	}
}

// TestRunDirectStops: a dry run asks the gateway nothing, and a caller that
// gave up does not start over.
func TestRunDirectStops(t *testing.T) {
	f, _ := setup(t)
	f.put("a", map[string]string{"app/x": "one"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	asked := 0
	f.transfer = func(w http.ResponseWriter, _ api.SandboxTransferRequest) {
		asked++
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	o := Options{From: End{"a", "token-a", "app"}, To: End{"b", "token-b", "app"}, DryRun: true,
		MaxEntries: api.SandboxTransferEntriesMax, MaxBytes: api.SandboxTransferBytesMax}
	if res, err := RunDirect(ctx, f.client, o); err != nil || len(res.Changes) != 1 || asked != 0 {
		t.Fatalf("dry run: %+v %v, asked %d", res, err, asked)
	}
	o.DryRun = false
	if _, err := RunDirect(ctx, f.client, o); err == nil || !errors.Is(ctx.Err(), context.Canceled) || asked != 1 || f.syncs != 0 {
		t.Fatalf("cancelled: %v, asked %d, %d syncs", err, asked, f.syncs)
	}
}

// dropped is an answer nobody receives.
type dropped struct{}

func (*dropped) Header() http.Header         { return http.Header{} }
func (*dropped) Write(p []byte) (int, error) { return len(p), nil }
func (*dropped) WriteHeader(int)             {}
