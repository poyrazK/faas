package main

// adr: 20261129160000 — before vmmd captures a session as a saved template
// it asks how many session environment variables are set; the answer
// counts them and never names them. Only vmmd sends session_state.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxSessionStateCountsEnvWithoutNames(t *testing.T) {
	f := newSandboxFixture(t)
	var st sandboxproto.SessionStateResult
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionState}, nil, nil).decode(t, &st)
	if st.EnvCount != 0 {
		t.Fatalf("fresh session env_count = %d, want 0", st.EnvCount)
	}

	f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionEnv, Env: map[string]string{"API_KEY": "s3cret", "MODE": "x"}}, nil, nil).
		decode(t, &sandboxproto.SessionEnvResult{})
	r := f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionState}, nil, nil)
	r.decode(t, &st)
	if st.EnvCount != 2 {
		t.Fatalf("env_count = %d, want 2", st.EnvCount)
	}
	if raw := string(r.raw); strings.Contains(raw, "API_KEY") || strings.Contains(raw, "s3cret") {
		t.Fatalf("session_state leaked env: %s", raw)
	}

	f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionEnv, Env: map[string]string{}}, nil, nil).
		decode(t, &sandboxproto.SessionEnvResult{})
	f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionState}, nil, nil).decode(t, &st)
	if st.EnvCount != 0 {
		t.Fatalf("cleared env_count = %d, want 0", st.EnvCount)
	}
	if !sandboxproto.IsHostOnly(sandboxproto.OpSessionState) {
		t.Fatal("callers may send session_state")
	}
}
