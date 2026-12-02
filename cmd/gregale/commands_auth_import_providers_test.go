package main_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const testBcrypt = "$2b$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// fakeAuthImport serves /admin/v1/users/import and records every user sent.
func fakeAuthImport(t *testing.T) *[]map[string]any {
	t.Helper()
	resetJSONEnv(t)
	authIssuerServer(t, func(http.ResponseWriter, *http.Request) bool { return false })
	var users []map[string]any
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Users []map[string]any `json:"users"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		users = append(users, body.Users...)
		recorder := httptest.NewRecorder()
		main.WriteJSONTest(recorder, map[string]any{"created": len(body.Users), "skipped": []any{}})
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	oldStdin := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	t.Cleanup(func() { (*main.OsStdin) = oldStdin })
	return &users
}

func writeImportFile(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func importID(provider, legacyID string) string {
	ns := uuid.NewSHA1(uuid.NameSpaceURL, []byte("https://gregale.dev/auth/import"))
	return uuid.NewSHA1(ns, []byte(provider+":"+legacyID)).String()
}

func TestAuthImportFromClerkMapsUsersAndWritesTheIDMapping(t *testing.T) {
	users := fakeAuthImport(t)
	path := writeImportFile(t, "clerk.csv", "\xef\xbb\xbfid,first_name,last_name,username,primary_email_address,verified_email_addresses,primary_phone_number,verified_phone_numbers,totp_secret,password_digest,password_hasher,public_metadata\n"+
		"user_a,Ann,Lee,ann,ann@example.test,ann@example.test,+1 202 555 0123,+12025550123,,"+testBcrypt+",bcrypt,\"{\"\"plan\"\":\"\"pro\"\"}\"\n"+
		"user_b,,,,bob@example.test,,,,JBSWY3DPEHPK3PXP,pbkdf2_sha256$720000$salt$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=,pbkdf2_sha256,\n"+
		"user_c,,,,,,+442071838750,+442071838750,,,,\n"+
		"user_d,,,,dee@example.test,dee@example.test,,,,aGFzaA==$c2FsdA==$c2lnbmVy$Bw==$8$14,scrypt_firebase,\n"+
		"user_e,,,,eve@example.test,,,,,deadbeef,sha1_custom,\n")
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "clerk", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	if len(*users) != 5 {
		t.Fatalf("sent %d users", len(*users))
	}
	ann, bob, phoneOnly := (*users)[0], (*users)[1], (*users)[2]
	if ann["id"] != importID("clerk", "user_a") || ann["email_confirmed"] != true || ann["phone"] != "+12025550123" || ann["phone_confirmed"] != true || ann["password_hash"] != testBcrypt {
		t.Fatalf("ann = %v", ann)
	}
	if meta := ann["app_metadata"].(map[string]any); meta["legacy_id"] != "user_a" || meta["legacy_provider"] != "clerk" || meta["plan"] != "pro" {
		t.Fatalf("ann app_metadata = %v", meta)
	}
	if meta := ann["user_metadata"].(map[string]any); meta["first_name"] != "Ann" || meta["username"] != "ann" {
		t.Fatalf("ann user_metadata = %v", meta)
	}
	if legacy, _ := bob["legacy_password"].(map[string]any); legacy["hasher"] != "pbkdf2_sha256" || legacy["digest"] != "pbkdf2_sha256$720000$salt$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" || bob["email_confirmed"] != false {
		t.Fatalf("bob = %v", bob)
	}
	if bob["totp_secret"] != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("bob's authenticator secret = %v", bob["totp_secret"])
	}
	if dee := (*users)[3]; dee["password_hash"] != "$fbscrypt$v=1,n=14,r=8,p=1,ss=Bw==,sk=c2lnbmVy$c2FsdA==$aGFzaA==" {
		t.Fatalf("dee = %v", dee)
	}
	if _, ok := phoneOnly["email"]; ok || phoneOnly["phone"] != "+442071838750" {
		t.Fatalf("phone-only = %v", phoneOnly)
	}
	for _, want := range []string{"Imported 5 of 5 users", "3 users with a password from clerk", "left out password (password_hasher_unsupported:sha1_custom): 1 records, first 5", "ID mapping: " + path + ".gregale-ids.csv"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	// Eve's password could not be kept: she is marked for a reset link.
	if eve := (*users)[4]; eve["password_at_provider"] != true || eve["legacy_password"] != nil {
		t.Fatalf("eve = %v", eve)
	}
	mapping, err := os.ReadFile(path + ".gregale-ids.csv")
	if err != nil || !strings.Contains(string(mapping), "provider,legacy_id,id,email,phone\nclerk,user_a,"+importID("clerk", "user_a")+",ann@example.test,+12025550123\n") {
		t.Fatalf("mapping = %q, %v", mapping, err)
	}
}

func TestAuthImportFromAuth0MatchesHashesAndReportsSocialAndBlockedUsers(t *testing.T) {
	resetJSONEnv(t)
	path := writeImportFile(t, "auth0.ndjson", strings.Join([]string{
		`{"user_id":"auth0|65a1","email":"a@example.test","email_verified":true,"name":"Ann","user_metadata":{"theme":"dark"},"app_metadata":{"roles":["admin"]}}`,
		`{"user_id":"google-oauth2|1234","email":"g@example.test","email_verified":true,"identities":[{"provider":"google-oauth2"}]}`,
		`{"user_id":"auth0|65a3","email":"blocked@example.test","blocked":true}`,
		`{"user_id":"auth0|65a4","email":"byemail@example.test"}`,
	}, "\n"))
	hashes := writeImportFile(t, "hashes.ndjson", `{"_id":{"$oid":"65a1"},"email":"a@example.test","passwordHash":"`+testBcrypt+`"}`+"\n"+
		`{"_id":{"$oid":"ffff"},"email":"ByEmail@example.test","passwordHash":"`+testBcrypt+`"}`+"\n"+
		// Another Auth0 account's hash under the Google user's email.
		`{"_id":{"$oid":"eeee"},"email":"g@example.test","passwordHash":"`+testBcrypt+`"}`)
	mapOut := filepath.Join(t.TempDir(), "ids.csv")
	out := captureAuthStdout(t)
	(*main.JsonOutput) = true
	t.Cleanup(main.ResetJSONOutput)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "auth0", "--file", path, "--hashes", hashes, "--map-out", mapOut, "--dry-run"}); code != 0 {
		t.Fatalf("dry run = %d (a blocked user is skipped, not a failure)\n%s", code, out.String())
	}
	var result struct {
		Records      int `json:"records"`
		WithPassword int `json:"with_password"`
		Skipped      []struct {
			Record int    `json:"record"`
			Code   string `json:"code"`
		} `json:"skipped"`
		Dropped []struct {
			Record int    `json:"record"`
			Field  string `json:"field"`
			Code   string `json:"code"`
		} `json:"dropped"`
		MapFile string `json:"map_file"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if result.Records != 4 || result.WithPassword != 2 || len(result.Skipped) != 1 || result.Skipped[0].Code != "blocked_user" || result.Skipped[0].Record != 3 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Dropped) != 0 || result.MapFile != mapOut {
		t.Fatalf("dropped = %+v map=%q", result.Dropped, result.MapFile)
	}
	mapping, err := os.ReadFile(mapOut)
	if err != nil || strings.Count(string(mapping), "\n") != 4 || strings.Contains(string(mapping), "blocked@") {
		t.Fatalf("mapping = %q, %v", mapping, err)
	}
}

