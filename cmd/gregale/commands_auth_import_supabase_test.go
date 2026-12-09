package main_test

import (
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// Supabase users keep their IDs (application rows store auth.uid()) and
// their bcrypt hashes; deleted, anonymous and banned users stay behind.
func TestAuthImportFromSupabaseKeepsIDsAndHashes(t *testing.T) {
	users := fakeAuthImport(t)
	id := "11111111-1111-4111-8111-111111111111"
	path := writeImportFile(t, "supabase.json", `[
  {"id": "`+id+`", "email": "ann@example.test", "encrypted_password": "`+testBcrypt+`", "email_confirmed_at": "2026-01-02T03:04:05.123+00:00",
   "phone": "12025550123", "phone_confirmed_at": null, "raw_user_meta_data": {"name": "Ann"}, "raw_app_meta_data": {"provider": "email", "providers": ["email", "github"], "plan": "pro"},
   "is_anonymous": false, "deleted_at": null, "banned_until": null,
   "identities": [{"provider": "email", "provider_id": "`+id+`", "email": "ann@example.test"}, {"provider": "github", "provider_id": "4242", "email": "ann@example.test"}]},
  {"id": "22222222-2222-4222-8222-222222222222", "email": "gone@example.test", "deleted_at": "2026-02-01T00:00:00+00:00"},
  {"id": "33333333-3333-4333-8333-333333333333", "is_anonymous": true},
  {"id": "44444444-4444-4444-8444-444444444444", "email": "banned@example.test", "banned_until": "2999-01-01T00:00:00+00:00"},
  {"id": "55555555-5555-4555-8555-555555555555", "email": "oldban@example.test", "banned_until": "2020-01-01T00:00:00+00:00", "raw_user_meta_data": null}
]`)
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "supabase", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	if len(*users) != 2 {
		t.Fatalf("sent %d users, want ann and the expired ban", len(*users))
	}
	ann := (*users)[0]
	if ann["id"] != id || ann["password_hash"] != testBcrypt || ann["email_confirmed"] != true || ann["phone"] != "+12025550123" || ann["phone_confirmed"] != false {
		t.Fatalf("ann = %v", ann)
	}
	if meta := ann["app_metadata"].(map[string]any); meta["plan"] != "pro" || meta["provider"] != nil || meta["providers"] != nil || meta["legacy_provider"] != "supabase" {
		t.Fatalf("app_metadata = %v", meta)
	}
	if identities, _ := ann["identities"].([]any); len(identities) != 1 || identities[0].(map[string]any)["provider"] != "github" {
		t.Fatalf("identities = %v", ann["identities"])
	}
	if (*users)[1]["id"] != "55555555-5555-4555-8555-555555555555" {
		t.Fatalf("second user = %v", (*users)[1])
	}
	if !strings.Contains(out.String(), "banned_user") || !strings.Contains(out.String(), "Imported 2 of 5") {
		t.Errorf("output does not report the skipped users:\n%s", out.String())
	}
}
