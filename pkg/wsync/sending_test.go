package wsync

import (
	"strings"
	"testing"
)

// TestSendingLanded: only what the other side holds as it was sent counts as
// agreed on. A path it holds otherwise may never have arrived, so it keeps
// its old base and stays a conflict.
func TestSendingLanded(t *testing.T) {
	e := func(p, c string) Entry { return Entry{Path: p, Type: TypeFile, Hash: strings.Repeat(c, 64)} }
	plan := SyncPlan{Push: []Op{
		{Kind: OpPut, Path: "arrived", Entry: e("arrived", "b")},
		{Kind: OpPut, Path: "missing", Entry: e("missing", "b")},
		{Kind: OpPut, Path: "edited", Entry: e("edited", "b")},
		{Kind: OpDelete, Path: "deleted"},
		{Kind: OpDelete, Path: "kept"},
	}}
	base := NewIndex([]Entry{e("arrived", "a"), e("missing", "a"), e("edited", "a"), e("deleted", "a"), e("kept", "a")})
	remote := NewIndex([]Entry{e("arrived", "b"), e("missing", "a"), e("edited", "c"), e("kept", "a")})
	plan.Sending().Landed(base, remote)
	want := map[string]string{"arrived": "b", "missing": "a", "edited": "a", "kept": "a"}
	if len(base) != len(want) {
		t.Errorf("base = %+v", base)
	}
	for p, c := range want {
		if base[p].Hash != strings.Repeat(c, 64) {
			t.Errorf("%s = %.1s, want %s", p, base[p].Hash, c)
		}
	}
	var none *Sending
	none.Landed(base, remote)
	if (SyncPlan{}).Sending() != nil {
		t.Error("an empty plan sends something")
	}
}
