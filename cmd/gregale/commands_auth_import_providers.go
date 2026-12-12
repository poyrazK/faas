package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// Importing from Auth0, Clerk and Cognito (ADR-20261130090000): each
// provider's native export is converted in the CLI into Gregale's own import
// format, then validated and sent exactly like a hand-written file.

// authImportNamespace derives stable user IDs: UUIDv5("<provider>:<old id>").
var authImportNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("https://gregale.dev/auth/import"))

var authImportPhone = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// authImportConverted is one provider record in Gregale's format. Skip is
// set when the record cannot be imported at all.
type authImportConverted struct {
	Record  json.RawMessage
	Skip    string
	Map     authImportMapRow
	Dropped []authImportDropped
}

// authImportDropped is something a converted record leaves out.
type authImportDropped struct {
	Record int    `json:"record"`
	Field  string `json:"field"`
	Code   string `json:"code"`
}

type authImportMapRow struct {
	Provider, LegacyID, ID, Email, Phone string
}

// authImportUser collects one converted user before it is encoded.
type authImportUser struct {
	provider, legacyID, id string
	email, phone, hash     string
	legacy                 map[string]string
	passwordAtProvider     bool
	totp                   string
	identities             []map[string]string
	emailOK, phoneOK       bool
	userMeta, appMeta      map[string]any
	dropped                []authImportDropped
	skip                   string
	record                 int
}

func newAuthImportUser(provider string, record int, legacyID string) *authImportUser {
	u := &authImportUser{provider: provider, record: record, legacyID: legacyID, userMeta: map[string]any{}, appMeta: map[string]any{}}
	if legacyID == "" {
		u.skip = "missing_legacy_id"
	}
	return u
}

func (u *authImportUser) drop(field, code string) {
	u.dropped = append(u.dropped, authImportDropped{Record: u.record, Field: field, Code: code})
}

// normalizeAuthImportPhone drops the separators people write in numbers.
func normalizeAuthImportPhone(phone string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" -().", r) {
			return -1
		}
		return r
	}, strings.TrimSpace(phone))
}

// setPhone keeps an E.164 number.
func (u *authImportUser) setPhone(phone string, confirmed bool) {
	phone = normalizeAuthImportPhone(phone)
	if phone == "" {
		return
	}
	if !authImportPhone.MatchString(phone) {
		u.drop("phone", "invalid_phone")
		return
	}
	u.phone, u.phoneOK = phone, confirmed
}

// setHash keeps a hash GoTrue verifies; any other is reported (slice 2 of the
// ADR verifies them on first sign-in).
func (u *authImportUser) setHash(hash, hasher string) {
	if hash == "" {
		return
	}
	if supportedAuthPasswordHash(hash) && len(hash) <= 512 {
		u.hash = hash
		return
	}
	if hasher == "" {
		hasher = "unknown"
	}
	u.drop("password", "password_hasher_unsupported:"+hasher)
}

func (u *authImportUser) convert() authImportConverted {
	out := authImportConverted{Skip: u.skip, Dropped: u.dropped}
	if u.skip != "" {
		return out
	}
	if u.id == "" {
		u.id = uuid.NewSHA1(authImportNamespace, []byte(u.provider+":"+u.legacyID)).String()
	}
	u.appMeta["legacy_provider"] = u.provider
	u.appMeta["legacy_id"] = u.legacyID
	record := map[string]any{"id": u.id, "app_metadata": u.appMeta}
	if u.email != "" {
		record["email"], record["email_confirmed"] = u.email, u.emailOK
	}
	if u.phone != "" {
		record["phone"], record["phone_confirmed"] = u.phone, u.phoneOK
	}
	if u.hash != "" {
		record["password_hash"] = u.hash
	} else if u.legacy != nil {
		record["legacy_password"] = u.legacy
	} else if u.passwordAtProvider {
		// Their old password can be checked with the provider, or reset;
		// a social-only user has none and gets neither.
		record["password_at_provider"] = true
	}
	if len(u.userMeta) > 0 {
		record["user_metadata"] = u.userMeta
	}
	if u.totp != "" {
		record["totp_secret"] = u.totp
	}
	if len(u.identities) > 0 {
		record["identities"] = u.identities
	}
	// Unescaped, like the Auth app's JSON.stringify: an escaped & < > is six
	// bytes, which would fail the metadata size check the app passes.
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(record); err != nil {
		out.Skip = "invalid_record"
		return out
	}
	out.Record = bytes.TrimRight(buf.Bytes(), "\n")
	out.Map = authImportMapRow{Provider: u.provider, LegacyID: u.legacyID, ID: u.id, Email: u.email, Phone: u.phone}
	return out
}

