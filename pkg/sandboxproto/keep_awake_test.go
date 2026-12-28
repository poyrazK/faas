package sandboxproto

import "testing"

func TestKeepAwakeValidate(t *testing.T) {
	exec := func(change func(*Request)) Request {
		r := Request{Op: OpExec, Argv: []string{"true"}, Background: true, TimeoutMillis: 1000, MaxOutputBytes: 1024}
		change(&r)
		return r
	}
	for name, tc := range map[string]struct {
		req Request
		ok  bool
	}{
		"long":              {exec(func(r *Request) { r.KeepAwake, r.TimeoutMillis = true, MaxKeepAwakeMillis }), true},
		"quiet":             {exec(func(r *Request) { r.KeepAwake, r.KeepAwakeQuietMillis = true, 1000 }), true},
		"too long":          {exec(func(r *Request) { r.KeepAwake, r.TimeoutMillis = true, MaxKeepAwakeMillis+1 }), false},
		"ordinary too long": {exec(func(r *Request) { r.TimeoutMillis = MaxTimeoutMillis + 1 }), false},
		"foreground":        {exec(func(r *Request) { r.KeepAwake, r.Background = true, false }), false},
		"quiet alone":       {exec(func(r *Request) { r.KeepAwakeQuietMillis = 1000 }), false},
		"another op":        {Request{Op: OpExecList, KeepAwake: true}, false},
		"wait":              {Request{Op: OpAwakeWait, WaitMillis: MaxAwakeWaitMillis}, true},
		"no wait":           {Request{Op: OpAwakeWait}, false},
	} {
		if err := tc.req.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !IsHostOnly(OpAwakeWait) {
		t.Error("callers may send awake_wait")
	}
}