func TestAuthImportFromCognitoKeepsTheSubAsTheID(t *testing.T) {
	users := fakeAuthImport(t)
	sub := "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	path := writeImportFile(t, "cognito.json", `{
    "Users": [
        {
            "Username": "ann",
            "Attributes": [
                {"Name": "sub", "Value": "`+sub+`"},
                {"Name": "email", "Value": "ann@example.test"},
                {"Name": "email_verified", "Value": "true"},
                {"Name": "given_name", "Value": "Ann"},
                {"Name": "custom:tenant", "Value": "acme"},
                {"Name": "identities", "Value": "[{\"userId\":\"10987\",\"providerName\":\"Google\",\"providerType\":\"Google\"},{\"userId\":\"x\",\"providerName\":\"Corp\",\"providerType\":\"SAML\"}]"}
            ],
            "Enabled": true,
            "UserStatus": "CONFIRMED"
        }
    ]
}`)
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "cognito", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	if len(*users) != 1 {
		t.Fatalf("sent %d users", len(*users))
	}
	ann := (*users)[0]
	// A confirmed (not EXTERNAL_PROVIDER) user had a password at Cognito.
	if ann["id"] != sub || ann["email_confirmed"] != true || ann["user_metadata"].(map[string]any)["given_name"] != "Ann" || ann["password_at_provider"] != true {
		t.Fatalf("ann = %v", ann)
	}
	// Custom attributes are user-writable at Cognito: user_metadata, not app_metadata.
	if ann["user_metadata"].(map[string]any)["tenant"] != "acme" {
		t.Fatalf("user_metadata = %v", ann["user_metadata"])
	}
	if meta := ann["app_metadata"].(map[string]any); meta["tenant"] != nil || meta["legacy_id"] != "ann" || meta["legacy_provider"] != "cognito" {
		t.Fatalf("app_metadata = %v", meta)
	}
	if identities, _ := ann["identities"].([]any); len(identities) != 1 || identities[0].(map[string]any)["provider_id"] != "10987" || identities[0].(map[string]any)["provider"] != "google" {
		t.Fatalf("identities = %v", ann["identities"])
	}
	if !strings.Contains(out.String(), "0 users with a password from cognito") || !strings.Contains(out.String(), "left out identities (identity_not_imported:Corp)") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestAuthImportRefusesHashesWithoutAuth0(t *testing.T) {
	resetJSONEnv(t)
	path := writeImportFile(t, "users.jsonl", `{"email":"a@example.test"}`)
	for _, args := range [][]string{
		{"import", "shop-auth", "--file", path, "--hashes", path, "--dry-run"},
		{"import", "shop-auth", "--from", "clerk", "--file", path, "--hashes", path, "--dry-run"},
		{"import", "shop-auth", "--from", "okta", "--file", path, "--dry-run"},
	} {
		if code := main.CmdAuth(args); code != 1 {
			t.Fatalf("%v = %d", args, code)
		}
	}
}

func TestAuthImportValidatesLegacyPasswords(t *testing.T) {
	resetJSONEnv(t)
	path := writeImportFile(t, "users.jsonl", strings.Join([]string{
		`{"email":"a@example.test","legacy_password":{"hasher":"pbkdf2_sha256","digest":"pbkdf2_sha256$1000$s$aGFzaGhhc2hoYXNoaGFzaA=="}}`,
		`{"email":"b@example.test","legacy_password":{"hasher":"crc32","digest":"x"}}`,
		`{"email":"c@example.test","legacy_password":{"hasher":"md5"}}`,
		`{"email":"d@example.test","password_hash":"` + testBcrypt + `","legacy_password":{"hasher":"md5","digest":"5f4dcc3b5aa765d61d8327deb882cf99"}}`,
		`{"email":"e@example.test","password_at_provider":true}`,
		`{"email":"f@example.test","identities":[{"provider":"google","provider_id":"1","email":"bad"}]}`,
		`{"email":"g@example.test","identities":[{"provider":"google","provider_id":"7"}]}`,
		`{"email":"h@example.test","identities":[{"provider":"google","provider_id":"7"}]}`,
	}, "\n"))
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--file", path, "--dry-run"}); code != 1 {
		t.Fatalf("dry run = %d", code)
	}
	for _, want := range []string{"would be imported", "record 2: unsupported_legacy_hasher", "record 3: invalid_legacy_password", "record 4: conflicting_password", "record 5: missing_legacy_provider", "record 6: invalid_identities", "record 8: duplicate_in_file"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "record 1:") {
		t.Fatalf("a valid legacy password was refused:\n%s", out.String())
	}
}

func TestAuthImportFromAuth0LinksSocialIdentities(t *testing.T) {
	users := fakeAuthImport(t)
	path := writeImportFile(t, "auth0.ndjson", strings.Join([]string{
		`{"user_id":"google-oauth2|1093","email":"g@example.test","email_verified":true,"identities":[{"provider":"google-oauth2","user_id":"1093"},{"provider":"github","user_id":583231}]}`,
		`{"user_id":"windowslive|abc","email":"w@example.test"}`,
	}, "\n"))
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "auth0", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	identities, _ := (*users)[0]["identities"].([]any)
	// Social-only users had no password at Auth0: no reset, no remote check.
	if _, ok := (*users)[0]["password_at_provider"]; ok {
		t.Fatalf("social user = %v", (*users)[0])
	}
	if len(identities) != 2 || identities[1].(map[string]any)["provider_id"] != "583231" || identities[0].(map[string]any)["email"] != "g@example.test" {
		t.Fatalf("identities = %v", (*users)[0]["identities"])
	}
	if _, ok := (*users)[1]["identities"]; ok || !strings.Contains(out.String(), "left out identities (identity_not_imported:windowslive): 1 records, first 2") {
		t.Fatalf("windowslive user = %v\n%s", (*users)[1], out.String())
	}
}

func TestAuthImportOrgsFromClerkMapsMembersRolesAndIDs(t *testing.T) {
	resetJSONEnv(t)
	authIssuerServer(t, func(http.ResponseWriter, *http.Request) bool { return false })
	var sent []map[string]any
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Organizations []map[string]any `json:"organizations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body.Organizations...)
		recorder := httptest.NewRecorder()
		if r.URL.Path != "/admin/v1/orgs/import" {
			recorder.WriteHeader(http.StatusNotFound)
			return recorder.Result(), nil
		}
		main.WriteJSONTest(recorder, map[string]any{"created": 1, "existing": 0, "skipped": []any{map[string]any{"index": 1, "code": "slug_taken"}}, "members": map[string]any{"added": 2, "missing": 1, "defaulted_role": 1}})
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	oldStdin := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	t.Cleanup(func() { (*main.OsStdin) = oldStdin })
	path := writeImportFile(t, "orgs.json", `{"data":[
		{"id":"org_1","name":"Acme Inc","slug":"acme","memberships":[{"role":"org:admin","public_user_data":{"user_id":"user_a"}},{"role":"org:Billing Lead","public_user_data":{"user_id":"user_b"}},{"role":"org:member","public_user_data":{"user_id":"user_c"}}]},
		{"id":"org_2","name":"Globex","slug":"","memberships":[]},
		{"name":"no id"}
	]}`)
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import-orgs", "shop-auth", "--from", "clerk", "--file", path, "--admin-key-stdin"}); code != 1 {
		t.Fatalf("import-orgs = %d (one record is invalid)\n%s", code, out.String())
	}
	if len(sent) != 2 {
		t.Fatalf("sent %d organizations", len(sent))
	}
	acme := sent[0]
	members := acme["members"].([]any)
	if acme["id"] != importID("clerk", "org:org_1") || acme["slug"] != "acme" || acme["name"] != "Acme Inc" || len(members) != 3 {
		t.Fatalf("acme = %v", acme)
	}
	if first := members[0].(map[string]any); first["user_id"] != importID("clerk", "user_a") || first["role"] != "owner" || members[1].(map[string]any)["role"] != "billing_lead" {
		t.Fatalf("members = %v", members)
	}
	if sent[1]["slug"] != "globex" {
		t.Fatalf("globex slug = %v", sent[1]["slug"])
	}
	for _, want := range []string{"Imported 1 organizations (0 already here) with 2 members", "1 members were not found", "1 members got the member role", "record 2: slug_taken", "record 3: invalid_record", "ID mapping: " + path + ".gregale-ids.csv"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	// The organization skipped as slug_taken names no one: not mapped.
	mapping, err := os.ReadFile(path + ".gregale-ids.csv")
	if err != nil || !strings.Contains(string(mapping), importID("clerk", "org:org_1")) || strings.Contains(string(mapping), importID("clerk", "org:org_2")) {
		t.Fatalf("mapping = %q, %v", mapping, err)
	}
}