// addIdentity keeps a social sign-in the Auth app can link (GoTrue's
// provider name), or reports one it cannot.
func (u *authImportUser) addIdentity(provider, providerID, email string) {
	if provider == "" || providerID == "" {
		return
	}
	if !slices.Contains(authImportIdentityProviders, provider) || !authImportProviderID.MatchString(providerID) || len(u.identities) >= api.AuthImportIdentitiesMax {
		u.drop("identities", "identity_not_imported:"+provider)
		return
	}
	for _, have := range u.identities {
		if have["provider"] == provider && have["provider_id"] == providerID {
			return
		}
	}
	identity := map[string]string{"provider": provider, "provider_id": providerID}
	if email != "" {
		identity["email"] = email
	}
	u.identities = append(u.identities, identity)
}

// authImportIdentityProviders are the sign-in providers an imported
// identity may name, as the Auth app accepts them (admin.mjs).
var (
	authImportIdentityProviders = []string{"apple", "discord", "facebook", "github", "gitlab", "google"}
	authImportProviderID        = regexp.MustCompile(fmt.Sprintf(`^[A-Za-z0-9._:@|-]{1,%d}$`, api.AuthImportProviderIDMaxChars))
	authImportTOTPSecret        = regexp.MustCompile(fmt.Sprintf(`^[A-Z2-7]{%d,%d}$`, api.AuthImportTOTPSecretMinChars, api.AuthImportTOTPSecretMaxChars))
	// auth0SocialProviders and cognitoSocialProviders name GoTrue's
	// provider for each of theirs whose user id is the provider's own.
	auth0SocialProviders   = map[string]string{"google-oauth2": "google", "github": "github", "apple": "apple", "facebook": "facebook"}
	cognitoSocialProviders = map[string]string{"Google": "google", "Facebook": "facebook", "SignInWithApple": "apple"}
)

// normalizeTOTPSecret returns a base32 secret as the Auth app stores it, or "".
func normalizeTOTPSecret(secret string) string {
	secret = strings.TrimRight(strings.ToUpper(strings.ReplaceAll(secret, " ", "")), "=")
	if !authImportTOTPSecret.MatchString(secret) {
		return ""
	}
	return secret
}

// convertAuthImport reads path as the named provider's export.
func convertAuthImport(provider, path, hashesPath string) ([]authImportConverted, error) {
	if hashesPath != "" && provider != "auth0" {
		return nil, errors.New("--hashes reads Auth0's password hash export and needs --from auth0")
	}
	switch provider {
	case "auth0":
		return convertAuth0Import(path, hashesPath)
	case "clerk":
		return convertClerkImport(path)
	case "cognito":
		return convertCognitoImport(path)
	case "supabase":
		return convertSupabaseImport(path)
	}
	return nil, fmt.Errorf("--from must be auth0, clerk, cognito or supabase, not %q", provider)
}

// auth0ExportUser is one row of Auth0's bulk user export (NDJSON).
type auth0ExportUser struct {
	UserID        string         `json:"user_id"`
	Email         string         `json:"email"`
	EmailVerified bool           `json:"email_verified"`
	PhoneNumber   string         `json:"phone_number"`
	PhoneVerified bool           `json:"phone_verified"`
	Blocked       bool           `json:"blocked"`
	Name          string         `json:"name"`
	GivenName     string         `json:"given_name"`
	FamilyName    string         `json:"family_name"`
	Nickname      string         `json:"nickname"`
	Picture       string         `json:"picture"`
	UserMetadata  map[string]any `json:"user_metadata"`
	AppMetadata   map[string]any `json:"app_metadata"`
	Identities    []struct {
		Provider   string          `json:"provider"`
		Connection string          `json:"connection"`
		UserID     json.RawMessage `json:"user_id"`
	} `json:"identities"`
}

