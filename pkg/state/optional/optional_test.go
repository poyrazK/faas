package optional

import "testing"

type reader interface{ Read() string }

type plainStore struct{}

type readingStore struct{ from string }

func (s readingStore) Read() string { return s.from }

type wrapper struct{ behind any }

func (w wrapper) OptionalStore() any { return w.behind }

type readingWrapper struct {
	wrapper
	readingStore
}

func TestAs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store any
		want  string
		ok    bool
	}{
		{name: "no store"},
		{name: "store without the capability", store: plainStore{}},
		{name: "store with the capability", store: readingStore{"store"}, want: "store", ok: true},
		{name: "wrapped capability", store: wrapper{readingStore{"behind"}}, want: "behind", ok: true},
		{name: "wrapper without it", store: wrapper{plainStore{}}},
		{name: "wrapper around nothing", store: wrapper{}},
		{name: "the store wins over the value behind it", store: readingWrapper{wrapper{readingStore{"behind"}}, readingStore{"store"}}, want: "store", ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := As[reader](tc.store)
			if ok != tc.ok || ok != (got != nil) {
				t.Fatalf("As = %v, %v; want ok %v", got, ok, tc.ok)
			}
			if ok && got.Read() != tc.want {
				t.Fatalf("As found %q, want %q", got.Read(), tc.want)
			}
		})
	}
}
