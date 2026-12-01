// adr: 20261107122928 — amendment 9: apid keeps a resource minute's awake
// reason only when it knows it, so a newer vmmd's reason cannot break the
// row's CHECK.
package receivers

import "testing"

func TestAwakeReasonFromProto(t *testing.T) {
	for in, want := range map[string]string{
		"":           "",
		"requests":   "requests",
		"cpu":        "cpu",
		"net":        "net",
		"pausable":   "pausable",
		"not_paused": "not_paused",
		"disk":       "",
		"CPU":        "",
	} {
		if got := awakeReasonFromProto(in); got != want {
			t.Errorf("awakeReasonFromProto(%q) = %q, want %q", in, got, want)
		}
	}
}
