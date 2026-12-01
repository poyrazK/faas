// adr: 20261128195037
package main_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// In a checkout linked to an app, `env unset <word> KEY` reads the leading
// word as the app only when it names the linked app; otherwise it is a
// lower-case key of the linked app.
func TestEnvUnsetLeadingWordInLinkedCheckout(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"other word is a key", []string{"debug", "LOG_LEVEL"}, []string{"DELETE /v1/apps/demo/env/debug", "DELETE /v1/apps/demo/env/LOG_LEVEL"}},
		{"linked app is the app", []string{"demo", "LOG_LEVEL"}, []string{"DELETE /v1/apps/demo/env/LOG_LEVEL"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			got := plainEnvServer(t)
			linkCheckout(t)
			args := append([]string{"env", "unset", "--scope", "default", "--plain"}, tt.args...)
			if code := main.Run(args); code != 0 {
				t.Fatalf("exit %d", code)
			}
			if !slices.Equal(*got, tt.want) {
				t.Fatalf("requests %v, want %v", *got, tt.want)
			}
		})
	}
}