func TestAuthImportOrgsRefusesAnOwnerRoleThatIsNotOne(t *testing.T) {
	resetJSONEnv(t)
	path := writeImportFile(t, "orgs.json", `[{"id":"org_1","name":"Acme","members":[]}]`)
	for _, role := range []string{" ", "1admin", "org:", "member"} {
		errOut := captureAuthStderr(t)
		if code := main.CmdAuth([]string{"import-orgs", "shop-auth", "--from", "auth0", "--file", path, "--owner-role", role, "--dry-run"}); code != 1 || !strings.Contains(errOut.String(), "--owner-role") {
			t.Fatalf("--owner-role %q = %d\n%s", role, code, errOut.String())
		}
	}
}

func TestAuthImportSplitsUserBatchesUnderTheBodyLimit(t *testing.T) {
	resetJSONEnv(t)
	authIssuerServer(t, func(http.ResponseWriter, *http.Request) bool { return false })
	var sizes []int
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > api.AuthAdminBodyBytes {
			t.Errorf("a request of %d bytes", len(raw))
		}
		var body struct {
			Users []json.RawMessage `json:"users"`
		}
		_ = json.Unmarshal(raw, &body)
		sizes = append(sizes, len(body.Users))
		recorder := httptest.NewRecorder()
		main.WriteJSONTest(recorder, map[string]any{"created": len(body.Users), "skipped": []any{}})
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	oldStdin := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	t.Cleanup(func() { (*main.OsStdin) = oldStdin })
	// 100 users of ~12 KB metadata each: one count-sized batch is ~1.2 MB.
	var lines []string
	for i := range api.AuthImportBatch {
		// & < > would grow sixfold if escaped on the way out.
		lines = append(lines, fmt.Sprintf(`{"user_id":"auth0|%d","email":"u%d@example.test","user_metadata":{"notes":%q}}`, i, i, strings.Repeat("&<>", 4000)))
	}
	path := writeImportFile(t, "auth0.ndjson", strings.Join(lines, "\n"))
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "auth0", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	total := 0
	for _, size := range sizes {
		total += size
	}
	if len(sizes) < 2 || total != api.AuthImportBatch {
		t.Fatalf("batches = %v", sizes)
	}
}

