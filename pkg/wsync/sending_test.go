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
	var s *Sending
	sent := s.With(plan, DirPlan{PushMake: []string{"made", "not-made"}, PushRemove: []string{"removed"}})
	dirs := sent.Landed(base, []string{"both", "removed"}, remote, Dirs{"both": false, "made": false})
	if got := strings.Join(dirs, " "); got != "both made" {
		t.Errorf("dirs = %q", got)
	}
	want := map[string]string{"arrived": "b", "missing": "a", "edited": "a", "kept": "a"}
	if len(base) != len(want) {
		t.Errorf("base = %+v", base)
	}
	for p, c := range want {
		if base[p].Hash != strings.Repeat(c, 64) {
			t.Errorf("%s = %.1s, want %s", p, base[p].Hash, c)
		}
	}
	if got := s.Landed(base, []string{"both"}, remote, nil); len(got) != 1 {
		t.Errorf("nothing sent: dirs = %q", got)
	}
}

// TestSendingRemembersEachVersion: a push that timed out may be applied after
// the next one was planned, so every version sent counts, each kept once.
func TestSendingRemembersEachVersion(t *testing.T) {
	e := func(c string) Entry { return Entry{Path: "a", Type: TypeFile, Hash: strings.Repeat(c, 64)} }
	put := func(c string) SyncPlan { return SyncPlan{Push: []Op{{Kind: OpPut, Path: "a", Entry: e(c)}}} }
	var s *Sending
	for _, c := range []string{"b", "c", "c"} {
		s = s.With(put(c), DirPlan{})
	}
	if len(s.Puts) != 2 {
		t.Errorf("puts = %+v", s.Puts)
	}
	for _, c := range []string{"b", "c"} {
		base := NewIndex([]Entry{e("a")})
		s.Landed(base, nil, NewIndex([]Entry{e(c)}), nil)
		if base["a"].Hash != e(c).Hash {
			t.Errorf("the sandbox holds %s, base = %+v", c, base)
		}
	}
}