// auth0PasswordProviders are Auth0 connections a Gregale password or code
// sign-in replaces; any other identity is a social or enterprise login.
var auth0PasswordProviders = []string{"auth0", "email", "sms"}

func convertAuth0Import(path, hashesPath string) ([]authImportConverted, error) {
	rows, err := readAuthImportFile(path)
	if err != nil {
		return nil, err
	}
	hashes, err := readAuth0Hashes(hashesPath)
	if err != nil {
		return nil, err
	}
	out := make([]authImportConverted, len(rows))
	for i, raw := range rows {
		var row auth0ExportUser
		if json.Unmarshal(raw, &row) != nil {
			out[i] = authImportConverted{Skip: "invalid_record"}
			continue
		}
		u := newAuthImportUser("auth0", i+1, row.UserID)
		if row.Blocked {
			u.skip = "blocked_user"
		}
		u.email, u.emailOK = strings.TrimSpace(row.Email), row.EmailVerified
		u.setPhone(row.PhoneNumber, row.PhoneVerified)
		// The user's database (password) account: the primary one, or one
		// linked to a social primary. Its hash and its remote check go by
		// that id, kept as legacy_password_id when it is not the primary.
		database, connection := "", ""
		if strings.HasPrefix(row.UserID, "auth0|") {
			database = row.UserID
		}
		for _, identity := range row.Identities {
			id, ok := auth0IdentityID(identity.UserID)
			if !ok || identity.Provider != "auth0" || (database != "" && "auth0|"+id != database) {
				continue
			}
			database, connection = "auth0|"+id, identity.Connection
			break
		}
		u.passwordAtProvider = database != ""
		for key, value := range row.UserMetadata {
			u.userMeta[key] = value
		}
		for key, value := range map[string]string{"name": row.Name, "given_name": row.GivenName, "family_name": row.FamilyName, "nickname": row.Nickname, "picture": row.Picture} {
			if _, ok := u.userMeta[key]; !ok && value != "" && value != row.Email {
				u.userMeta[key] = value
			}
		}
		for key, value := range row.AppMetadata {
			u.appMeta[key] = value
		}
		// Set after the export's app_metadata, which may hold a stale one.
		delete(u.appMeta, "legacy_password_id")
		delete(u.appMeta, "legacy_connection")
		if database != "" && database != row.UserID {
			u.appMeta["legacy_password_id"] = database
		}
		// The remote check asks one connection; a user of another is not
		// checked there.
		if database != "" && connection != "" {
			u.appMeta["legacy_connection"] = connection
		}
		// The email fallback is for database users only: a social user with
		// the same email is another Auth0 account and must not get its hash.
		if hash, ok := hashes[row.UserID]; ok {
			u.setHash(hash, "auth0")
		} else if hash, ok := hashes[database]; ok && database != "" {
			u.setHash(hash, "auth0")
		} else if hash, ok := hashes["email:"+strings.ToLower(u.email)]; ok && u.email != "" && u.passwordAtProvider {
			u.setHash(hash, "auth0")
		}
		convertAuth0Identities(u, row)
		out[i] = u.convert()
	}
	return out, nil
}

// convertAuth0Identities links the social sign-ins an Auth0 user has: its
// identities, or, when the export left them out, the one its user_id names.
// auth0IdentityID reads an Auth0 identity's user_id, a string or a number.
func auth0IdentityID(raw json.RawMessage) (string, bool) {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id, id != ""
	}
	var number json.Number
	if json.Unmarshal(raw, &number) != nil {
		return "", false
	}
	return number.String(), true
}

