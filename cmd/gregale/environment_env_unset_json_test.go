package main_test

import (
	"encoding/json"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// `environment env unset --json` prints the removed keys for both kinds, as
// set and push print the stored ones.
func TestEnvironmentEnvUnsetJSON(t *testing.T) {
	main.ResetJSONOut(t)
	f := &fakeEnvironmentEnv{sealed: map[string]bool{"API_TOKEN": true}, doc: map[string]json.RawMessage{"LOG_LEVEL": json.RawMessage(`"info"`)}, version: 2}
	f.serve(t)
	for _, tc := range []struct {
		args      []string
		key, kind string
	}{
		{[]string{"API_TOKEN"}, "API_TOKEN", "sealed"},
		{[]string{"LOG_LEVEL", "--plain"}, "LOG_LEVEL", "plain"},
	} {
		stdout, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"--json", "environment", "env", "unset", "shop", "staging"}, tc.args...))
		restore()
		var keys []struct {
			Key  string `json:"key"`
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &keys); code != 0 || err != nil || len(keys) != 1 || keys[0].Key != tc.key || keys[0].Kind != tc.kind {
			t.Fatalf("unset %v: exit=%d out=%q err=%v", tc.args, code, stdout.String(), err)
		}
	}
}