func TestAuthImportOrgsFromAuth0DryRunListsRoles(t *testing.T) {
	resetJSONEnv(t)
	path := writeImportFile(t, "orgs.ndjson", `{"id":"org_x1","name":"acme","display_name":"Acme","members":[{"user_id":"auth0|1","roles":[{"id":"rol_1","name":"Admin"}]},{"user_id":"auth0|2","roles":[]}]}`)
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import-orgs", "shop-auth", "--from", "auth0", "--file", path, "--dry-run"}); code != 0 {
		t.Fatalf("dry run = %d\n%s", code, out.String())
	}
	// Auth0 has no owner role of its own: the organization is reported.
	if !strings.Contains(out.String(), "Checked 1 organizations: 1 would be imported with 2 members") || !strings.Contains(out.String(), "roles used: admin, member") || !strings.Contains(out.String(), "1 organizations have no owner (records 1)") {
		t.Fatalf("output:\n%s", out.String())
	}
	out.Reset()
	if code := main.CmdAuth([]string{"import-orgs", "shop-auth", "--from", "auth0", "--file", path, "--owner-role", "Admin", "--dry-run"}); code != 0 || !strings.Contains(out.String(), "roles used: owner, member") || strings.Contains(out.String(), "no owner") {
		t.Fatalf("with --owner-role = %d:\n%s", code, out.String())
	}
	if _, err := os.Stat(path + ".gregale-ids.csv"); err == nil {
		t.Fatal("a dry run wrote the mapping without --map-out")
	}
}