func convertAuth0Identities(u *authImportUser, row auth0ExportUser) {
	type identity struct{ provider, id string }
	var found []identity
	for _, raw := range row.Identities {
		if id, ok := auth0IdentityID(raw.UserID); ok {
			found = append(found, identity{raw.Provider, id})
		}
	}
	if len(found) == 0 {
		provider, id, _ := strings.Cut(row.UserID, "|")
		found = append(found, identity{provider, id})
	}
	for _, each := range found {
		if slices.Contains(auth0PasswordProviders, each.provider) {
			continue
		}
		if gotrue, ok := auth0SocialProviders[each.provider]; ok {
			u.addIdentity(gotrue, each.id, u.email)
		} else {
			u.drop("identities", "identity_not_imported:"+each.provider)
		}
	}
}

// readAuth0Hashes reads Auth0's password hash export: rows of
// {"_id":{"$oid":...},"email":...,"passwordHash":...}, keyed by Auth0 user
// ID and by lower-cased email.
func readAuth0Hashes(path string) (map[string]string, error) {
	hashes := map[string]string{}
	if path == "" {
		return hashes, nil
	}
	rows, err := readAuthImportFile(path)
	if err != nil {
		return nil, fmt.Errorf("read --hashes: %w", err)
	}
	for _, raw := range rows {
		var row struct {
			ID struct {
				OID string `json:"$oid"`
			} `json:"_id"`
			Email        string `json:"email"`
			PasswordHash string `json:"passwordHash"`
		}
		if json.Unmarshal(raw, &row) != nil || row.PasswordHash == "" {
			continue
		}
		if row.ID.OID != "" {
			hashes["auth0|"+row.ID.OID] = row.PasswordHash
		}
		if row.Email != "" {
			hashes["email:"+strings.ToLower(row.Email)] = row.PasswordHash
		}
	}
	return hashes, nil
}

// readAuthImportBytes reads an export file within the import size limit.
func readAuthImportBytes(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > api.AuthImportFileMaxBytes {
		return nil, fmt.Errorf("%s must be a regular file of at most %d bytes", path, api.AuthImportFileMaxBytes)
	}
	return os.ReadFile(path)
}

// clerkPasswordHashers are Clerk hashers whose digests GoTrue verifies as is;
// clerkLegacyHashers are those the Auth app verifies at first sign-in.
var (
	clerkPasswordHashers = []string{"bcrypt", "argon2i", "argon2id"}
	clerkLegacyHashers   = []string{"pbkdf2_sha256", "pbkdf2_sha256_django", "pbkdf2_sha512", "sha256", "md5"}
)

// firebaseScryptHash rewrites Clerk's scrypt_firebase digest
// (hash$salt$signer key$salt separator$rounds$memory cost) as the
// $fbscrypt$ hash GoTrue verifies.
func firebaseScryptHash(digest string) (string, bool) {
	parts := strings.Split(digest, "$")
	if len(parts) != 6 {
		return "", false
	}
	for _, part := range parts {
		if part == "" || strings.ContainsAny(part, ", ") {
			return "", false
		}
	}
	for _, number := range parts[4:] {
		if strings.Trim(number, "0123456789") != "" {
			return "", false
		}
	}
	return fmt.Sprintf("$fbscrypt$v=1,n=%s,r=%s,p=1,ss=%s,sk=%s$%s$%s", parts[5], parts[4], parts[3], parts[2], parts[1], parts[0]), true
}

func convertClerkImport(path string) ([]authImportConverted, error) {
	body, err := readAuthImportBytes(path)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))))
	reader.FieldsPerRecord = -1
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read the CSV header: %w", err)
	}
	column := map[string]int{}
	for i, name := range header {
		column[strings.ToLower(strings.TrimSpace(name))] = i
	}
	if _, ok := column["id"]; !ok {
		return nil, errors.New("the CSV has no id column; expected Clerk's dashboard user export")
	}
	var out []authImportConverted
	for record := 1; ; record++ {
		fields, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read CSV row %d: %w", record, err)
		}
		get := func(name string) string {
			if i, ok := column[name]; ok && i < len(fields) {
				return strings.TrimSpace(fields[i])
			}
			return ""
		}
		out = append(out, convertClerkRow(record, get))
	}
	if len(out) == 0 {
		return nil, errors.New("the file holds no users")
	}
	return out, nil
}

