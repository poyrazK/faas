package wsync

import (
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestInheritedFrom(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	sources := map[string]Source{
		"fork":  {ID: "main", At: t0},
		"child": {ID: "fork", At: t0.Add(time.Hour)},
		"loop":  {ID: "loop", At: t0},
	}
	up := func(id string) (Source, bool) { s, ok := sources[id]; return s, ok }
	for _, tc := range []struct {
		name, id  string
		saved     map[string]time.Time
		from      string
		exact, ok bool
	}{
		{name: "synced before the fork", id: "fork", saved: map[string]time.Time{"main": t0.Add(-time.Second)}, from: "main", exact: true, ok: true},
		{name: "synced after the fork", id: "fork", saved: map[string]time.Time{"main": t0.Add(time.Second)}, from: "main", ok: true},
		{name: "a record without a time", id: "fork", saved: map[string]time.Time{"main": {}}, from: "main", ok: true},
		{name: "a fork of a fork never synced", id: "child", saved: map[string]time.Time{"main": t0.Add(-time.Second)}, from: "main", exact: true, ok: true},
		// Synced after "fork" was taken, though before "child" was.
		{name: "between the two forks", id: "child", saved: map[string]time.Time{"main": t0.Add(time.Minute)}, from: "main", ok: true},
		{name: "the nearest wins", id: "child", saved: map[string]time.Time{"main": t0.Add(-time.Second), "fork": t0.Add(time.Minute)}, from: "fork", exact: true, ok: true},
		{name: "never synced", id: "child"},
		{name: "not a fork", id: "main"},
		{name: "a loop ends", id: "loop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, exact, ok := InheritedFrom(tc.id, up, func(id string) (time.Time, bool) { at, ok := tc.saved[id]; return at, ok })
			if from != tc.from || exact != tc.exact || ok != tc.ok {
				t.Fatalf("got %q exact=%v ok=%v", from, exact, ok)
			}
		})
	}
}

func TestInheritIndex(t *testing.T) {
	file := func(p, hash string) Entry { return Entry{Path: p, Type: TypeFile, Mode: 0o644, Size: 1, Hash: hash} }
	base := NewIndex([]Entry{file("same", "1"), file("differs", "2"), file("gone", "3")})
	remote := NewIndex([]Entry{file("same", "1"), file("differs", "old"), file("new", "4")})
	if got, want := InheritIndex(base, remote), NewIndex([]Entry{file("same", "1")}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := InheritDirs([]string{"a", "b"}, Dirs{"b": false, "c": true}); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("dirs %v", got)
	}
}

func TestClockOffset(t *testing.T) {
	sent := time.Date(2026, 12, 25, 10, 0, 0, 500e6, time.UTC)
	received := sent.Add(200 * time.Millisecond)
	for name, tc := range map[string]struct {
		date string
		want time.Duration
	}{
		"same second":  {date: sent.Format(http.TimeFormat)},
		"server ahead": {date: sent.Add(time.Minute).Format(http.TimeFormat), want: time.Minute - 700*time.Millisecond},
		"server behind": {date: sent.Add(-time.Minute).Format(http.TimeFormat),
			want: -time.Minute + 500*time.Millisecond},
		"no header": {},
	} {
		if got := ClockOffset(sent, received, tc.date); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