func TestAuthLegacyDigestErrorMirrorsTheAuthApp(t *testing.T) {
	for _, tc := range []struct{ hasher, digest, want string }{
		{"pbkdf2_sha256", "pbkdf2_sha256$720000$salt$" + strings.Repeat("A", 43) + "=", ""},
		{"pbkdf2_sha256", "pbkdf2_sha256$3000000$s$" + strings.Repeat("A", 44), "invalid_legacy_digest"},
		// abcd1234 reads as hex and base64 as well: three salts at 1M each.
		{"pbkdf2_sha256", "pbkdf2_sha256$1000000$abcd1234$" + strings.Repeat("A", 43) + "=", "invalid_legacy_digest"},
		{"pbkdf2_sha256_django", "pbkdf2_sha256$1000000$abcd1234$" + strings.Repeat("A", 43) + "=", ""},
		{"pbkdf2_sha256", "pbkdf2_sha256$1000$s$" + strings.Repeat("A", 88), "invalid_legacy_digest"},
		{"md5", "5f4dcc3b5aa765d61d8327deb882cf99", ""},
		{"md5", strings.Repeat("ab", 32), "invalid_legacy_digest"},
		{"sha256_salted", "salt$" + strings.Repeat("a", 64), ""},
		{"sha512_salted", "salt$" + strings.Repeat("a", 64), "invalid_legacy_digest"},
		{"scrypt", "$scrypt$n=16384,r=8,p=1$c2FsdA==$" + strings.Repeat("A", 44), ""},
		{"scrypt", "$scrypt$n=1000,r=8,p=1$c2FsdA==$" + strings.Repeat("A", 44), "invalid_legacy_digest"},
		// A hash that decodes to nothing (or under 16 bytes) would match
		// any password.
		{"scrypt", "$scrypt$n=16384,r=8,p=1$c2FsdA==$================", "invalid_legacy_digest"},
		{"scrypt", "$scrypt$n=16384,r=8,p=1$c2FsdA==$" + strings.Repeat("A", 20), "invalid_legacy_digest"},
		{"scrypt", "$scrypt$n=16384,r=8,p=1$==$" + strings.Repeat("A", 44), "invalid_legacy_digest"},
		{"crc32", "x", "unsupported_legacy_hasher"},
	} {
		if got := main.AuthLegacyDigestError(tc.hasher, tc.digest); got != tc.want {
			t.Errorf("%s %q = %q, want %q", tc.hasher, tc.digest, got, tc.want)
		}
	}
}

