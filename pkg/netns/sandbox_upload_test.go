package netns

import (
	"net/netip"
	"strings"
	"testing"
)

// adr: 20270101090000 §2
func TestParseSandboxUpload(t *testing.T) {
	const counter = `{"counter": {"family": "inet", "name": "upload_sent", "table": "faas_upload", "packets": 3, "bytes": 900}}`
	for _, tc := range []struct {
		name, body string
		want       SandboxUpload
		bad        bool
	}{
		{"no limit", `{"nftables": [` + counter + `]}`, SandboxUpload{SentBytes: 900}, false},
		{"under", `{"nftables": [` + counter + `, {"quota": {"name": "upload_limit", "bytes": 1000, "used": 900, "inv": true}}]}`, SandboxUpload{SentBytes: 900, LimitBytes: 1000}, false},
		{"reached by a refused packet", `{"nftables": [` + counter + `, {"quota": {"name": "upload_limit", "bytes": 1000, "used": 2400, "inv": true}}]}`, SandboxUpload{SentBytes: 900, LimitBytes: 1000, Reached: true}, false},
		{"no counter", `{"nftables": []}`, SandboxUpload{}, true},
		{"not JSON", `x`, SandboxUpload{}, true},
	} {
		got, err := parseSandboxUpload([]byte(tc.body))
		if got != tc.want || (err != nil) != tc.bad {
			t.Errorf("%s: %+v, %v; want %+v, error %v", tc.name, got, err, tc.want, tc.bad)
		}
	}
}

// Only a web-mode VM whose upload is counted gets the table, and a session
// without a limit gets no quota.
func TestSandboxUploadCommands(t *testing.T) {
	render := func(c Config) string {
		var b strings.Builder
		for _, argv := range c.NftCommands() {
			b.WriteString(strings.Join(argv, " ") + "\n")
		}
		return b.String()
	}
	c := NewConfig("i", "ns", "vh", "vp", netip.MustParseAddr("10.100.0.250"))
	c.SandboxUpload = &SandboxUpload{SentBytes: 7, LimitBytes: 1000}
	if strings.Contains(render(c), SandboxUploadTable) {
		t.Error("an app VM must not count uploads")
	}
	c.SandboxWeb = true
	if got := render(c); !strings.Contains(got, "upload_limit { over 1000 bytes used 7 bytes ; }") || !strings.Contains(got, "packets 0 bytes 7 ;") {
		t.Errorf("limited session:\n%s", got)
	}
	// The kernel refuses a quota used past its limit.
	c.SandboxUpload.SentBytes = 1500
	if got := render(c); !strings.Contains(got, "over 1000 bytes used 1000 bytes ; }") || !strings.Contains(got, "packets 0 bytes 1500 ;") {
		t.Errorf("session past its limit:\n%s", got)
	}
	c.SandboxUpload.LimitBytes = 0
	if got := render(c); strings.Contains(got, "quota") || !strings.Contains(got, "counter name upload_sent") {
		t.Errorf("unlimited session:\n%s", got)
	}
}