func convertClerkRow(record int, get func(string) string) authImportConverted {
	u := newAuthImportUser("clerk", record, get("id"))
	verifiedEmails := splitClerkList(get("verified_email_addresses"))
	u.email = get("primary_email_address")
	if u.email == "" && len(verifiedEmails) > 0 {
		u.email = verifiedEmails[0]
	}
	u.emailOK = u.email != "" && slices.ContainsFunc(verifiedEmails, func(e string) bool { return strings.EqualFold(e, u.email) })
	verifiedPhones := splitClerkList(get("verified_phone_numbers"))
	phone := get("primary_phone_number")
	if phone == "" && len(verifiedPhones) > 0 {
		phone = verifiedPhones[0]
	}
	u.setPhone(phone, phone != "" && slices.ContainsFunc(verifiedPhones, func(p string) bool {
		return normalizeAuthImportPhone(p) == normalizeAuthImportPhone(phone)
	}))
	for _, name := range []string{"first_name", "last_name", "username"} {
		if value := get(name); value != "" {
			u.userMeta[name] = value
		}
	}
	mergeClerkMetadata(u, "unsafe_metadata", get("unsafe_metadata"), u.userMeta)
	mergeClerkMetadata(u, "public_metadata", get("public_metadata"), u.appMeta)
	if get("private_metadata") != "" && get("private_metadata") != "{}" {
		u.drop("private_metadata", "private_metadata_not_imported")
	}
	hasher := strings.ToLower(get("password_hasher"))
	digest := get("password_digest")
	switch {
	case digest == "":
	case hasher == "" || slices.Contains(clerkPasswordHashers, hasher):
		u.setHash(digest, hasher)
	case hasher == "scrypt_firebase":
		if hash, ok := firebaseScryptHash(digest); ok {
			u.setHash(hash, hasher)
		} else {
			u.drop("password", "invalid_password_digest")
		}
	case slices.Contains(clerkLegacyHashers, hasher):
		if code := authLegacyDigestError(hasher, digest); code != "" {
			u.drop("password", code)
		} else {
			u.legacy = map[string]string{"hasher": hasher, "digest": digest}
		}
	default:
		u.drop("password", "password_hasher_unsupported:"+hasher)
	}
	// A user who had a password at Clerk that could not be kept still gets
	// a reset link (`gregale auth legacy send-resets`).
	if digest != "" && u.hash == "" && u.legacy == nil {
		u.passwordAtProvider = true
	}
	if secret := get("totp_secret"); secret != "" {
		if u.totp = normalizeTOTPSecret(secret); u.totp == "" {
			u.drop("totp_secret", "invalid_totp_secret")
		}
	}
	return u.convert()
}