func TestAuthImportFromAuth0UsesALinkedDatabaseAccount(t *testing.T) {
	users := fakeAuthImport(t)
	// A Google primary with a linked database account: the password, and
	// the remote check, belong to auth0|abc.
	path := writeImportFile(t, "auth0.ndjson", strings.Join([]string{
		`{"user_id":"google-oauth2|123","email":"g@example.test","email_verified":true,"identities":[{"provider":"google-oauth2","user_id":"123"},{"provider":"auth0","user_id":"abc"}]}`,
		// A stale legacy_password_id in the export's app_metadata loses.
		`{"user_id":"google-oauth2|456","email":"h@example.test","app_metadata":{"legacy_password_id":"auth0|stale"},"identities":[{"provider":"google-oauth2","user_id":"456"},{"provider":"auth0","connection":"LegacyDB","user_id":"def"}]}`,
	}, "\n"))
	hashes := writeImportFile(t, "hashes.ndjson", `{"_id":{"$oid":"abc"},"email":"other@example.test","passwordHash":"`+testBcrypt+`"}`)
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "auth0", "--file", path, "--hashes", hashes, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	first, second := (*users)[0], (*users)[1]
	if first["password_hash"] != testBcrypt || first["app_metadata"].(map[string]any)["legacy_password_id"] != "auth0|abc" || first["id"] != importID("auth0", "google-oauth2|123") {
		t.Fatalf("first = %v", first)
	}
	if second["password_at_provider"] != true || second["app_metadata"].(map[string]any)["legacy_password_id"] != "auth0|def" || second["app_metadata"].(map[string]any)["legacy_connection"] != "LegacyDB" {
		t.Fatalf("second = %v", second)
	}
	if !strings.Contains(out.String(), "1 users whose password stays with auth0") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestAuthImportOrgsSplitsBatchesUnderTheBodyLimit(t *testing.T) {
	resetJSONEnv(t)
	authIssuerServer(t, func(http.ResponseWriter, *http.Request) bool { return false })
	var sizes []int
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Organizations []json.RawMessage `json:"organizations"`
		}
		_ = json.Unmarshal(raw, &body)
		if len(raw) > api.AuthAdminBodyBytes {
			t.Errorf("a request of %d bytes", len(raw))
		}
		sizes = append(sizes, len(body.Organizations))
		recorder := httptest.NewRecorder()
		main.WriteJSONTest(recorder, map[string]any{"created": len(body.Organizations), "existing": 0, "skipped": []any{}, "members": map[string]any{"added": 0, "missing": 0, "defaulted_role": 0}, "without_owner": []any{}})
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	oldStdin := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	t.Cleanup(func() { (*main.OsStdin) = oldStdin })
	var orgs []string
	for i := range 40 {
		var members []string
		for j := range api.AuthOrgImportMembersMax {
			members = append(members, fmt.Sprintf(`{"role":"org:admin","public_user_data":{"user_id":"user_%d_%d"}}`, i, j))
		}
		orgs = append(orgs, fmt.Sprintf(`{"id":"org_%d","name":"Org %d","slug":"org-%d","memberships":[%s]}`, i, i, i, strings.Join(members, ",")))
	}
	path := writeImportFile(t, "orgs.json", "["+strings.Join(orgs, ",")+"]")
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import-orgs", "shop-auth", "--from", "clerk", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import-orgs = %d\n%s", code, out.String())
	}
	total := 0
	for _, size := range sizes {
		total += size
	}
	if len(sizes) < 2 || total != 40 {
		t.Fatalf("batches = %v", sizes)
	}
}

