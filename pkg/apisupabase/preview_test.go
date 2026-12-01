package apisupabase

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCloudProjectRef(t *testing.T) {
	ref := strings.Repeat("a", 20)
	for _, raw := range []string{"https://" + ref + ".supabase.co", "https://" + ref + ".supabase.co/"} {
		if got := CloudProjectRef(raw); got != ref {
			t.Fatalf("parsed %q; want %q", got, ref)
		}
	}
	for _, raw := range []string{
		"http://" + ref + ".supabase.co", "https://" + ref + ".supabase.co:443",
		"https://" + ref + ".supabase.co/other", "https://" + ref + ".supabase.co.evil.org",
		"https://u@" + ref + ".supabase.co", "https://" + ref + ".supabase.co?x=y",
		"https://custom.example", "https://" + ref + ".supabase.co#fragment",
	} {
		if got := CloudProjectRef(raw); got != "" {
			t.Fatalf("accepted %q", raw)
		}
	}
}

func TestBindingTargetOnlyPublishable(t *testing.T) {
	ref := strings.Repeat("a", 20)
	target := Target{ProjectRef: ref, ProductionRef: strings.Repeat("b", 20), PRNumber: 9}
	for _, key := range []string{"not-real", "sb_secret_" + strings.Repeat("b", 22), "https://user:pass@sample.dev"} {
		target.PublishableKey = key
		if target.Valid() {
			t.Fatalf("unexpected accepted credential type")
		}
	}
	target.PublishableKey = "sb_publishable_" + strings.Repeat("a", 22)
	if !target.Valid() {
		t.Fatal("synthetic publishable key was rejected")
	}
}

func TestReadTargetDoesNotPersistUnreviewedFields(t *testing.T) {
	wire, err := json.Marshal(Target{
		ProjectRef: strings.Repeat("a", 20), ProductionRef: strings.Repeat("b", 20),
		PublishableKey: "sb_publishable_" + strings.Repeat("k", 30), PRNumber: 42,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadTarget(string(wire)); !ok {
		t.Fatal("canonical payload was rejected")
	}
	for _, payload := range []string{
		strings.TrimSuffix(string(wire), "}") + `,"extra":"unreviewed"}`,
		`{"publishable_key":"unreviewed",` + strings.TrimPrefix(string(wire), "{"),
	} {
		if _, ok := ReadTarget(payload); ok {
			t.Fatal("unreviewed value could be persisted")
		}
	}
}