// splitClerkList splits a CSV cell that lists several values.
func splitClerkList(cell string) []string {
	var values []string
	for _, value := range strings.FieldsFunc(cell, func(r rune) bool { return r == '|' || r == ',' || r == ';' }) {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

// mergeClerkMetadata merges a JSON object cell into into.
func mergeClerkMetadata(u *authImportUser, field, cell string, into map[string]any) {
	if cell == "" {
		return
	}
	var object map[string]any
	if json.Unmarshal([]byte(cell), &object) != nil {
		u.drop(field, "invalid_metadata")
		return
	}
	for key, value := range object {
		into[key] = value
	}
}

// cognitoUser is one user of `aws cognito-idp list-users`.
type cognitoUser struct {
	Username       string             `json:"Username"`
	UserStatus     string             `json:"UserStatus"`
	Enabled        *bool              `json:"Enabled"`
	Attributes     []cognitoAttribute `json:"Attributes"`
	UserAttributes []cognitoAttribute `json:"UserAttributes"`
}

type cognitoAttribute struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

// cognitoProfile are standard Cognito attributes kept in user_metadata.
var cognitoProfile = []string{"name", "given_name", "family_name", "middle_name", "nickname", "preferred_username", "picture", "profile", "website", "gender", "birthdate", "zoneinfo", "locale"}

func convertCognitoImport(path string) ([]authImportConverted, error) {
	users, err := readCognitoUsers(path)
	if err != nil {
		return nil, err
	}
	out := make([]authImportConverted, len(users))
	for i, user := range users {
		u := newAuthImportUser("cognito", i+1, user.Username)
		if user.Enabled != nil && !*user.Enabled {
			u.skip = "disabled_user"
		}
		attributes := map[string]string{}
		for _, attribute := range append(user.Attributes, user.UserAttributes...) {
			attributes[attribute.Name] = attribute.Value
		}
		if authImportUUID.MatchString(attributes["sub"]) {
			u.id = strings.ToLower(attributes["sub"])
		}
		u.email, u.emailOK = attributes["email"], attributes["email_verified"] == "true"
		u.setPhone(attributes["phone_number"], attributes["phone_number_verified"] == "true")
		u.passwordAtProvider = user.UserStatus != "EXTERNAL_PROVIDER"
		for _, name := range cognitoProfile {
			if value := attributes[name]; value != "" {
				u.userMeta[name] = value
			}
		}
		// Custom attributes go to user_metadata: an app client lets users
		// write them unless it was set up not to, so they are not claims an
		// app can trust the way it trusts app_metadata.
		for name, value := range attributes {
			if custom, ok := strings.CutPrefix(name, "custom:"); ok {
				u.userMeta[custom] = value
			}
		}
		convertCognitoIdentities(u, attributes["identities"])
		out[i] = u.convert()
	}
	return out, nil
}

// convertCognitoIdentities links the social sign-ins in a Cognito user's
// identities attribute (a JSON array the user pool keeps).
func convertCognitoIdentities(u *authImportUser, attribute string) {
	if attribute == "" {
		return
	}
	var identities []struct {
		UserID       string `json:"userId"`
		ProviderType string `json:"providerType"`
		ProviderName string `json:"providerName"`
	}
	if json.Unmarshal([]byte(attribute), &identities) != nil {
		u.drop("identities", "invalid_identities")
		return
	}
	for _, identity := range identities {
		if gotrue, ok := cognitoSocialProviders[identity.ProviderType]; ok {
			u.addIdentity(gotrue, identity.UserID, u.email)
		} else {
			u.drop("identities", "identity_not_imported:"+identity.ProviderName)
		}
	}
}

// readCognitoUsers accepts list-users output ({"Users": [...]}, as printed
// by the AWS CLI), several such pages as JSON Lines, or a JSON array of users.
func readCognitoUsers(path string) ([]cognitoUser, error) {
	body, err := readAuthImportBytes(path)
	if err != nil {
		return nil, err
	}
	var page struct {
		Users *[]cognitoUser `json:"Users"`
	}
	if json.Unmarshal(body, &page) == nil && page.Users != nil {
		if len(*page.Users) == 0 {
			return nil, errors.New("the file holds no users")
		}
		return *page.Users, nil
	}
	rows, err := readAuthImportFile(path)
	if err != nil {
		return nil, err
	}
	var users []cognitoUser
	for i, raw := range rows {
		page.Users = nil
		if json.Unmarshal(raw, &page) == nil && page.Users != nil {
			users = append(users, *page.Users...)
			continue
		}
		var user cognitoUser
		if err := json.Unmarshal(raw, &user); err != nil {
			return nil, fmt.Errorf("record %d is not a Cognito user: %w", i+1, err)
		}
		users = append(users, user)
	}
	if len(users) == 0 {
		return nil, errors.New("the file holds no users")
	}
	return users, nil
}

// writeAuthImportMap writes the old ID → new ID mapping as CSV.
func writeAuthImportMap(path string, converted []authImportConverted) error {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"provider", "legacy_id", "id", "email", "phone"})
	for _, c := range converted {
		if c.Record != nil {
			_ = w.Write([]string{c.Map.Provider, c.Map.LegacyID, c.Map.ID, c.Map.Email, c.Map.Phone})
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o600)
}