func TestAuthImportMapsOnlyTheUsersGregaleHolds(t *testing.T) {
	resetJSONEnv(t)
	authIssuerServer(t, func(http.ResponseWriter, *http.Request) bool { return false })
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		// The second user's email belongs to someone else; the third was
		// imported by an earlier run.
		main.WriteJSONTest(recorder, map[string]any{"created": 1, "skipped": []any{map[string]any{"index": 1, "code": "email_exists"}, map[string]any{"index": 2, "code": "already_imported"}}})
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	oldStdin := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	t.Cleanup(func() { (*main.OsStdin) = oldStdin })
	path := writeImportFile(t, "auth0.ndjson", strings.Join([]string{
		`{"user_id":"auth0|1","email":"a@example.test"}`,
		`{"user_id":"auth0|2","email":"taken@example.test"}`,
		`{"user_id":"auth0|3","email":"again@example.test"}`,
	}, "\n"))
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"import", "shop-auth", "--from", "auth0", "--file", path, "--admin-key-stdin"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, out.String())
	}
	mapping, err := os.ReadFile(path + ".gregale-ids.csv")
	if err != nil {
		t.Fatal(err)
	}
	text := string(mapping)
	if !strings.Contains(text, importID("auth0", "auth0|1")) || !strings.Contains(text, importID("auth0", "auth0|3")) || strings.Contains(text, "taken@") {
		t.Fatalf("mapping = %q", text)
	}
}
