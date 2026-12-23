// adr: 20261222121500 amendment 1
package agentd

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type noteStore struct {
	Store
	bytes int64
	text  []string
}

func (s *noteStore) RecordOutput(_ context.Context, _, _, _ string, n int64, part agentcontent.Part) error {
	s.bytes += n
	s.text = append(s.text, part.Text)
	return nil
}

// However output is split over notes, a secret in it is recorded whole, and
// so redacted, or not at all.
func TestOutputNotesNeverHoldHalfASecret(t *testing.T) {
	secret := "ghp_" + strings.Repeat("Zq7", 12)
	for name, chunks := range map[string][]string{
		"word split over notes":   {strings.Repeat("word ", 5000) + secret[:20], secret[20:] + " end"},
		"no word ends":            {strings.Repeat("x", 25_000) + "_" + secret[:20], secret[20:] + "\nend"},
		"cut at the front":        {"\n" + secret + "\n" + strings.Repeat("y", outputTextMax-len(secret)/2-9001) + "\n" + strings.Repeat("z", 9000), " end"},
		"line split over notes":   {"done\nkey " + secret[:20], secret[20:] + " end\n"},
		"nothing to hold it back": {secret, " end"},
	} {
		store := &noteStore{}
		r := &run{a: &Agentd{store: store}, claim: agentstore.Claim{RecordContent: true}}
		total := 0
		for _, chunk := range chunks {
			total += len(chunk)
			r.output.notedAt = time.Time{} // a note is due
			r.noteOutput(context.Background(), []byte(chunk))
		}
		r.flushOutput(context.Background(), true)
		all := strings.Join(store.text, "|")
		if strings.Contains(all, "Zq7Zq7") || !strings.Contains(all, "end") || store.bytes != int64(total) {
			t.Errorf("%s: %d of %d bytes, secret at %d, ends %q", name, store.bytes, total, strings.Index(all, "Zq7Zq7"), all[max(0, len(all)-60):])
		}
	}
}
