package sandboxdata_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestExecKeepAwake(t *testing.T) {
	// One cent pays for 360 s at 10 cents an hour.
	for name, tc := range map[string]struct {
		body    string
		off     bool
		code    string
		timeout int64
	}{
		"spend limit":      {body: `"background":true,"keep_awake":{"spend_limit_cents":1,"quiet_ms":5000}`, timeout: 360_000},
		"plan limit":       {body: `"background":true,"keep_awake":{"spend_limit_cents":1000,"quiet_ms":5000}`, timeout: 86_400_000},
		"own timeout":      {body: `"background":true,"timeout_ms":9000,"keep_awake":{"spend_limit_cents":1000,"quiet_ms":5000}`, timeout: 9000},
		"timeout and cent": {body: `"background":true,"timeout_ms":900000,"keep_awake":{"spend_limit_cents":1,"quiet_ms":5000}`, timeout: 360_000},
		"no spend limit":   {body: `"background":true,"keep_awake":{}`, code: api.CodeValidation},
		"foreground":       {body: `"keep_awake":{"spend_limit_cents":1}`, code: api.CodeValidation},
		"over the plan":    {body: `"background":true,"timeout_ms":86400001,"keep_awake":{"spend_limit_cents":1}`, code: api.CodeAgentLimit},
		"switched off":     {body: `"background":true,"keep_awake":{"spend_limit_cents":1}`, off: true, code: api.CodeSandboxUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			f, c := newFixture(t), placed()
			if !tc.off {
				c.KeepAwakeMaxMillis, c.HourMillicentsMax = 86_400_000, 10_000
			}
			rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/exec", f.token(t, c), strings.NewReader(`{"cmd":"work",`+tc.body+`}`))
			if tc.code != "" {
				if got := problemCode(t, rec); got != tc.code || len(f.vmmd.requests()) != 0 {
					t.Fatalf("%d %s after %d guest calls", rec.Code, got, len(f.vmmd.requests()))
				}
				return
			}
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			req := f.vmmd.requests()[0]
			if !req.KeepAwake || req.KeepAwakeQuietMillis != 5000 || req.TimeoutMillis != tc.timeout {
				t.Fatalf("guest request %+v", req)
			}
		})
	}
}
